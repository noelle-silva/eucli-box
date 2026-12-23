package acpsystem

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"eucli-box/pkg/types"
)

// System 是 ACP 兼容子系统对外暴露的能力面。
type System interface {
	ServeTransport(ctx context.Context, transport Transport) error
	ServeWebSocket(ctx context.Context, conn *websocket.Conn) error
	Extensions() *ExtensionRegistry
}

// RuntimeSystem 是 ACP 子系统依赖的运行引擎能力面。
type RuntimeSystem interface {
	StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error)
	SubmitToolConfirmation(ctx context.Context, confirmation types.ToolConfirmation) error
	CancelRun(ctx context.Context, runID string) error
	GetRun(ctx context.Context, runID string) (types.RunState, error)
	Subscribe(ctx context.Context) (<-chan types.RunEvent, func(), error)
}

// SessionSystem 是 ACP 子系统依赖的会话存储能力面。
type SessionSystem interface {
	CreateSession(ctx context.Context, roleID string, title string) (types.Session, error)
	CreateWorkspaceSession(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error)
	LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error)
	LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error)
	ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error)
	ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error)
	DeleteSession(ctx context.Context, roleID string, sessionID string) error
	DeleteWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) error
	UpdateSessionTitle(ctx context.Context, roleID string, sessionID string, title string) (types.Session, error)
	UpdateWorkspaceSessionTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error)
	UpdateSessionSettings(ctx context.Context, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateWorkspaceSessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
}

// RoleSystem 是 ACP 子系统依赖的角色能力面。
type RoleSystem interface {
	ListRoles(ctx context.Context) ([]types.RoleSummary, error)
	LoadRole(ctx context.Context, roleID string) (types.Role, error)
}

// WorkspaceSystem 是 ACP 子系统依赖的工作区能力面。
type WorkspaceSystem interface {
	ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error)
	LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error)
}

// ProviderSystem 是 ACP 子系统依赖的模型目录与能力视图。
type ProviderSystem interface {
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	Capabilities() types.Capabilities
}

// Config 配置 ACP 子系统身份信息与可选扩展注册表。
type Config struct {
	AgentName    string
	AgentTitle   string
	AgentVersion string
	Extensions   *ExtensionRegistry
}

type system struct {
	config     Config
	runtime    RuntimeSystem
	sessions   SessionSystem
	roles      RoleSystem
	workspaces WorkspaceSystem
	providers  ProviderSystem
	extensions *ExtensionRegistry
}

// NewSystem 装配 ACP 兼容子系统。
func NewSystem(config Config, runtime RuntimeSystem, sessions SessionSystem, roles RoleSystem, workspaces WorkspaceSystem, providers ProviderSystem) (System, error) {
	if runtime == nil {
		return nil, errors.New("acp-system requires runtime system dependency")
	}
	if sessions == nil {
		return nil, errors.New("acp-system requires session system dependency")
	}
	if roles == nil {
		return nil, errors.New("acp-system requires role system dependency")
	}
	if workspaces == nil {
		return nil, errors.New("acp-system requires workspace system dependency")
	}
	if providers == nil {
		return nil, errors.New("acp-system requires provider system dependency")
	}
	ext := config.Extensions
	if ext == nil {
		ext = NewExtensionRegistry()
	}
	return &system{
		config:     config,
		runtime:    runtime,
		sessions:   sessions,
		roles:      roles,
		workspaces: workspaces,
		providers:  providers,
		extensions: ext,
	}, nil
}

func (s *system) ServeTransport(ctx context.Context, transport Transport) error {
	if transport == nil {
		return errors.New("acp-system requires non-nil transport")
	}
	conn := newACPConnection(s, transport)
	return conn.Serve(ctx)
}

func (s *system) ServeWebSocket(ctx context.Context, conn *websocket.Conn) error {
	if conn == nil {
		return errors.New("acp-system requires non-nil websocket connection")
	}
	return s.ServeTransport(ctx, NewWebSocketTransport(conn))
}

func (s *system) Extensions() *ExtensionRegistry {
	return s.extensions
}

func (s *system) createSessionInScope(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error) {
	if workspaceID != "" {
		return s.sessions.CreateWorkspaceSession(ctx, workspaceID, roleID, title)
	}
	return s.sessions.CreateSession(ctx, roleID, title)
}

func (s *system) loadSessionByScope(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error) {
	if workspaceID != "" {
		return s.sessions.LoadWorkspaceSession(ctx, workspaceID, roleID, sessionID)
	}
	return s.sessions.LoadSession(ctx, roleID, sessionID)
}

func (s *system) updateSessionSettings(ctx context.Context, scope sessionScope, patch types.SessionSettingsPatch) (types.Session, error) {
	var (
		session types.Session
		err     error
	)
	if scope.workspaceID != "" {
		session, err = s.sessions.UpdateWorkspaceSessionSettings(ctx, scope.workspaceID, scope.roleID, scope.boxSessionID, patch)
	} else {
		session, err = s.sessions.UpdateSessionSettings(ctx, scope.roleID, scope.boxSessionID, patch)
	}
	if err != nil {
		return types.Session{}, mapStorageError(err)
	}
	return session, nil
}

func (s *system) findPersistedSession(ctx context.Context, sessionID string) (sessionScope, error) {
	roles, err := s.roles.ListRoles(ctx)
	if err != nil {
		return sessionScope{}, err
	}
	workspaces, err := s.workspaces.ListWorkspaces(ctx)
	if err != nil {
		return sessionScope{}, err
	}

	if scope, found := s.findWorkspaceSession(ctx, workspaces, roles, sessionID); found {
		return scope, nil
	}
	for _, r := range roles {
		if _, err := s.sessions.LoadSession(ctx, r.ID, sessionID); err == nil {
			return sessionScope{
				externalID:   sessionID,
				boxSessionID: sessionID,
				roleID:       r.ID,
			}, nil
		}
	}
	return sessionScope{}, &RPCError{Code: ErrCodeResourceNotFound, Message: "session not found: " + sessionID}
}

func (s *system) findWorkspaceSession(ctx context.Context, workspaces []types.WorkspaceSummary, roles []types.RoleSummary, sessionID string) (sessionScope, bool) {
	for _, wsSummary := range workspaces {
		ws, err := s.workspaces.LoadWorkspace(ctx, wsSummary.ID)
		if err != nil {
			continue
		}
		cwd := primaryWorkspaceDir(ws)
		for _, r := range roles {
			if _, err := s.sessions.LoadWorkspaceSession(ctx, ws.ID, r.ID, sessionID); err == nil {
				return sessionScope{
					externalID:   sessionID,
					boxSessionID: sessionID,
					workspaceID:  ws.ID,
					roleID:       r.ID,
					cwd:          cwd,
				}, true
			}
		}
	}
	return sessionScope{}, false
}

type timedSessionInfo struct {
	info       SessionInfo
	lastActive time.Time
}

func (s *system) listAllSessionInfos(ctx context.Context, boundCWDs map[string]string, filterCWD string, filterWorkspaceID string) ([]SessionInfo, error) {
	roles, err := s.roles.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	workspaces, err := s.workspaces.ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}

	collected := s.collectWorkspaceSessionInfos(ctx, workspaces, roles, boundCWDs, filterCWD, filterWorkspaceID)
	if filterWorkspaceID == "" {
		collected = append(collected, s.collectRoleSessionInfos(ctx, roles, boundCWDs, filterCWD)...)
	}

	sort.SliceStable(collected, func(i, j int) bool {
		if !collected[i].lastActive.Equal(collected[j].lastActive) {
			return collected[i].lastActive.After(collected[j].lastActive)
		}
		return collected[i].info.SessionID < collected[j].info.SessionID
	})

	out := make([]SessionInfo, 0, len(collected))
	for _, entry := range collected {
		out = append(out, entry.info)
	}
	return out, nil
}

func (s *system) collectWorkspaceSessionInfos(ctx context.Context, workspaces []types.WorkspaceSummary, roles []types.RoleSummary, boundCWDs map[string]string, filterCWD string, filterWorkspaceID string) []timedSessionInfo {
	var collected []timedSessionInfo
	for _, wsSummary := range workspaces {
		if filterCWD != "" && filterWorkspaceID != wsSummary.ID {
			continue
		}
		ws, err := s.workspaces.LoadWorkspace(ctx, wsSummary.ID)
		if err != nil {
			continue
		}
		wsCWD := primaryWorkspaceDir(ws)
		collected = append(collected, s.collectSingleWorkspaceInfos(ctx, ws.ID, wsCWD, roles, boundCWDs)...)
	}
	return collected
}

func (s *system) collectSingleWorkspaceInfos(ctx context.Context, workspaceID string, wsCWD string, roles []types.RoleSummary, boundCWDs map[string]string) []timedSessionInfo {
	var out []timedSessionInfo
	for _, r := range roles {
		list, err := s.sessions.ListWorkspaceSessions(ctx, workspaceID, r.ID)
		if err != nil {
			continue
		}
		for _, item := range list {
			out = append(out, timedSessionInfo{
				info: SessionInfo{
					SessionID: item.ID,
					CWD:       firstString(boundCWDs[item.ID], wsCWD),
					Title:     item.Title,
					UpdatedAt: item.UpdatedAt.UTC().Format(time.RFC3339),
				},
				lastActive: item.LastActive,
			})
		}
	}
	return out
}

func (s *system) collectRoleSessionInfos(ctx context.Context, roles []types.RoleSummary, boundCWDs map[string]string, filterCWD string) []timedSessionInfo {
	var out []timedSessionInfo
	for _, r := range roles {
		list, err := s.sessions.ListSessions(ctx, r.ID)
		if err != nil {
			continue
		}
		for _, item := range list {
			cwd := boundCWDs[item.ID]
			if filterCWD != "" && cleanComparablePath(cwd) != filterCWD {
				continue
			}
			out = append(out, timedSessionInfo{
				info: SessionInfo{
					SessionID: item.ID,
					CWD:       cwd,
					Title:     item.Title,
					UpdatedAt: item.UpdatedAt.UTC().Format(time.RFC3339),
				},
				lastActive: item.LastActive,
			})
		}
	}
	return out
}

func primaryWorkspaceDir(ws types.Workspace) string {
	if len(ws.Directories) == 0 {
		return ""
	}
	return strings.TrimSpace(ws.Directories[0].Path)
}

func firstString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
