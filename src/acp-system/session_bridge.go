package acpsystem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

type boundSession struct {
	externalID   string
	boxSessionID string
	workspaceID  string
	roleID       string
	cwd          string
	activeTurn   *activePromptTurn
}

type activePromptTurn struct {
	mu            sync.Mutex
	runID         string
	cancelPending bool
	cancelFns     []context.CancelFunc
	cancelRunFn   func(runID string)
}

func newActivePromptTurn(cancelRunFn func(runID string)) *activePromptTurn {
	return &activePromptTurn{cancelRunFn: cancelRunFn}
}

func (t *activePromptTurn) setRunID(runID string) {
	t.mu.Lock()
	t.runID = runID
	shouldCancel := t.cancelPending
	t.mu.Unlock()
	if shouldCancel && runID != "" {
		t.cancelRunFn(runID)
	}
}

func (t *activePromptTurn) registerCancel(fn context.CancelFunc) {
	t.mu.Lock()
	t.cancelFns = append(t.cancelFns, fn)
	t.mu.Unlock()
}

func (t *activePromptTurn) cancel() {
	t.mu.Lock()
	t.cancelPending = true
	runID := t.runID
	fns := append([]context.CancelFunc(nil), t.cancelFns...)
	t.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	if runID != "" {
		t.cancelRunFn(runID)
	}
}

type turnStreamer struct {
	conn         *acpConnection
	externalID   string
	boxSessionID string
	workspaceID  string
	roleID       string
	runID        string
	isCompact    bool
	turnCtx      context.Context

	seenTools        map[string]bool
	emittedContent   map[string]string
	emittedReasoning map[string]string
	lastToolPreview  map[string]string
	lastUsage        *PromptUsage

	permMu       sync.Mutex
	pendingPerms map[string]context.CancelFunc
	askedPerms   map[string]bool
	permWG       sync.WaitGroup
}

func newTurnStreamer(conn *acpConnection, bound sessionScope, runID string, isCompact bool, turnCtx context.Context) *turnStreamer {
	return &turnStreamer{
		conn:             conn,
		externalID:       bound.externalID,
		boxSessionID:     bound.boxSessionID,
		workspaceID:      bound.workspaceID,
		roleID:           bound.roleID,
		runID:            runID,
		isCompact:        isCompact,
		turnCtx:          turnCtx,
		seenTools:        make(map[string]bool),
		emittedContent:   make(map[string]string),
		emittedReasoning: make(map[string]string),
		lastToolPreview:  make(map[string]string),
		pendingPerms:     make(map[string]context.CancelFunc),
		askedPerms:       make(map[string]bool),
	}
}

type sessionScope struct {
	externalID   string
	boxSessionID string
	workspaceID  string
	roleID       string
	cwd          string
}

func (c *acpConnection) runPromptTurn(ctx context.Context, req PromptRequest) (any, error) {
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: "sessionId is required"}
	}
	message, attachments, err := MapPromptBlocksToRunInput(req.Prompt)
	if err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
	}

	turn := newActivePromptTurn(func(runID string) {
		_ = c.sys.runtime.CancelRun(context.Background(), runID)
	})
	scope, err := c.acquireActiveTurn(ctx, sessionID, turn)
	if err != nil {
		return nil, err
	}
	defer c.releaseActiveTurn(sessionID, turn)

	return c.executeTurn(ctx, scope, turn, message, attachments)
}

func (c *acpConnection) acquireActiveTurn(ctx context.Context, externalID string, turn *activePromptTurn) (sessionScope, error) {
	bound, err := c.ensureBoundSession(ctx, externalID)
	if err != nil {
		return sessionScope{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if bound.activeTurn != nil {
		return sessionScope{}, &RPCError{Code: ErrCodeInvalidParams, Message: "session already has an active prompt turn"}
	}
	bound.activeTurn = turn
	return sessionScope{
		externalID:   bound.externalID,
		boxSessionID: bound.boxSessionID,
		workspaceID:  bound.workspaceID,
		roleID:       bound.roleID,
		cwd:          bound.cwd,
	}, nil
}

func (c *acpConnection) releaseActiveTurn(externalID string, turn *activePromptTurn) {
	c.mu.Lock()
	if bound, ok := c.sessions[externalID]; ok && bound.activeTurn == turn {
		bound.activeTurn = nil
	}
	c.mu.Unlock()
}

func (c *acpConnection) executeTurn(ctx context.Context, scope sessionScope, turn *activePromptTurn, message string, attachments []types.RunAttachment) (any, error) {
	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()

	events, unsubscribe, err := c.sys.runtime.Subscribe(subCtx)
	if err != nil {
		return nil, &RPCError{Code: ErrCodeInternalError, Message: fmt.Sprintf("subscribe runtime events: %v", err)}
	}
	defer unsubscribe()

	runReq := types.RunRequest{
		RoleID:      scope.roleID,
		WorkspaceID: scope.workspaceID,
		SessionID:   scope.boxSessionID,
		Message:     message,
		Attachments: attachments,
		Origin:      types.RunOriginMessage,
	}
	state, err := c.sys.runtime.StartRun(ctx, runReq)
	if err != nil {
		return nil, mapRuntimeStartError(err)
	}
	if state.Status == types.RunStatusFailed {
		return nil, &RPCError{
			Code:    ErrCodeInternalError,
			Message: runFailureMessage(state),
			Data:    state.Error,
		}
	}

	turn.setRunID(state.ID)

	turnCtx, turnCancel := context.WithCancel(ctx)
	defer turnCancel()
	turn.registerCancel(turnCancel)

	isCompact := strings.TrimSpace(message) == "/compact"
	streamer := newTurnStreamer(c, scope, state.ID, isCompact, turnCtx)
	defer streamer.cleanupPermissions()

	return streamer.loop(ctx, events)
}

func (st *turnStreamer) loop(reqCtx context.Context, events <-chan types.RunEvent) (any, error) {
	for {
		select {
		case <-reqCtx.Done():
			_ = st.conn.sys.runtime.CancelRun(context.Background(), st.runID)
			st.cancelAllPermissions()
			return nil, &RPCError{Code: ErrCodeRequestCancelled, Message: "prompt request cancelled"}
		case event, ok := <-events:
			if !ok {
				return nil, &RPCError{Code: ErrCodeInternalError, Message: "runtime event stream closed unexpectedly"}
			}
			if event.RunID != st.runID {
				continue
			}
			done, resp, err := st.handleEvent(event)
			if done {
				return resp, err
			}
		}
	}
}

func (st *turnStreamer) handleEvent(event types.RunEvent) (bool, any, error) {
	switch event.Type {
	case "assistant_message_delta":
		if delta, ok := event.Payload.(types.RunMessageDelta); ok {
			st.onMessageDelta(delta)
		}
	case "assistant_message_update":
		if update, ok := event.Payload.(types.RunAssistantMessageUpdate); ok {
			st.onMessageUpdate(update)
		}
	case "tool_requested":
		if plan, ok := event.Payload.(types.ToolRunPlan); ok {
			st.onToolRequested(plan)
		}
	case "tool_output_update":
		if out, ok := event.Payload.(types.ToolOutputUpdateEventPayload); ok {
			st.onToolOutputUpdate(out)
		}
	case "tool_confirmation_required":
		if plan, ok := event.Payload.(types.ToolRunPlan); ok {
			st.triggerPermissionFromPlan(plan)
		}
	case "tool_confirmation_applied", "tool_confirmation_rejected":
		if dec, ok := event.Payload.(types.PermissionDecision); ok {
			st.resolvePermission(dec.ID)
		}
	case "model_output":
		if resp, ok := event.Payload.(types.ModelResponse); ok {
			st.onModelOutput(resp)
		}
	case "run_completed":
		return true, st.onRunCompleted(), nil
	case "run_cancelled":
		st.cancelAllPermissions()
		return true, PromptResponse{StopReason: StopReasonCancelled}, nil
	case "run_failed":
		st.cancelAllPermissions()
		state, _ := event.Payload.(types.RunState)
		return true, nil, &RPCError{
			Code:    ErrCodeInternalError,
			Message: runFailureMessage(state),
			Data:    state.Error,
		}
	}
	return false, nil, nil
}

func (st *turnStreamer) onMessageDelta(delta types.RunMessageDelta) {
	msgID := delta.MessageID
	if delta.ReasoningReset {
		st.emittedReasoning[msgID] = ""
	}
	if delta.ReasoningDelta != "" {
		st.emittedReasoning[msgID] += delta.ReasoningDelta
		st.emitUpdate(buildTextChunkUpdate("agent_thought_chunk", delta.ReasoningDelta, msgID))
	}
	if delta.ContentReset {
		st.emittedContent[msgID] = ""
	}
	if delta.ContentDelta != "" {
		st.emittedContent[msgID] += delta.ContentDelta
		st.emitUpdate(buildTextChunkUpdate("agent_message_chunk", delta.ContentDelta, msgID))
	}
	for _, part := range delta.PartsDelta {
		if part.Type == "tool" {
			st.emitToolPart(part)
		}
	}
}

func (st *turnStreamer) onMessageUpdate(update types.RunAssistantMessageUpdate) {
	msg := update.Message
	st.emitMissingSnapshotChunks(msg)
	for _, part := range msg.Parts {
		if part.Type != "tool" {
			continue
		}
		st.emitToolPart(part)
		if part.State == "needs_confirmation" && part.Decision != nil && strings.TrimSpace(part.Decision.ID) != "" {
			st.triggerPermissionFromPart(part)
		}
	}
	if msg.ContextTokens != nil {
		st.emitUpdate(map[string]any{
			"sessionUpdate": "usage_update",
			"used":          *msg.ContextTokens,
		})
	}
}

func (st *turnStreamer) emitMissingSnapshotChunks(msg types.Message) {
	fullReasoning := collectReasoningText(msg.Parts)
	if fullReasoning != "" && st.emittedReasoning[msg.ID] == "" {
		st.emittedReasoning[msg.ID] = fullReasoning
		st.emitUpdate(buildTextChunkUpdate("agent_thought_chunk", fullReasoning, msg.ID))
	}
	if msg.Content != "" && st.emittedContent[msg.ID] == "" {
		st.emittedContent[msg.ID] = msg.Content
		st.emitUpdate(buildTextChunkUpdate("agent_message_chunk", msg.Content, msg.ID))
	}
}

func (st *turnStreamer) onToolRequested(plan types.ToolRunPlan) {
	toolCallID := toolCallIDForAction(plan.Action)
	if toolCallID == "" || st.seenTools[toolCallID] {
		return
	}
	st.seenTools[toolCallID] = true
	st.emitUpdate(buildToolCallStartUpdate(
		toolCallID,
		plan.Action.ToolName,
		plan.Action.Arguments,
		plan.WorkspaceFence,
		ToolCallStatusPending,
	))
}

func (st *turnStreamer) emitToolPart(part types.MessagePart) {
	toolCallID := toolCallIDForPart(part)
	if toolCallID == "" {
		return
	}
	status := MapToolPartState(part.State)
	if !st.seenTools[toolCallID] {
		st.seenTools[toolCallID] = true
		st.emitUpdate(buildToolCallStartUpdate(toolCallID, part.ToolName, part.Input, nil, status))
		if part.Result != nil || status == ToolCallStatusCompleted || status == ToolCallStatusFailed {
			st.emitUpdate(buildToolCallPartUpdate(toolCallID, part, status))
		}
		return
	}
	st.emitUpdate(buildToolCallPartUpdate(toolCallID, part, status))
}

func (st *turnStreamer) onToolOutputUpdate(out types.ToolOutputUpdateEventPayload) {
	callID := strings.TrimSpace(out.CallID)
	if callID == "" {
		return
	}
	prev := st.lastToolPreview[callID]
	delta := out.Preview
	if prev != "" && strings.HasPrefix(out.Preview, prev) {
		delta = out.Preview[len(prev):]
	}
	st.lastToolPreview[callID] = out.Preview
	if !st.seenTools[callID] {
		st.seenTools[callID] = true
		st.emitUpdate(buildToolCallStartUpdate(callID, out.ToolName, nil, nil, ToolCallStatusInProgress))
	}
	update := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    callID,
		"status":        ToolCallStatusInProgress,
		"content": []ToolCallContent{{
			Type:    "content",
			Content: &ContentBlock{Type: "text", Text: out.Preview},
		}},
		"_meta": map[string]any{
			"terminal_output_delta": map[string]any{
				"data": delta,
			},
		},
	}
	st.emitUpdate(update)
}

func (st *turnStreamer) onModelOutput(resp types.ModelResponse) {
	if resp.Usage == nil {
		return
	}
	st.lastUsage = &PromptUsage{
		InputTokens:  resp.Usage.InputTokens,
		OutputTokens: resp.Usage.OutputTokens,
		TotalTokens:  resp.Usage.TotalTokens,
	}
}

func (st *turnStreamer) onRunCompleted() PromptResponse {
	st.cancelAllPermissions()
	if st.isCompact {
		st.emitCompactionCompleted()
	}
	return PromptResponse{
		StopReason: StopReasonEndTurn,
		Usage:      st.lastUsage,
	}
}

func (st *turnStreamer) emitCompactionCompleted() {
	session, err := st.conn.sys.loadSessionByScope(context.Background(), st.workspaceID, st.roleID, st.boxSessionID)
	if err != nil {
		return
	}
	for i := len(session.Messages) - 1; i >= 0; i-- {
		msg := session.Messages[i]
		if msg.Type == types.MessageTypeSystemControl && msg.Control != nil && msg.Control.Kind == types.MessageControlKindCompressionSummary {
			st.emitUpdate(buildCompactionCompletedUpdate(msg))
			return
		}
	}
}

func (st *turnStreamer) triggerPermissionFromPlan(plan types.ToolRunPlan) {
	decisionID := strings.TrimSpace(plan.Decision.ID)
	if decisionID == "" {
		return
	}
	toolCallID := toolCallIDForAction(plan.Action)
	if toolCallID == "" {
		toolCallID = decisionID
	}
	toolCall := ToolCallPayload{
		ToolCallID: toolCallID,
		Title:      permissionTitle(plan.Action.ToolName, plan.Decision.Reason),
		Name:       plan.Action.ToolName,
		Kind:       MapToolKind(plan.Action.ToolName),
		Status:     ToolCallStatusPending,
		Locations:  ExtractToolLocations(plan.Action.ToolName, plan.Action.Arguments, plan.WorkspaceFence),
		RawInput:   plan.Action.Arguments,
	}
	st.launchPermissionRequest(decisionID, toolCall, BuildPermissionOptions(plan))
}

func (st *turnStreamer) triggerPermissionFromPart(part types.MessagePart) {
	decisionID := strings.TrimSpace(part.Decision.ID)
	if decisionID == "" {
		return
	}
	toolCallID := toolCallIDForPart(part)
	if toolCallID == "" {
		toolCallID = decisionID
	}
	toolName := part.Decision.ToolName
	if strings.TrimSpace(toolName) == "" {
		toolName = part.ToolName
	}
	toolCall := ToolCallPayload{
		ToolCallID: toolCallID,
		Title:      permissionTitle(part.ToolName, part.Decision.Reason),
		Name:       toolName,
		Kind:       MapToolKind(toolName),
		Status:     ToolCallStatusPending,
		Locations:  ExtractToolLocations(toolName, part.Input, nil),
		RawInput:   part.Input,
	}
	plan := types.ToolRunPlan{
		Action: types.ToolAction{ID: part.Decision.ActionID, ToolName: toolName, Arguments: part.Input},
		Decision: types.PermissionDecision{
			ID:       decisionID,
			ActionID: part.Decision.ActionID,
			ToolName: toolName,
			Status:   part.Decision.Status,
			Reason:   part.Decision.Reason,
		},
		PlanStatus: types.ToolPlanStatusNeedsConfirmation,
	}
	st.launchPermissionRequest(decisionID, toolCall, BuildPermissionOptions(plan))
}

func (st *turnStreamer) launchPermissionRequest(decisionID string, toolCall ToolCallPayload, options []PermissionOption) {
	st.permMu.Lock()
	if st.askedPerms[decisionID] {
		st.permMu.Unlock()
		return
	}
	st.askedPerms[decisionID] = true
	permCtx, permCancel := context.WithCancel(st.turnCtx)
	st.pendingPerms[decisionID] = permCancel
	st.permWG.Add(1)
	st.permMu.Unlock()

	go func() {
		defer st.permWG.Done()
		defer st.resolvePermission(decisionID)

		req := RequestPermissionRequest{
			SessionID: st.externalID,
			ToolCall:  toolCall,
			Options:   options,
		}
		rawResp, err := st.conn.rpc.SendRequest(permCtx, MethodSessionRequestPerm, req)
		if err != nil {
			// Context cancelled (resolved externally by another client, or turn cancelled/closed).
			return
		}
		var permResp RequestPermissionResponse
		if err := json.Unmarshal(rawResp, &permResp); err != nil {
			st.submitConfirmationBestEffort(decisionID, false, false, "invalid permission response")
			return
		}
		approved, remember, cancelled := MapPermissionOutcome(permResp.Outcome, options)
		reason := ""
		if cancelled {
			reason = "cancelled"
		}
		st.submitConfirmationBestEffort(decisionID, approved, remember, reason)
	}()
}

func (st *turnStreamer) submitConfirmationBestEffort(decisionID string, approved bool, remember bool, reason string) {
	conf := types.ToolConfirmation{
		ID:                 utils.NewID("confirm"),
		DecisionID:         decisionID,
		Approved:           approved,
		RememberForSession: remember,
		Reason:             reason,
		CreatedAt:          time.Now().UTC(),
	}
	// Another client may have already resolved the same confirmation decision; ignore errors here.
	_ = st.conn.sys.runtime.SubmitToolConfirmation(context.Background(), conf)
}

func (st *turnStreamer) resolvePermission(decisionID string) {
	st.permMu.Lock()
	cancel, ok := st.pendingPerms[decisionID]
	if ok {
		delete(st.pendingPerms, decisionID)
	}
	st.permMu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (st *turnStreamer) cancelAllPermissions() {
	st.permMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(st.pendingPerms))
	for id, fn := range st.pendingPerms {
		cancels = append(cancels, fn)
		delete(st.pendingPerms, id)
	}
	st.permMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (st *turnStreamer) cleanupPermissions() {
	st.cancelAllPermissions()
	st.permWG.Wait()
}

func (st *turnStreamer) emitUpdate(update map[string]any) {
	_ = st.conn.sendSessionUpdate(context.Background(), st.externalID, update)
}

func collectReasoningText(parts []types.MessagePart) string {
	var b strings.Builder
	for _, part := range parts {
		if part.Type == "reasoning" && part.Text != "" {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func toolCallIDForAction(action types.ToolAction) string {
	if id := strings.TrimSpace(action.CallRef); id != "" {
		return id
	}
	return strings.TrimSpace(action.ID)
}

func permissionTitle(toolName string, reason string) string {
	tool := strings.TrimSpace(toolName)
	why := strings.TrimSpace(reason)
	if tool != "" && why != "" {
		return tool + ": " + why
	}
	if tool != "" {
		return tool
	}
	if why != "" {
		return why
	}
	return "Tool permission required"
}

func runFailureMessage(state types.RunState) string {
	if state.Error != nil && strings.TrimSpace(state.Error.Message) != "" {
		return state.Error.Message
	}
	if strings.TrimSpace(state.Reason) != "" {
		return state.Reason
	}
	return "agent run failed"
}

func mapRuntimeStartError(err error) error {
	if isNotFoundError(err) {
		return &RPCError{Code: ErrCodeResourceNotFound, Message: err.Error()}
	}
	return &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var appErr *apperrors.AppError
	if errors.As(err, &appErr) && strings.HasSuffix(appErr.Code, ".not_found") {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "not found")
}
