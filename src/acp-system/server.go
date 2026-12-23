package acpsystem

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"eucli-box/pkg/types"
)

type acpConnection struct {
	sys *system
	rpc *rpcConn

	mu              sync.Mutex
	supportsBoolean bool
	sessions        map[string]*boundSession
}

func newACPConnection(sys *system, transport Transport) *acpConnection {
	conn := &acpConnection{
		sys:      sys,
		sessions: make(map[string]*boundSession),
	}
	conn.rpc = newRPCConn(transport, conn)
	return conn
}

func (c *acpConnection) Serve(ctx context.Context) error {
	err := c.rpc.Serve(ctx)
	c.cancelAllActiveTurns()
	return err
}

func (c *acpConnection) SendNotification(ctx context.Context, method string, params any) error {
	return c.rpc.SendNotification(ctx, method, params)
}

func (c *acpConnection) sendSessionUpdate(ctx context.Context, sessionID string, update map[string]any) error {
	return c.rpc.SendNotification(ctx, MethodSessionUpdate, SessionNotification{
		SessionID: sessionID,
		Update:    update,
	})
}

func (c *acpConnection) cancelAllActiveTurns() {
	c.mu.Lock()
	turns := make([]*activePromptTurn, 0, len(c.sessions))
	for _, bound := range c.sessions {
		if bound.activeTurn != nil {
			turns = append(turns, bound.activeTurn)
		}
	}
	c.mu.Unlock()
	for _, turn := range turns {
		turn.cancel()
	}
}

func (c *acpConnection) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if strings.HasPrefix(method, "_") {
		return c.handleExtensionMethod(ctx, method, params)
	}
	switch method {
	case MethodInitialize:
		return c.handleInitialize(params)
	case MethodSessionNew:
		return c.handleSessionNew(ctx, params)
	case MethodSessionOptions:
		return c.handleSessionOptions(ctx, params)
	case MethodSessionList:
		return c.handleSessionList(ctx, params)
	case MethodSessionLoad:
		return c.handleSessionLoad(ctx, params)
	case MethodSessionResume:
		return c.handleSessionResume(ctx, params)
	case MethodSessionSetTitle:
		return c.handleSessionSetTitle(ctx, params)
	case MethodSessionClose:
		return c.handleSessionClose(params)
	case MethodSessionDelete:
		return c.handleSessionDelete(ctx, params)
	case MethodSessionSetConfigOption:
		return c.handleSessionSetConfigOption(ctx, params)
	case MethodSessionSetMode:
		return c.handleSessionSetMode(ctx, params)
	case MethodSessionPrompt:
		return c.handleSessionPrompt(ctx, params)
	default:
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "method not found: " + method}
	}
}

func (c *acpConnection) HandleNotification(ctx context.Context, method string, params json.RawMessage) {
	if strings.HasPrefix(method, "_") {
		if handler, ok := c.sys.extensions.lookupNotification(method); ok {
			handler(ctx, c, params)
		}
		return
	}
	if method == MethodSessionCancel {
		var req CancelNotification
		if err := json.Unmarshal(params, &req); err != nil {
			return
		}
		c.cancelSessionTurn(strings.TrimSpace(req.SessionID))
	}
}

func (c *acpConnection) handleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error) {
	handler, ok := c.sys.extensions.lookupMethod(method)
	if !ok {
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "method not found: " + method}
	}
	return handler(ctx, c, params)
}

func (c *acpConnection) handleInitialize(params json.RawMessage) (any, error) {
	var req InitializeRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid initialize params: %v", err)}
		}
	}
	supportsBool := req.ClientCapabilities.Session != nil &&
		req.ClientCapabilities.Session.ConfigOptions != nil &&
		req.ClientCapabilities.Session.ConfigOptions.Boolean != nil

	c.mu.Lock()
	c.supportsBoolean = supportsBool
	c.mu.Unlock()

	agentName := strings.TrimSpace(c.sys.config.AgentName)
	if agentName == "" {
		agentName = "eucli-box"
	}
	agentVersion := strings.TrimSpace(c.sys.config.AgentVersion)
	if agentVersion == "" {
		agentVersion = "0.0.0"
	}

	return InitializeResponse{
		ProtocolVersion: ProtocolVersionV1,
		AgentInfo: &Implementation{
			Name:    agentName,
			Title:   strings.TrimSpace(c.sys.config.AgentTitle),
			Version: agentVersion,
		},
		AgentCapabilities: AgentCapabilities{
			LoadSession: true,
			PromptCapabilities: &PromptCapabilities{
				Image:           true,
				EmbeddedContext: true,
			},
			SessionCapabilities: &SessionCapabilities{
				List:    &EmptyCapability{},
				Delete:  &EmptyCapability{},
				Options: &EmptyCapability{},
				Title:   &EmptyCapability{},
				Resume:  &EmptyCapability{},
				Close:   &EmptyCapability{},
			},
			Meta: c.sys.extensions.CapabilitiesMeta(),
		},
	}, nil
}

func (c *acpConnection) handleSessionNew(ctx context.Context, params json.RawMessage) (any, error) {
	var req NewSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/new params: %v", err)}
	}
	ws, err := matchWorkspaceByCWD(ctx, c.sys.workspaces, req.CWD)
	if err != nil {
		return nil, err
	}
	roleID, _, err := resolveDefaultRoleID(ctx, c.sys.roles, ws)
	if err != nil {
		return nil, err
	}
	workspaceID := ""
	if ws != nil {
		workspaceID = ws.ID
	}

	session, err := c.sys.createSessionInScope(ctx, workspaceID, roleID, types.DefaultSessionTitle)
	if err != nil {
		return nil, err
	}
	bound := &boundSession{
		externalID:   session.ID,
		boxSessionID: session.ID,
		workspaceID:  workspaceID,
		roleID:       roleID,
		cwd:          strings.TrimSpace(req.CWD),
	}
	c.mu.Lock()
	c.sessions[bound.externalID] = bound
	supportsBool := c.supportsBoolean
	c.mu.Unlock()

	if len(req.ConfigOptions) > 0 {
		updated, err := c.applyInitialConfigOptions(ctx, bound, req.ConfigOptions)
		if err != nil {
			return nil, err
		}
		session = updated
	}

	modes, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	c.emitAvailableCommands(ctx, bound.externalID)
	return NewSessionResponse{
		SessionID:     bound.externalID,
		Modes:         modes,
		ConfigOptions: options,
	}, nil
}

func (c *acpConnection) handleSessionOptions(ctx context.Context, params json.RawMessage) (any, error) {
	var req SessionOptionsRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/options params: %v", err)}
	}

	c.mu.Lock()
	supportsBool := c.supportsBoolean
	c.mu.Unlock()

	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		return c.sessionOptionsForExisting(ctx, sid, supportsBool)
	}

	ws, err := matchWorkspaceByCWD(ctx, c.sys.workspaces, req.CWD)
	if err != nil {
		return nil, err
	}
	roleID, _, err := resolveDefaultRoleID(ctx, c.sys.roles, ws)
	if err != nil {
		return nil, err
	}
	modes, options, err := c.sys.buildSessionControls(ctx, roleID, nil, supportsBool)
	if err != nil {
		return nil, err
	}
	return SessionOptionsResponse{Modes: modes, ConfigOptions: options}, nil
}

func (c *acpConnection) sessionOptionsForExisting(ctx context.Context, sid string, supportsBool bool) (any, error) {
	bound, err := c.ensureBoundSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	scope := c.snapshotBoundScope(bound)
	session, err := c.sys.loadSessionByScope(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID)
	if err != nil {
		return nil, mapStorageError(err)
	}
	modes, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	return SessionOptionsResponse{Modes: modes, ConfigOptions: options}, nil
}

func (c *acpConnection) handleSessionList(ctx context.Context, params json.RawMessage) (any, error) {
	var req ListSessionsRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/list params: %v", err)}
		}
	}
	filterCWD := cleanComparablePath(req.CWD)
	filterWorkspaceID, err := c.resolveWorkspaceFilterID(ctx, filterCWD)
	if err != nil {
		return nil, err
	}
	infos, err := c.sys.listAllSessionInfos(ctx, c.boundCWDSnapshot(), filterCWD, filterWorkspaceID)
	if err != nil {
		return nil, err
	}
	return ListSessionsResponse{Sessions: infos}, nil
}

func (c *acpConnection) resolveWorkspaceFilterID(ctx context.Context, filterCWD string) (string, error) {
	if filterCWD == "" {
		return "", nil
	}
	ws, err := matchWorkspaceByCWD(ctx, c.sys.workspaces, filterCWD)
	if err != nil {
		return "", err
	}
	if ws == nil {
		return "", nil
	}
	return ws.ID, nil
}

func (c *acpConnection) handleSessionLoad(ctx context.Context, params json.RawMessage) (any, error) {
	var req LoadSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/load params: %v", err)}
	}
	bound, session, err := c.activatePersistedSession(ctx, req.SessionID, req.CWD, req.ConfigOptions)
	if err != nil {
		return nil, err
	}

	// ACP v1 规范：在 session/load 返回响应之前，按顺序回放全部历史消息。
	for _, update := range ReplaySessionMessages(session) {
		if err := c.sendSessionUpdate(ctx, bound.externalID, update); err != nil {
			return nil, err
		}
	}
	c.emitAvailableCommands(ctx, bound.externalID)

	c.mu.Lock()
	supportsBool := c.supportsBoolean
	c.mu.Unlock()
	modes, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	return LoadSessionResponse{Modes: modes, ConfigOptions: options}, nil
}

func (c *acpConnection) handleSessionResume(ctx context.Context, params json.RawMessage) (any, error) {
	var req ResumeSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/resume params: %v", err)}
	}
	bound, session, err := c.activatePersistedSession(ctx, req.SessionID, req.CWD, req.ConfigOptions)
	if err != nil {
		return nil, err
	}
	c.emitAvailableCommands(ctx, bound.externalID)

	c.mu.Lock()
	supportsBool := c.supportsBoolean
	c.mu.Unlock()
	modes, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	return ResumeSessionResponse{Modes: modes, ConfigOptions: options}, nil
}

func (c *acpConnection) activatePersistedSession(ctx context.Context, sessionID string, cwd string, initial []InitialConfigOptionValue) (*boundSession, types.Session, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: "sessionId is required"}
	}
	bound, err := c.ensureBoundSession(ctx, sid)
	if err != nil {
		return nil, types.Session{}, err
	}
	if strings.TrimSpace(cwd) != "" {
		c.mu.Lock()
		bound.cwd = strings.TrimSpace(cwd)
		c.mu.Unlock()
	}
	scope := c.snapshotBoundScope(bound)
	session, err := c.sys.loadSessionByScope(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID)
	if err != nil {
		return nil, types.Session{}, mapStorageError(err)
	}
	if len(initial) > 0 {
		updated, err := c.applyInitialConfigOptions(ctx, bound, initial)
		if err != nil {
			return nil, types.Session{}, err
		}
		session = updated
	}
	return bound, session, nil
}

func (c *acpConnection) handleSessionSetTitle(ctx context.Context, params json.RawMessage) (any, error) {
	var req SetSessionTitleRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/set_title params: %v", err)}
	}
	bound, err := c.ensureBoundSession(ctx, strings.TrimSpace(req.SessionID))
	if err != nil {
		return nil, err
	}
	scope := c.snapshotBoundScope(bound)
	title := types.NormalizeSessionTitle(req.Title)
	var updated types.Session
	if scope.workspaceID != "" {
		updated, err = c.sys.sessions.UpdateWorkspaceSessionTitle(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID, title)
	} else {
		updated, err = c.sys.sessions.UpdateSessionTitle(ctx, scope.roleID, scope.boxSessionID, title)
	}
	if err != nil {
		return nil, mapStorageError(err)
	}
	_ = c.sendSessionUpdate(ctx, scope.externalID, map[string]any{
		"sessionUpdate": "session_info_update",
		"title":         updated.Title,
		"updatedAt":     updated.UpdatedAt.UTC().Format(time.RFC3339),
	})
	return SetSessionTitleResponse{Title: updated.Title}, nil
}

func (c *acpConnection) handleSessionClose(params json.RawMessage) (any, error) {
	var req CloseSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/close params: %v", err)}
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: "sessionId is required"}
	}
	c.cancelSessionTurn(sid)
	c.mu.Lock()
	delete(c.sessions, sid)
	c.mu.Unlock()
	return CloseSessionResponse{}, nil
}

func (c *acpConnection) handleSessionDelete(ctx context.Context, params json.RawMessage) (any, error) {
	var req DeleteSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/delete params: %v", err)}
	}
	sid := strings.TrimSpace(req.SessionID)
	bound, err := c.ensureBoundSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	scope := c.snapshotBoundScope(bound)
	c.cancelSessionTurn(sid)
	if scope.workspaceID != "" {
		err = c.sys.sessions.DeleteWorkspaceSession(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID)
	} else {
		err = c.sys.sessions.DeleteSession(ctx, scope.roleID, scope.boxSessionID)
	}
	if err != nil {
		return nil, mapStorageError(err)
	}
	c.mu.Lock()
	delete(c.sessions, sid)
	c.mu.Unlock()
	return DeleteSessionResponse{}, nil
}

func (c *acpConnection) handleSessionSetMode(ctx context.Context, params json.RawMessage) (any, error) {
	var req SetSessionModeRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/set_mode params: %v", err)}
	}
	bound, err := c.ensureBoundSession(ctx, strings.TrimSpace(req.SessionID))
	if err != nil {
		return nil, err
	}
	targetRoleID := strings.TrimSpace(req.ModeID)
	session, err := c.switchBoundSessionRole(ctx, bound, targetRoleID)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	supportsBool := c.supportsBoolean
	c.mu.Unlock()
	_, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	_ = c.sendSessionUpdate(ctx, bound.externalID, map[string]any{
		"sessionUpdate": "current_mode_update",
		"currentModeId": session.RoleID,
	})
	_ = c.sendSessionUpdate(ctx, bound.externalID, map[string]any{
		"sessionUpdate": "config_option_update",
		"configOptions": options,
	})
	return SetSessionModeResponse{}, nil
}

func (c *acpConnection) handleSessionSetConfigOption(ctx context.Context, params json.RawMessage) (any, error) {
	var req SetSessionConfigOptionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/set_config_option params: %v", err)}
	}
	bound, err := c.ensureBoundSession(ctx, strings.TrimSpace(req.SessionID))
	if err != nil {
		return nil, err
	}
	session, err := c.applyConfigMutation(ctx, bound, strings.TrimSpace(req.ConfigID), req.Value)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	supportsBool := c.supportsBoolean
	c.mu.Unlock()
	_, options, err := c.sys.buildSessionControls(ctx, session.RoleID, session.Metadata, supportsBool)
	if err != nil {
		return nil, err
	}
	_ = c.sendSessionUpdate(ctx, bound.externalID, map[string]any{
		"sessionUpdate": "config_option_update",
		"configOptions": options,
	})
	return SetSessionConfigOptionResponse{ConfigOptions: options}, nil
}

func (c *acpConnection) handleSessionPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req PromptRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid session/prompt params: %v", err)}
	}
	return c.runPromptTurn(ctx, req)
}

func (c *acpConnection) applyInitialConfigOptions(ctx context.Context, bound *boundSession, items []InitialConfigOptionValue) (types.Session, error) {
	var last types.Session
	var err error
	for _, item := range items {
		raw, marshalErr := parseInitialConfigRaw(item.Value)
		if marshalErr != nil {
			return types.Session{}, marshalErr
		}
		last, err = c.applyConfigMutation(ctx, bound, strings.TrimSpace(item.ConfigID), raw)
		if err != nil {
			return types.Session{}, err
		}
	}
	return last, nil
}

func (c *acpConnection) applyConfigMutation(ctx context.Context, bound *boundSession, configID string, rawVal json.RawMessage) (types.Session, error) {
	switch configID {
	case ConfigIDRole:
		targetRoleID, err := parseConfigStringValue(rawVal)
		if err != nil {
			return types.Session{}, err
		}
		return c.switchBoundSessionRole(ctx, bound, targetRoleID)
	case ConfigIDModel:
		return c.applyModelConfig(ctx, bound, rawVal)
	case ConfigIDThoughtLevel:
		return c.applyThoughtLevelConfig(ctx, bound, rawVal)
	case ConfigIDStream:
		return c.applyStreamConfig(ctx, bound, rawVal)
	default:
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("unknown config option %q", configID)}
	}
}

func (c *acpConnection) applyModelConfig(ctx context.Context, bound *boundSession, rawVal json.RawMessage) (types.Session, error) {
	val, err := parseConfigStringValue(rawVal)
	if err != nil {
		return types.Session{}, err
	}
	choices, err := listModelChoices(ctx, c.sys.providers)
	if err != nil {
		return types.Session{}, err
	}
	for _, ch := range choices {
		if ch.value != val {
			continue
		}
		coord := &types.ModelCoordinate{}
		if ch.coordinate != nil {
			copied := *ch.coordinate
			coord = &copied
		}
		return c.sys.updateSessionSettings(ctx, c.snapshotBoundScope(bound), types.SessionSettingsPatch{ModelOverride: coord})
	}
	return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("unknown model option value %q", val)}
}

func (c *acpConnection) applyThoughtLevelConfig(ctx context.Context, bound *boundSession, rawVal json.RawMessage) (types.Session, error) {
	val, err := parseConfigStringValue(rawVal)
	if err != nil {
		return types.Session{}, err
	}
	if !types.IsReasoningEffort(types.ReasoningEffort(val)) {
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid thought_level %q", val)}
	}
	return c.sys.updateSessionSettings(ctx, c.snapshotBoundScope(bound), types.SessionSettingsPatch{ReasoningEffort: &val})
}

func (c *acpConnection) applyStreamConfig(ctx context.Context, bound *boundSession, rawVal json.RawMessage) (types.Session, error) {
	enabled, err := parseStreamConfigValue(rawVal)
	if err != nil {
		return types.Session{}, err
	}
	return c.sys.updateSessionSettings(ctx, c.snapshotBoundScope(bound), types.SessionSettingsPatch{StreamEnabled: &enabled})
}

func (c *acpConnection) switchBoundSessionRole(ctx context.Context, bound *boundSession, targetRoleID string) (types.Session, error) {
	if targetRoleID == "" {
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: "role id is required"}
	}
	if _, err := c.sys.roles.LoadRole(ctx, targetRoleID); err != nil {
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("unknown role %q", targetRoleID)}
	}
	c.mu.Lock()
	if bound.activeTurn != nil {
		c.mu.Unlock()
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: "cannot switch role while a prompt turn is active"}
	}
	scope := sessionScope{
		externalID:   bound.externalID,
		boxSessionID: bound.boxSessionID,
		workspaceID:  bound.workspaceID,
		roleID:       bound.roleID,
		cwd:          bound.cwd,
	}
	c.mu.Unlock()

	current, err := c.sys.loadSessionByScope(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID)
	if err != nil {
		return types.Session{}, mapStorageError(err)
	}
	if current.RoleID == targetRoleID {
		return current, nil
	}
	if len(current.Messages) > 0 {
		return types.Session{}, &RPCError{Code: ErrCodeInvalidParams, Message: "cannot switch role after conversation messages exist in this session"}
	}

	nextSession, err := c.sys.createSessionInScope(ctx, scope.workspaceID, targetRoleID, current.Title)
	if err != nil {
		return types.Session{}, err
	}
	nextSession, err = c.copySessionSettings(ctx, scope.workspaceID, targetRoleID, nextSession.ID, current.Metadata)
	if err != nil {
		return types.Session{}, err
	}

	c.mu.Lock()
	oldRoleID := bound.roleID
	oldBoxID := bound.boxSessionID
	bound.roleID = targetRoleID
	bound.boxSessionID = nextSession.ID
	c.mu.Unlock()

	if scope.workspaceID != "" {
		_ = c.sys.sessions.DeleteWorkspaceSession(ctx, scope.workspaceID, oldRoleID, oldBoxID)
	} else {
		_ = c.sys.sessions.DeleteSession(ctx, oldRoleID, oldBoxID)
	}
	return nextSession, nil
}

func (c *acpConnection) copySessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, metadata map[string]string) (types.Session, error) {
	var patch types.SessionSettingsPatch
	changed := false
	if !types.StreamEnabledFromSessionMetadata(metadata) {
		f := false
		patch.StreamEnabled = &f
		changed = true
	}
	if effort := strings.TrimSpace(metadata[types.SessionMetadataReasoningEffort]); effort != "" {
		patch.ReasoningEffort = &effort
		changed = true
	}
	if override, ok := types.ModelOverrideFromSessionMetadata(metadata); ok {
		copied := override
		patch.ModelOverride = &copied
		changed = true
	}
	if !changed {
		return c.sys.loadSessionByScope(ctx, workspaceID, roleID, sessionID)
	}
	scope := sessionScope{workspaceID: workspaceID, roleID: roleID, boxSessionID: sessionID}
	return c.sys.updateSessionSettings(ctx, scope, patch)
}

func (c *acpConnection) snapshotBoundScope(bound *boundSession) sessionScope {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sessionScope{
		externalID:   bound.externalID,
		boxSessionID: bound.boxSessionID,
		workspaceID:  bound.workspaceID,
		roleID:       bound.roleID,
		cwd:          bound.cwd,
	}
}

func (c *acpConnection) ensureBoundSession(ctx context.Context, externalID string) (*boundSession, error) {
	c.mu.Lock()
	if existing, ok := c.sessions[externalID]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	c.mu.Unlock()

	loc, err := c.sys.findPersistedSession(ctx, externalID)
	if err != nil {
		return nil, err
	}
	bound := &boundSession{
		externalID:   externalID,
		boxSessionID: loc.boxSessionID,
		workspaceID:  loc.workspaceID,
		roleID:       loc.roleID,
		cwd:          loc.cwd,
	}
	c.mu.Lock()
	if existing, ok := c.sessions[externalID]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	c.sessions[externalID] = bound
	c.mu.Unlock()
	return bound, nil
}

func (c *acpConnection) cancelSessionTurn(externalID string) {
	c.mu.Lock()
	bound := c.sessions[externalID]
	var turn *activePromptTurn
	if bound != nil {
		turn = bound.activeTurn
	}
	c.mu.Unlock()
	if turn != nil {
		turn.cancel()
	}
}

func (c *acpConnection) boundCWDSnapshot() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.sessions))
	for _, b := range c.sessions {
		if b.cwd != "" {
			out[b.boxSessionID] = b.cwd
		}
	}
	return out
}

func (c *acpConnection) emitAvailableCommands(ctx context.Context, sessionID string) {
	_ = c.sendSessionUpdate(ctx, sessionID, map[string]any{
		"sessionUpdate":     "available_commands_update",
		"availableCommands": boxAvailableCommands(),
	})
}

func mapStorageError(err error) error {
	if isNotFoundError(err) {
		return &RPCError{Code: ErrCodeResourceNotFound, Message: err.Error()}
	}
	return &RPCError{Code: ErrCodeInternalError, Message: err.Error()}
}
