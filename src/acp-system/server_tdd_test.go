package acpsystem

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

const testEventTimeout = 3 * time.Second

// ============================================================================
// In-Memory Full-Duplex Transport & JSON-RPC 2.0 ACP Test Client Harness
// ============================================================================

type memPipeTransport struct {
	readCh      <-chan []byte
	writeCh     chan<- []byte
	peerClosed  <-chan struct{}
	localClosed chan struct{}
	closeOnce   sync.Once
}

func newMemPipeTransportPair() (*memPipeTransport, *memPipeTransport) {
	c2s := make(chan []byte, 256)
	s2c := make(chan []byte, 256)
	serverClosed := make(chan struct{})
	clientClosed := make(chan struct{})
	server := &memPipeTransport{
		readCh:      c2s,
		writeCh:     s2c,
		peerClosed:  clientClosed,
		localClosed: serverClosed,
	}
	client := &memPipeTransport{
		readCh:      s2c,
		writeCh:     c2s,
		peerClosed:  serverClosed,
		localClosed: clientClosed,
	}
	return server, client
}

func (p *memPipeTransport) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case msg := <-p.readCh:
		return append([]byte(nil), msg...), nil
	default:
	}
	select {
	case msg := <-p.readCh:
		return append([]byte(nil), msg...), nil
	case <-p.peerClosed:
		select {
		case msg := <-p.readCh:
			return append([]byte(nil), msg...), nil
		default:
			return nil, io.EOF
		}
	case <-p.localClosed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *memPipeTransport) WriteMessage(ctx context.Context, payload []byte) error {
	select {
	case <-p.localClosed:
		return io.ErrClosedPipe
	case <-p.peerClosed:
		return io.ErrClosedPipe
	default:
	}
	cp := append([]byte(nil), payload...)
	select {
	case p.writeCh <- cp:
		return nil
	case <-p.localClosed:
		return io.ErrClosedPipe
	case <-p.peerClosed:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *memPipeTransport) Close() error {
	p.closeOnce.Do(func() {
		close(p.localClosed)
	})
	return nil
}

type recordedNotification struct {
	WireSeq int64
	Message RPCMessage
}

type recordedSessionUpdate struct {
	WireSeq      int64
	Notification SessionNotification
}

type rpcResponseEntry struct {
	WireSeq int64
	Message RPCMessage
}

type permissionRequestHandler func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError)

type testACPClient struct {
	t               *testing.T
	ctx             context.Context
	cancel          context.CancelFunc
	serverTransport *memPipeTransport
	clientTransport *memPipeTransport

	nextID atomic.Int64

	mu                 sync.Mutex
	wireSeq            int64
	pending            map[string]chan rpcResponseEntry
	notifications      []recordedNotification
	sessionUpdates     []recordedSessionUpdate
	permissionRequests []RequestPermissionRequest
	unmatchedResponses []RPCMessage
	permHandler        permissionRequestHandler
	notifySignal       chan struct{}

	readDone  chan struct{}
	serveDone chan struct{}
	serveMu   sync.Mutex
	serveErr  error
}

func newTestACPClient(t *testing.T, sys System) *testACPClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	serverTransport, clientTransport := newMemPipeTransportPair()
	c := &testACPClient{
		t:               t,
		ctx:             ctx,
		cancel:          cancel,
		serverTransport: serverTransport,
		clientTransport: clientTransport,
		pending:         make(map[string]chan rpcResponseEntry),
		notifySignal:    make(chan struct{}, 1),
		readDone:        make(chan struct{}),
		serveDone:       make(chan struct{}),
	}

	go func() {
		defer close(c.serveDone)
		defer func() { _ = serverTransport.Close() }()
		err := sys.ServeTransport(ctx, serverTransport)
		c.serveMu.Lock()
		c.serveErr = err
		c.serveMu.Unlock()
	}()

	go c.readLoop()

	t.Cleanup(func() {
		cancel()
		_ = clientTransport.Close()
		_ = serverTransport.Close()
		<-c.readDone
		<-c.serveDone
	})

	return c
}

func (c *testACPClient) setPermissionHandler(handler permissionRequestHandler) {
	c.mu.Lock()
	c.permHandler = handler
	c.mu.Unlock()
}

func (c *testACPClient) readLoop() {
	defer close(c.readDone)
	defer c.failAllPending()
	for {
		raw, err := c.clientTransport.ReadMessage(c.ctx)
		if err != nil {
			return
		}
		var msg RPCMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			c.t.Errorf("testACPClient: invalid JSON-RPC frame from agent: %v (%s)", err, string(raw))
			return
		}

		hasID := hasRPCID(msg.ID)
		c.mu.Lock()
		c.wireSeq++
		seq := c.wireSeq
		switch {
		case msg.Method != "" && !hasID:
			c.notifications = append(c.notifications, recordedNotification{WireSeq: seq, Message: msg})
			if msg.Method == MethodSessionUpdate && len(msg.Params) > 0 {
				var notif SessionNotification
				if err := json.Unmarshal(msg.Params, &notif); err == nil {
					c.sessionUpdates = append(c.sessionUpdates, recordedSessionUpdate{
						WireSeq:      seq,
						Notification: notif,
					})
				}
			}
			c.signalNotifyLocked()
			c.mu.Unlock()
		case msg.Method != "" && hasID:
			handler := c.permHandler
			c.mu.Unlock()
			go c.handleAgentRequest(msg, handler)
		default:
			key := canonicalRPCID(msg.ID)
			ch, ok := c.pending[key]
			if ok {
				delete(c.pending, key)
			} else {
				c.unmatchedResponses = append(c.unmatchedResponses, msg)
			}
			c.mu.Unlock()
			if ok {
				ch <- rpcResponseEntry{WireSeq: seq, Message: msg}
				close(ch)
			}
		}
	}
}

func (c *testACPClient) handleAgentRequest(msg RPCMessage, handler permissionRequestHandler) {
	if msg.Method == MethodSessionRequestPerm {
		var req RequestPermissionRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			_ = c.sendRawResponse(msg.ID, nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		c.mu.Lock()
		c.permissionRequests = append(c.permissionRequests, req)
		c.signalNotifyLocked()
		c.mu.Unlock()
		if handler == nil {
			_ = c.sendRawResponse(msg.ID, nil, &RPCError{Code: ErrCodeInternalError, Message: "no permission handler configured"})
			return
		}
		resp, rpcErr := handler(c.ctx, msg.ID, req)
		if resp == nil && rpcErr == nil {
			// Intentionally withhold response (used by multi-client race test).
			return
		}
		_ = c.sendRawResponse(msg.ID, resp, rpcErr)
		return
	}
	_ = c.sendRawResponse(msg.ID, nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "unsupported client method: " + msg.Method})
}

func (c *testACPClient) sendRawResponse(id json.RawMessage, result any, rpcErr *RPCError) error {
	env := RPCMessage{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rpcErr,
	}
	if rpcErr == nil {
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		env.Result = raw
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return c.clientTransport.WriteMessage(c.ctx, payload)
}

func (c *testACPClient) failAllPending() {
	c.mu.Lock()
	pending := c.pending
	c.pending = make(map[string]chan rpcResponseEntry)
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

func (c *testACPClient) signalNotifyLocked() {
	select {
	case c.notifySignal <- struct{}{}:
	default:
	}
}

func (c *testACPClient) getServeErr() error {
	c.serveMu.Lock()
	defer c.serveMu.Unlock()
	return c.serveErr
}

func (c *testACPClient) callAsync(method string, params any) (json.RawMessage, <-chan rpcResponseEntry, error) {
	idNum := c.nextID.Add(1)
	idRaw := json.RawMessage(strconv.FormatInt(idNum, 10))
	key := canonicalRPCID(idRaw)

	var paramsRaw json.RawMessage
	if params != nil {
		var err error
		paramsRaw, err = json.Marshal(params)
		if err != nil {
			return nil, nil, err
		}
	}
	env := RPCMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  paramsRaw,
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return nil, nil, err
	}

	respCh := make(chan rpcResponseEntry, 1)
	c.mu.Lock()
	c.pending[key] = respCh
	c.mu.Unlock()

	if err := c.clientTransport.WriteMessage(c.ctx, payload); err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return idRaw, nil, err
	}
	return idRaw, respCh, nil
}

func (c *testACPClient) waitResponse(t *testing.T, method string, respCh <-chan rpcResponseEntry, timeout time.Duration) rpcResponseEntry {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case entry, ok := <-respCh:
		if !ok {
			<-c.serveDone
			t.Fatalf("RPC %s aborted because transport closed (ServeTransport err = %v)", method, c.getServeErr())
		}
		return entry
	case <-timer.C:
		t.Fatalf("timed out after %v waiting for RPC response to %s", timeout, method)
		return rpcResponseEntry{}
	}
}

func (c *testACPClient) callRaw(t *testing.T, method string, params any) rpcResponseEntry {
	t.Helper()
	_, respCh, err := c.callAsync(method, params)
	if err != nil {
		<-c.serveDone
		t.Fatalf("RPC %s write failed: %v (ServeTransport err = %v)", method, err, c.getServeErr())
	}
	return c.waitResponse(t, method, respCh, testEventTimeout)
}

func (c *testACPClient) call(t *testing.T, method string, params any, out any) rpcResponseEntry {
	t.Helper()
	entry := c.callRaw(t, method, params)
	if entry.Message.Error != nil {
		t.Fatalf("RPC %s returned unexpected error: code=%d message=%q data=%#v",
			method, entry.Message.Error.Code, entry.Message.Error.Message, entry.Message.Error.Data)
	}
	if out != nil && len(entry.Message.Result) > 0 {
		if err := json.Unmarshal(entry.Message.Result, out); err != nil {
			t.Fatalf("RPC %s unmarshal result into %T failed: %v (raw=%s)", method, out, err, string(entry.Message.Result))
		}
	}
	return entry
}

func (c *testACPClient) callExpectError(t *testing.T, method string, params any) *RPCError {
	t.Helper()
	entry := c.callRaw(t, method, params)
	if entry.Message.Error == nil {
		t.Fatalf("RPC %s expected error, got success result: %s", method, string(entry.Message.Result))
	}
	return entry.Message.Error
}

func (c *testACPClient) notify(t *testing.T, method string, params any) {
	t.Helper()
	var paramsRaw json.RawMessage
	if params != nil {
		var err error
		paramsRaw, err = json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal notification %s params: %v", method, err)
		}
	}
	env := RPCMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  paramsRaw,
	}
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal notification %s envelope: %v", method, err)
	}
	if err := c.clientTransport.WriteMessage(c.ctx, payload); err != nil {
		t.Fatalf("send notification %s: %v", method, err)
	}
}

func (c *testACPClient) initialize(t *testing.T, caps ClientCapabilities) InitializeResponse {
	t.Helper()
	var resp InitializeResponse
	c.call(t, MethodInitialize, InitializeRequest{
		ProtocolVersion:    ProtocolVersionV1,
		ClientCapabilities: caps,
		ClientInfo: &Implementation{
			Name:    "acp-tdd-client",
			Version: "1.0.0",
		},
	}, &resp)
	return resp
}

func (c *testACPClient) sessionUpdatesSnapshot() []recordedSessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]recordedSessionUpdate, len(c.sessionUpdates))
	copy(out, c.sessionUpdates)
	return out
}

func (c *testACPClient) notificationsSnapshot() []recordedNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]recordedNotification, len(c.notifications))
	copy(out, c.notifications)
	return out
}

func (c *testACPClient) unmatchedResponsesSnapshot() []RPCMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]RPCMessage, len(c.unmatchedResponses))
	copy(out, c.unmatchedResponses)
	return out
}

func (c *testACPClient) waitSessionUpdate(t *testing.T, timeout time.Duration, pred func(SessionNotification) bool) recordedSessionUpdate {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		for _, item := range c.sessionUpdatesSnapshot() {
			if pred(item.Notification) {
				return item
			}
		}
		select {
		case <-c.notifySignal:
		case <-c.readDone:
			for _, item := range c.sessionUpdatesSnapshot() {
				if pred(item.Notification) {
					return item
				}
			}
			t.Fatalf("transport closed while waiting for matching session/update (ServeTransport err = %v)", c.getServeErr())
			return recordedSessionUpdate{}
		case <-timer.C:
			t.Fatalf("timed out after %v waiting for matching session/update (received %d updates)", timeout, len(c.sessionUpdatesSnapshot()))
			return recordedSessionUpdate{}
		}
	}
}

func (c *testACPClient) waitNotification(t *testing.T, timeout time.Duration, pred func(RPCMessage) bool) recordedNotification {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		for _, item := range c.notificationsSnapshot() {
			if pred(item.Message) {
				return item
			}
		}
		select {
		case <-c.notifySignal:
		case <-c.readDone:
			for _, item := range c.notificationsSnapshot() {
				if pred(item.Message) {
					return item
				}
			}
			t.Fatalf("transport closed while waiting for matching notification (ServeTransport err = %v)", c.getServeErr())
			return recordedNotification{}
		case <-timer.C:
			t.Fatalf("timed out after %v waiting for matching notification", timeout)
			return recordedNotification{}
		}
	}
}

func (c *testACPClient) closeClientTransport() {
	_ = c.clientTransport.Close()
}

func (c *testACPClient) waitServeDone(t *testing.T, timeout time.Duration) error {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-c.serveDone:
		return c.getServeErr()
	case <-timer.C:
		t.Fatalf("timed out after %v waiting for ServeTransport to exit", timeout)
		return nil
	}
}

func hasRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func canonicalRPCID(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return strings.TrimSpace(string(raw))
	}
	return buf.String()
}

// ============================================================================
// In-Memory Box System Test Doubles
// ============================================================================

type fakeACPRoles struct {
	mu    sync.RWMutex
	order []string
	roles map[string]types.Role
}

func newFakeACPRoles(roles ...types.Role) *fakeACPRoles {
	f := &fakeACPRoles{roles: make(map[string]types.Role, len(roles))}
	for _, r := range roles {
		f.add(r)
	}
	return f
}

func (f *fakeACPRoles) add(role types.Role) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.roles[role.ID]; !exists {
		f.order = append(f.order, role.ID)
	}
	f.roles[role.ID] = role
}

func (f *fakeACPRoles) ListRoles(ctx context.Context) ([]types.RoleSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]types.RoleSummary, 0, len(f.order))
	for _, id := range f.order {
		r := f.roles[id]
		out = append(out, types.RoleSummary{
			ID:        r.ID,
			Name:      r.Name,
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

func (f *fakeACPRoles) LoadRole(ctx context.Context, roleID string) (types.Role, error) {
	if err := ctx.Err(); err != nil {
		return types.Role{}, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	r, ok := f.roles[roleID]
	if !ok {
		return types.Role{}, apperrors.Wrap("role-prompt-system", "role.not_found", "role not found: "+roleID, os.ErrNotExist)
	}
	return r, nil
}

type fakeACPWorkspaces struct {
	mu         sync.RWMutex
	order      []string
	workspaces map[string]types.Workspace
}

func newFakeACPWorkspaces(workspaces ...types.Workspace) *fakeACPWorkspaces {
	f := &fakeACPWorkspaces{workspaces: make(map[string]types.Workspace, len(workspaces))}
	for _, w := range workspaces {
		f.add(w)
	}
	return f
}

func (f *fakeACPWorkspaces) add(ws types.Workspace) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.workspaces[ws.ID]; !exists {
		f.order = append(f.order, ws.ID)
	}
	f.workspaces[ws.ID] = ws
}

func (f *fakeACPWorkspaces) ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]types.WorkspaceSummary, 0, len(f.order))
	for _, id := range f.order {
		w := f.workspaces[id]
		out = append(out, types.WorkspaceSummary{
			ID:        w.ID,
			Name:      w.Name,
			UpdatedAt: w.UpdatedAt,
		})
	}
	return out, nil
}

func (f *fakeACPWorkspaces) LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return types.Workspace{}, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	w, ok := f.workspaces[workspaceID]
	if !ok {
		return types.Workspace{}, apperrors.Wrap("data-storage-system", "storage.not_found", "workspace not found: "+workspaceID, os.ErrNotExist)
	}
	return w, nil
}

type fakeACPProviders struct {
	mu           sync.RWMutex
	order        []string
	providers    map[string]types.Provider
	modelGroups  []types.ModelGroup
	capabilities types.Capabilities
}

func newFakeACPProviders(providers []types.Provider, groups []types.ModelGroup) *fakeACPProviders {
	f := &fakeACPProviders{
		providers:   make(map[string]types.Provider, len(providers)),
		modelGroups: append([]types.ModelGroup(nil), groups...),
		capabilities: types.Capabilities{
			Protocols: []types.CapabilityOption{
				{Value: string(types.ProviderProtocolOpenAI), Label: "OpenAI", Description: "OpenAI compatible"},
				{Value: string(types.ProviderProtocolAnthropicLatest), Label: "Anthropic", Description: "Anthropic latest"},
			},
			ReasoningEfforts: []types.CapabilityOption{
				{Value: string(types.ReasoningEffortAuto), Label: "Auto", Description: "Model default"},
				{Value: string(types.ReasoningEffortLow), Label: "Low", Description: "Light reasoning"},
				{Value: string(types.ReasoningEffortMedium), Label: "Medium", Description: "Balanced reasoning"},
				{Value: string(types.ReasoningEffortHigh), Label: "High", Description: "Deep reasoning"},
				{Value: string(types.ReasoningEffortXHigh), Label: "X High", Description: "Extended reasoning"},
				{Value: string(types.ReasoningEffortMax), Label: "Max", Description: "Maximum reasoning"},
			},
		},
	}
	for _, p := range providers {
		f.order = append(f.order, p.ID)
		f.providers[p.ID] = p
	}
	return f
}

func (f *fakeACPProviders) ListProviders(ctx context.Context) ([]types.ProviderSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]types.ProviderSummary, 0, len(f.order))
	for _, id := range f.order {
		p := f.providers[id]
		out = append(out, types.ProviderSummary{
			ID:                   p.ID,
			Name:                 p.Name,
			Protocol:             p.Protocol,
			RegisteredModelCount: len(p.RegisteredModels),
			UpdatedAt:            p.UpdatedAt,
		})
	}
	return out, nil
}

func (f *fakeACPProviders) LoadProvider(ctx context.Context, providerID string) (types.Provider, error) {
	if err := ctx.Err(); err != nil {
		return types.Provider{}, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	p, ok := f.providers[providerID]
	if !ok {
		return types.Provider{}, apperrors.Wrap("data-storage-system", "storage.not_found", "provider not found: "+providerID, os.ErrNotExist)
	}
	return p, nil
}

func (f *fakeACPProviders) LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]types.ModelGroup(nil), f.modelGroups...), nil
}

func (f *fakeACPProviders) Capabilities() types.Capabilities {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.capabilities
}

type fakeSessionKey struct {
	workspaceID string
	roleID      string
	sessionID   string
}

type fakeACPSessions struct {
	mu       sync.RWMutex
	seq      int
	created  int
	sessions map[fakeSessionKey]types.Session
}

func newFakeACPSessions() *fakeACPSessions {
	return &fakeACPSessions{
		sessions: make(map[fakeSessionKey]types.Session),
	}
}

func cloneTestSession(s types.Session) types.Session {
	cp := s
	if len(s.Messages) > 0 {
		cp.Messages = make([]types.Message, len(s.Messages))
		for i, m := range s.Messages {
			mc := m
			if len(m.Parts) > 0 {
				mc.Parts = append([]types.MessagePart(nil), m.Parts...)
			}
			if m.Control != nil {
				ctrl := *m.Control
				mc.Control = &ctrl
			}
			if m.ContextTokens != nil {
				v := *m.ContextTokens
				mc.ContextTokens = &v
			}
			cp.Messages[i] = mc
		}
	}
	if len(s.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(s.Metadata))
		for k, v := range s.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

func (f *fakeACPSessions) create(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error) {
	if err := ctx.Err(); err != nil {
		return types.Session{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.created++
	now := time.Now().UTC()
	sess := types.Session{
		ID:          fmt.Sprintf("sess-%d", f.seq),
		RoleID:      roleID,
		WorkspaceID: workspaceID,
		Title:       types.NormalizeSessionTitle(title),
		Status:      "active",
		Version:     1,
		CreatedAt:   now,
		UpdatedAt:   now,
		LastActive:  now,
	}
	f.sessions[fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sess.ID}] = sess
	return cloneTestSession(sess), nil
}

func (f *fakeACPSessions) CreateSession(ctx context.Context, roleID string, title string) (types.Session, error) {
	return f.create(ctx, "", roleID, title)
}

func (f *fakeACPSessions) CreateWorkspaceSession(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error) {
	return f.create(ctx, workspaceID, roleID, title)
}

func (f *fakeACPSessions) load(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error) {
	if err := ctx.Err(); err != nil {
		return types.Session{}, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	sess, ok := f.sessions[fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sessionID}]
	if !ok {
		return types.Session{}, apperrors.Wrap("data-storage-system", "storage.not_found", "session not found: "+sessionID, os.ErrNotExist)
	}
	return cloneTestSession(sess), nil
}

func (f *fakeACPSessions) LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error) {
	return f.load(ctx, "", roleID, sessionID)
}

func (f *fakeACPSessions) LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error) {
	return f.load(ctx, workspaceID, roleID, sessionID)
}

func (f *fakeACPSessions) list(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]types.SessionSummary, 0)
	for key, sess := range f.sessions {
		if key.workspaceID != workspaceID || key.roleID != roleID {
			continue
		}
		out = append(out, types.SessionSummary{
			ID:           sess.ID,
			RoleID:       sess.RoleID,
			WorkspaceID:  sess.WorkspaceID,
			Title:        sess.Title,
			Status:       sess.Status,
			Version:      sess.Version,
			CreatedAt:    sess.CreatedAt,
			UpdatedAt:    sess.UpdatedAt,
			LastActive:   sess.LastActive,
			MessageCount: len(sess.Messages),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (f *fakeACPSessions) ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error) {
	return f.list(ctx, "", roleID)
}

func (f *fakeACPSessions) ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error) {
	return f.list(ctx, workspaceID, roleID)
}

func (f *fakeACPSessions) deleteSess(ctx context.Context, workspaceID string, roleID string, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sessionID}
	if _, ok := f.sessions[key]; !ok {
		return apperrors.Wrap("data-storage-system", "storage.not_found", "session not found: "+sessionID, os.ErrNotExist)
	}
	delete(f.sessions, key)
	return nil
}

func (f *fakeACPSessions) DeleteSession(ctx context.Context, roleID string, sessionID string) error {
	return f.deleteSess(ctx, "", roleID, sessionID)
}

func (f *fakeACPSessions) DeleteWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) error {
	return f.deleteSess(ctx, workspaceID, roleID, sessionID)
}

func (f *fakeACPSessions) updateTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error) {
	if err := ctx.Err(); err != nil {
		return types.Session{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sessionID}
	sess, ok := f.sessions[key]
	if !ok {
		return types.Session{}, apperrors.Wrap("data-storage-system", "storage.not_found", "session not found: "+sessionID, os.ErrNotExist)
	}
	sess.Title = types.NormalizeSessionTitle(title)
	sess.UpdatedAt = time.Now().UTC()
	sess.Version++
	f.sessions[key] = sess
	return cloneTestSession(sess), nil
}

func (f *fakeACPSessions) UpdateSessionTitle(ctx context.Context, roleID string, sessionID string, title string) (types.Session, error) {
	return f.updateTitle(ctx, "", roleID, sessionID, title)
}

func (f *fakeACPSessions) UpdateWorkspaceSessionTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error) {
	return f.updateTitle(ctx, workspaceID, roleID, sessionID, title)
}

func (f *fakeACPSessions) updateSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	if err := ctx.Err(); err != nil {
		return types.Session{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sessionID}
	sess, ok := f.sessions[key]
	if !ok {
		return types.Session{}, apperrors.Wrap("data-storage-system", "storage.not_found", "session not found: "+sessionID, os.ErrNotExist)
	}
	if patch.StreamEnabled != nil {
		sess.Metadata = types.PutStreamEnabledSessionMetadata(sess.Metadata, *patch.StreamEnabled)
	}
	if patch.ReasoningEffort != nil {
		raw := strings.TrimSpace(*patch.ReasoningEffort)
		effort := types.CanonicalReasoningEffort(types.ReasoningEffort(raw))
		if raw != "" && effort == "" {
			return types.Session{}, apperrors.New("data-storage-system", "storage.invalid_request", "reasoning effort is invalid")
		}
		if len(sess.Metadata) == 0 {
			sess.Metadata = map[string]string{}
		}
		delete(sess.Metadata, types.SessionMetadataReasoningEffort)
		if effort != "" {
			sess.Metadata[types.SessionMetadataReasoningEffort] = string(effort)
		}
	}
	if patch.ModelOverride != nil {
		if strings.TrimSpace(patch.ModelOverride.ModelID) == "" {
			sess.Metadata = types.ClearModelOverrideSessionMetadata(sess.Metadata)
		} else {
			normalized, ok := types.NormalizeModelOverrideCoordinate(*patch.ModelOverride)
			if !ok {
				return types.Session{}, apperrors.New("data-storage-system", "storage.invalid_request", "session model override is incomplete")
			}
			sess.Metadata = types.PutModelOverrideSessionMetadata(sess.Metadata, normalized)
		}
	}
	sess.UpdatedAt = time.Now().UTC()
	sess.Version++
	f.sessions[key] = sess
	return cloneTestSession(sess), nil
}

func (f *fakeACPSessions) UpdateSessionSettings(ctx context.Context, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	return f.updateSettings(ctx, "", roleID, sessionID, patch)
}

func (f *fakeACPSessions) UpdateWorkspaceSessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	return f.updateSettings(ctx, workspaceID, roleID, sessionID, patch)
}

func (f *fakeACPSessions) createdCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.created
}

func (f *fakeACPSessions) totalSessionCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.sessions)
}

func (f *fakeACPSessions) sessionsInScope(workspaceID string, roleID string) []types.Session {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]types.Session, 0)
	for key, sess := range f.sessions {
		if key.workspaceID == workspaceID && key.roleID == roleID {
			out = append(out, cloneTestSession(sess))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeACPSessions) onlySessionInScope(t *testing.T, workspaceID string, roleID string) types.Session {
	t.Helper()
	list := f.sessionsInScope(workspaceID, roleID)
	if len(list) != 1 {
		t.Fatalf("expected exactly 1 session in scope (workspace=%q, role=%q), got %d", workspaceID, roleID, len(list))
	}
	return list[0]
}

func (f *fakeACPSessions) appendMessages(workspaceID string, roleID string, sessionID string, msgs ...types.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeSessionKey{workspaceID: workspaceID, roleID: roleID, sessionID: sessionID}
	sess, ok := f.sessions[key]
	if !ok {
		return
	}
	sess.Messages = append(sess.Messages, msgs...)
	sess.UpdatedAt = time.Now().UTC()
	sess.Version++
	f.sessions[key] = sess
}

type fakeRuntimeSub struct {
	mu     sync.RWMutex
	ch     chan types.RunEvent
	closed chan struct{}
	isDone bool
	once   sync.Once
}

func newFakeRuntimeSub() *fakeRuntimeSub {
	return &fakeRuntimeSub{
		ch:     make(chan types.RunEvent, 256),
		closed: make(chan struct{}),
	}
}

func (s *fakeRuntimeSub) send(ev types.RunEvent) {
	s.mu.RLock()
	if s.isDone {
		s.mu.RUnlock()
		return
	}
	select {
	case s.ch <- ev:
	case <-s.closed:
	}
	s.mu.RUnlock()
}

func (s *fakeRuntimeSub) close() {
	s.once.Do(func() {
		close(s.closed)
		s.mu.Lock()
		s.isDone = true
		close(s.ch)
		s.mu.Unlock()
	})
}

type fakeACPRuntime struct {
	mu   sync.Mutex
	seq  int
	runs map[string]types.RunState
	subs map[*fakeRuntimeSub]struct{}

	startRequests []types.RunRequest
	confirmations []types.ToolConfirmation
	cancelledRuns []string

	startCh   chan types.RunRequest
	confirmCh chan types.ToolConfirmation
	cancelCh  chan string

	onStartRun           func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error)
	onSubmitConfirmation func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error
	onCancelRun          func(ctx context.Context, rt *fakeACPRuntime, runID string) error
}

func newFakeACPRuntime() *fakeACPRuntime {
	return &fakeACPRuntime{
		runs:      make(map[string]types.RunState),
		subs:      make(map[*fakeRuntimeSub]struct{}),
		startCh:   make(chan types.RunRequest, 32),
		confirmCh: make(chan types.ToolConfirmation, 32),
		cancelCh:  make(chan string, 32),
	}
}

func (rt *fakeACPRuntime) nextRunID() string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.seq++
	return fmt.Sprintf("run-%d", rt.seq)
}

func (rt *fakeACPRuntime) setRunState(state types.RunState) {
	rt.mu.Lock()
	rt.runs[state.ID] = state
	rt.mu.Unlock()
}

func (rt *fakeACPRuntime) publish(ev types.RunEvent) {
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("evt-%d", time.Now().UnixNano())
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	rt.mu.Lock()
	subs := make([]*fakeRuntimeSub, 0, len(rt.subs))
	for sub := range rt.subs {
		subs = append(subs, sub)
	}
	rt.mu.Unlock()
	for _, sub := range subs {
		sub.send(ev)
	}
}

func (rt *fakeACPRuntime) StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error) {
	rt.mu.Lock()
	rt.startRequests = append(rt.startRequests, request)
	handler := rt.onStartRun
	rt.mu.Unlock()
	select {
	case rt.startCh <- request:
	default:
	}
	if handler != nil {
		return handler(ctx, rt, request)
	}
	runID := rt.nextRunID()
	now := time.Now().UTC()
	state := types.RunState{
		ID:          runID,
		RoleID:      request.RoleID,
		WorkspaceID: request.WorkspaceID,
		SessionID:   request.SessionID,
		Stream:      request.Stream == nil || *request.Stream,
		Status:      types.RunStatusRunning,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	rt.setRunState(state)
	go func() {
		rt.publish(types.RunEvent{RunID: runID, WorkspaceID: request.WorkspaceID, Type: "run_started", Payload: state})
		done := state
		done.Status = types.RunStatusCompleted
		rt.setRunState(done)
		rt.publish(types.RunEvent{RunID: runID, WorkspaceID: request.WorkspaceID, Type: "run_completed", Payload: done})
	}()
	return state, nil
}

func (rt *fakeACPRuntime) SubmitToolConfirmation(ctx context.Context, confirmation types.ToolConfirmation) error {
	rt.mu.Lock()
	rt.confirmations = append(rt.confirmations, confirmation)
	handler := rt.onSubmitConfirmation
	rt.mu.Unlock()
	select {
	case rt.confirmCh <- confirmation:
	default:
	}
	if handler != nil {
		return handler(ctx, rt, confirmation)
	}
	return nil
}

func (rt *fakeACPRuntime) CancelRun(ctx context.Context, runID string) error {
	rt.mu.Lock()
	rt.cancelledRuns = append(rt.cancelledRuns, runID)
	handler := rt.onCancelRun
	rt.mu.Unlock()
	select {
	case rt.cancelCh <- runID:
	default:
	}
	if handler != nil {
		return handler(ctx, rt, runID)
	}
	rt.mu.Lock()
	state, ok := rt.runs[runID]
	if ok {
		state.Status = types.RunStatusCancelled
		state.UpdatedAt = time.Now().UTC()
		rt.runs[runID] = state
	}
	rt.mu.Unlock()
	if ok {
		rt.publish(types.RunEvent{RunID: runID, WorkspaceID: state.WorkspaceID, Type: "run_cancelled", Payload: state})
	}
	return nil
}

func (rt *fakeACPRuntime) GetRun(ctx context.Context, runID string) (types.RunState, error) {
	if err := ctx.Err(); err != nil {
		return types.RunState{}, err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	state, ok := rt.runs[runID]
	if !ok {
		return types.RunState{}, apperrors.Wrap("agent-runtime-system", "runtime.not_found", "run not found: "+runID, os.ErrNotExist)
	}
	return state, nil
}

func (rt *fakeACPRuntime) Subscribe(ctx context.Context) (<-chan types.RunEvent, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	sub := newFakeRuntimeSub()
	rt.mu.Lock()
	rt.subs[sub] = struct{}{}
	rt.mu.Unlock()
	unsubscribe := func() {
		rt.mu.Lock()
		delete(rt.subs, sub)
		rt.mu.Unlock()
		sub.close()
	}
	go func() {
		<-ctx.Done()
		unsubscribe()
	}()
	return sub.ch, unsubscribe, nil
}

func (rt *fakeACPRuntime) confirmationsSnapshot() []types.ToolConfirmation {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]types.ToolConfirmation(nil), rt.confirmations...)
}

func (rt *fakeACPRuntime) cancelledRunsSnapshot() []string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]string(nil), rt.cancelledRuns...)
}

// ============================================================================
// Common Fixture & Assertion Helpers
// ============================================================================

type testACPFixture struct {
	runtime    *fakeACPRuntime
	sessions   *fakeACPSessions
	roles      *fakeACPRoles
	workspaces *fakeACPWorkspaces
	providers  *fakeACPProviders
	system     System
}

func newDefaultACPFixture(t *testing.T) *testACPFixture {
	t.Helper()
	now := time.Now().UTC()
	roles := newFakeACPRoles(
		types.Role{ID: "role-default", Name: "Default Assistant", Description: "Default general role", CreatedAt: now, UpdatedAt: now},
		types.Role{ID: "role-repo", Name: "Repo Engineer", Description: "Repository engineer role", CreatedAt: now, UpdatedAt: now},
		types.Role{ID: "role-sub", Name: "Submodule Specialist", Description: "Submodule specialist role", CreatedAt: now, UpdatedAt: now},
	)
	workspaces := newFakeACPWorkspaces(
		types.Workspace{
			ID:                "ws-repo",
			Name:              "Repo Root",
			Directories:       []types.WorkspaceDirectory{{Path: "/repo", Alias: "repo"}},
			RegisteredRoleIDs: []string{"role-repo"},
			CreatedAt:         now,
			UpdatedAt:         now,
		},
		types.Workspace{
			ID:                "ws-sub",
			Name:              "Repo Submodule",
			Directories:       []types.WorkspaceDirectory{{Path: "/repo/sub", Alias: "sub"}},
			RegisteredRoleIDs: []string{"role-sub"},
			CreatedAt:         now,
			UpdatedAt:         now,
		},
	)
	providers := newFakeACPProviders(
		[]types.Provider{
			{
				ID:       "prov-1",
				Name:     "OpenAI",
				Protocol: types.ProviderProtocolOpenAI,
				RegisteredModels: []types.ProviderRegisteredModel{
					{
						ID:                     "gpt-5",
						SourceModelID:          "gpt-5",
						SupportsReasoning:      true,
						DefaultReasoningEffort: types.ReasoningEffortMedium,
					},
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		[]types.ModelGroup{
			{
				ID:   "grp-1",
				Name: "Core Group",
				Models: []types.ModelGroupModel{
					{
						ID:                     "smart",
						Strategy:               types.RotationStrategyFallback,
						SupportsReasoning:      true,
						DefaultReasoningEffort: types.ReasoningEffortHigh,
						Members: []types.ModelGroupMember{
							{ProviderID: "prov-1", ModelID: "gpt-5", Weight: 1},
						},
					},
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	)
	sessions := newFakeACPSessions()
	runtime := newFakeACPRuntime()
	sys, err := NewSystem(Config{
		AgentName:    "eucli-box",
		AgentTitle:   "Eucli Box",
		AgentVersion: "0.1.36",
	}, runtime, sessions, roles, workspaces, providers)
	if err != nil {
		t.Fatalf("NewSystem failed: %v", err)
	}
	return &testACPFixture{
		runtime:    runtime,
		sessions:   sessions,
		roles:      roles,
		workspaces: workspaces,
		providers:  providers,
		system:     sys,
	}
}

func intPtr(v int) *int { return &v }

func mustRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal(%#v): %v", v, err)
	}
	return raw
}

func findConfigOption(opts []SessionConfigOption, id string) (SessionConfigOption, bool) {
	for _, opt := range opts {
		if opt.ID == id {
			return opt, true
		}
	}
	return SessionConfigOption{}, false
}

func hasSelectOptionValue(opts []SessionConfigSelectOption, value string) bool {
	for _, o := range opts {
		if o.Value == value {
			return true
		}
	}
	return false
}

func findSelectOptionMatching(opts []SessionConfigSelectOption, pred func(SessionConfigSelectOption) bool) (SessionConfigSelectOption, bool) {
	for _, o := range opts {
		if pred(o) {
			return o, true
		}
	}
	return SessionConfigSelectOption{}, false
}

func hasSessionMode(modes []SessionMode, id string) bool {
	for _, m := range modes {
		if m.ID == id {
			return true
		}
	}
	return false
}

func updateTypeOf(update map[string]any) string {
	s, _ := update["sessionUpdate"].(string)
	return s
}

func updateContentText(update map[string]any) string {
	content, ok := update["content"].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := content["text"].(string)
	return text
}

func extractToolCallContentText(update map[string]any) string {
	items, ok := update["content"].([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if inner, ok := item["content"].(map[string]any); ok {
			if txt, ok := inner["text"].(string); ok {
				sb.WriteString(txt)
			}
		} else if txt, ok := item["text"].(string); ok {
			sb.WriteString(txt)
		}
	}
	return sb.String()
}

func extractTerminalOutputDeltaData(update map[string]any) (string, bool) {
	meta, ok := update["_meta"].(map[string]any)
	if !ok {
		return "", false
	}
	tod, ok := meta["terminal_output_delta"].(map[string]any)
	if !ok {
		return "", false
	}
	data, ok := tod["data"].(string)
	return data, ok
}

func extractCompactionSummary(update map[string]any) string {
	if s, ok := update["summary"].(string); ok && s != "" {
		return s
	}
	if s, ok := update["text"].(string); ok && s != "" {
		return s
	}
	if s, ok := update["content"].(string); ok && s != "" {
		return s
	}
	if m, ok := update["content"].(map[string]any); ok {
		if s, ok := m["text"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func hasAvailableCommand(update map[string]any, commandName string) bool {
	if updateTypeOf(update) != "available_commands_update" {
		return false
	}
	cmds, ok := update["availableCommands"].([]any)
	if !ok {
		return false
	}
	for _, raw := range cmds {
		cmd, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := cmd["name"].(string); name == commandName {
			return true
		}
	}
	return false
}

func waitChan[T any](t *testing.T, ch <-chan T, label string, timeout time.Duration) T {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		var zero T
		t.Fatalf("timed out after %v waiting for %s", timeout, label)
		return zero
	}
}

// ============================================================================
// 1. Initialize & Capabilities Negotiation
// ============================================================================

func TestACPInitializeAndCapabilities(t *testing.T) {
	fix := newDefaultACPFixture(t)
	if err := fix.system.Extensions().AdvertiseCapability("com.eucli/box", map[string]any{
		"relay":   true,
		"version": 1,
	}); err != nil {
		t.Fatalf("AdvertiseCapability failed: %v", err)
	}

	client := newTestACPClient(t, fix.system)
	entry := client.call(t, MethodInitialize, InitializeRequest{
		ProtocolVersion: 99, // client requests higher version; agent negotiates v1
		ClientInfo: &Implementation{
			Name:    "zed-acp",
			Version: "0.9.0",
		},
	}, nil)

	var resp InitializeResponse
	if err := json.Unmarshal(entry.Message.Result, &resp); err != nil {
		t.Fatalf("unmarshal InitializeResponse: %v", err)
	}
	if resp.ProtocolVersion != ProtocolVersionV1 {
		t.Fatalf("protocolVersion = %d, want %d", resp.ProtocolVersion, ProtocolVersionV1)
	}
	if resp.AgentInfo == nil || resp.AgentInfo.Name != "eucli-box" || resp.AgentInfo.Version != "0.1.36" {
		t.Fatalf("agentInfo = %#v, want name=eucli-box version=0.1.36", resp.AgentInfo)
	}
	if !resp.AgentCapabilities.LoadSession {
		t.Fatal("agentCapabilities.loadSession = false, want true")
	}
	if resp.AgentCapabilities.PromptCapabilities == nil ||
		!resp.AgentCapabilities.PromptCapabilities.Image ||
		!resp.AgentCapabilities.PromptCapabilities.EmbeddedContext {
		t.Fatalf("promptCapabilities = %#v, want image=true and embeddedContext=true", resp.AgentCapabilities.PromptCapabilities)
	}
	sc := resp.AgentCapabilities.SessionCapabilities
	if sc == nil || sc.List == nil || sc.Delete == nil || sc.Options == nil || sc.Title == nil || sc.Resume == nil || sc.Close == nil {
		t.Fatalf("sessionCapabilities = %#v, want list/delete/options/title/resume/close all advertised", sc)
	}

	// Verify wire JSON encodes each session capability as an object `{}` and preserves extension _meta.
	var rawResp map[string]any
	if err := json.Unmarshal(entry.Message.Result, &rawResp); err != nil {
		t.Fatalf("unmarshal raw initialize response: %v", err)
	}
	agentCaps, ok := rawResp["agentCapabilities"].(map[string]any)
	if !ok {
		t.Fatalf("missing agentCapabilities object in %#v", rawResp)
	}
	rawSessionCaps, ok := agentCaps["sessionCapabilities"].(map[string]any)
	if !ok {
		t.Fatalf("missing sessionCapabilities object in %#v", agentCaps)
	}
	for _, capKey := range []string{"list", "delete", "options", "title", "resume", "close"} {
		capObj, ok := rawSessionCaps[capKey].(map[string]any)
		if !ok {
			t.Fatalf("sessionCapabilities.%s = %#v, want JSON object {}", capKey, rawSessionCaps[capKey])
		}
		if len(capObj) != 0 {
			t.Fatalf("sessionCapabilities.%s = %#v, want empty object {}", capKey, capObj)
		}
	}

	meta, ok := agentCaps["_meta"].(map[string]any)
	if !ok {
		t.Fatalf("agentCapabilities._meta missing: %#v", agentCaps)
	}
	extCap, ok := meta["com.eucli/box"].(map[string]any)
	if !ok || extCap["relay"] != true {
		t.Fatalf("agentCapabilities._meta[\"com.eucli/box\"] = %#v, want relay=true", meta["com.eucli/box"])
	}
}

// ============================================================================
// 2. session/new Workspace Matching, Modes, ConfigOptions & Initial Config
// ============================================================================

func TestACPSessionNewWorkspaceMatchingAndConfigOptions(t *testing.T) {
	t.Run("longest_prefix_workspace_and_select_stream", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		client := newTestACPClient(t, fix.system)
		// Client does NOT advertise boolean config options.
		client.initialize(t, ClientCapabilities{})

		var resp NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{
			CWD:        "/repo/sub/deep/dir",
			MCPServers: []json.RawMessage{},
		}, &resp)

		if resp.SessionID == "" {
			t.Fatal("session/new returned empty sessionId")
		}
		stored := fix.sessions.onlySessionInScope(t, "ws-sub", "role-sub")
		if stored.WorkspaceID != "ws-sub" || stored.RoleID != "role-sub" {
			t.Fatalf("created session scope = (workspace=%q, role=%q), want (ws-sub, role-sub)", stored.WorkspaceID, stored.RoleID)
		}

		if resp.Modes == nil || resp.Modes.CurrentModeID != "role-sub" || !hasSessionMode(resp.Modes.AvailableModes, "role-sub") {
			t.Fatalf("modes = %#v, want currentModeId=role-sub in availableModes", resp.Modes)
		}

		roleOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDRole)
		if !ok || roleOpt.Category != ConfigCategoryMode || roleOpt.CurrentValue != "role-sub" {
			t.Fatalf("role config option = %#v (found=%v), want category=mode currentValue=role-sub", roleOpt, ok)
		}

		modelOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDModel)
		if !ok || modelOpt.Category != ConfigCategoryModel || modelOpt.CurrentValue != ModelValueDefault {
			t.Fatalf("model config option = %#v (found=%v), want category=model currentValue=default", modelOpt, ok)
		}
		if !hasSelectOptionValue(modelOpt.Options, ModelValueDefault) {
			t.Fatalf("model options %#v missing default", modelOpt.Options)
		}
		if _, ok := findSelectOptionMatching(modelOpt.Options, func(o SessionConfigSelectOption) bool {
			return strings.HasPrefix(o.Value, "group/") && strings.Contains(o.Value, "grp-1") && strings.Contains(o.Value, "smart")
		}); !ok {
			t.Fatalf("model options %#v missing group/... option for grp-1/smart", modelOpt.Options)
		}
		if _, ok := findSelectOptionMatching(modelOpt.Options, func(o SessionConfigSelectOption) bool {
			return strings.HasPrefix(o.Value, "provider/") && strings.Contains(o.Value, "prov-1") && strings.Contains(o.Value, "gpt-5")
		}); !ok {
			t.Fatalf("model options %#v missing provider/... option for prov-1/gpt-5", modelOpt.Options)
		}

		thoughtOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDThoughtLevel)
		if !ok || thoughtOpt.Category != ConfigCategoryThoughtLevel || !hasSelectOptionValue(thoughtOpt.Options, string(types.ReasoningEffortHigh)) {
			t.Fatalf("thought_level config option = %#v (found=%v), want category=thought_level with high option", thoughtOpt, ok)
		}

		streamOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDStream)
		if !ok || streamOpt.Category != ConfigCategoryModelConfig || streamOpt.Type != "select" || streamOpt.CurrentValue != StreamValueOn {
			t.Fatalf("stream config option = %#v (found=%v), want category=model_config type=select currentValue=on", streamOpt, ok)
		}
		if !hasSelectOptionValue(streamOpt.Options, StreamValueOn) || !hasSelectOptionValue(streamOpt.Options, StreamValueOff) {
			t.Fatalf("stream select options = %#v, want on and off", streamOpt.Options)
		}

		client.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
			return n.SessionID == resp.SessionID && hasAvailableCommand(n.Update, "compact")
		})
	})

	t.Run("unmatched_cwd_plain_session_boolean_stream_and_initial_config", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{
			Session: &ClientSessionCapabilities{
				ConfigOptions: &ClientConfigOptionsCapabilities{
					Boolean: &EmptyCapability{},
				},
			},
		})

		var resp NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{
			CWD:        "/unmatched/dir",
			MCPServers: []json.RawMessage{},
			ConfigOptions: []InitialConfigOptionValue{
				{ConfigID: ConfigIDThoughtLevel, Value: string(types.ReasoningEffortHigh)},
				{ConfigID: ConfigIDStream, Type: "boolean", Value: false},
			},
		}, &resp)

		if resp.SessionID == "" {
			t.Fatal("session/new returned empty sessionId")
		}
		stored := fix.sessions.onlySessionInScope(t, "", "role-default")
		if stored.WorkspaceID != "" || stored.RoleID != "role-default" {
			t.Fatalf("created plain session = (workspace=%q, role=%q), want (\"\", role-default)", stored.WorkspaceID, stored.RoleID)
		}
		if stored.Metadata[types.SessionMetadataReasoningEffort] != string(types.ReasoningEffortHigh) {
			t.Fatalf("persisted reasoningEffort = %q, want high", stored.Metadata[types.SessionMetadataReasoningEffort])
		}
		if types.StreamEnabledFromSessionMetadata(stored.Metadata) {
			t.Fatalf("persisted streamEnabled = true, want false (metadata=%#v)", stored.Metadata)
		}

		if resp.Modes == nil || resp.Modes.CurrentModeID != "role-default" {
			t.Fatalf("modes = %#v, want currentModeId=role-default", resp.Modes)
		}
		for _, expectedRole := range []string{"role-default", "role-repo", "role-sub"} {
			if !hasSessionMode(resp.Modes.AvailableModes, expectedRole) {
				t.Fatalf("availableModes %#v missing %s", resp.Modes.AvailableModes, expectedRole)
			}
		}

		streamOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDStream)
		if !ok || streamOpt.Category != ConfigCategoryModelConfig || streamOpt.Type != "boolean" {
			t.Fatalf("stream config option = %#v (found=%v), want category=model_config type=boolean", streamOpt, ok)
		}
		boolVal, isBool := streamOpt.CurrentValue.(bool)
		if !isBool || boolVal {
			t.Fatalf("stream boolean currentValue = %#v, want false", streamOpt.CurrentValue)
		}

		thoughtOpt, ok := findConfigOption(resp.ConfigOptions, ConfigIDThoughtLevel)
		if !ok || thoughtOpt.CurrentValue != string(types.ReasoningEffortHigh) {
			t.Fatalf("thought_level currentValue = %#v, want high", thoughtOpt.CurrentValue)
		}

		client.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
			return n.SessionID == resp.SessionID && hasAvailableCommand(n.Update, "compact")
		})
	})
}

// ============================================================================
// 3. session/options Snapshot Without Side Effects
// ============================================================================

func TestACPSessionOptionsSnapshotDoesNotCreateSession(t *testing.T) {
	fix := newDefaultACPFixture(t)
	client := newTestACPClient(t, fix.system)
	client.initialize(t, ClientCapabilities{})

	var resp SessionOptionsResponse
	client.call(t, MethodSessionOptions, SessionOptionsRequest{
		CWD: "/repo/sub/app",
	}, &resp)

	if resp.Modes == nil || resp.Modes.CurrentModeID != "role-sub" || !hasSessionMode(resp.Modes.AvailableModes, "role-sub") {
		t.Fatalf("session/options modes = %#v, want currentModeId=role-sub", resp.Modes)
	}
	for _, id := range []string{ConfigIDRole, ConfigIDModel, ConfigIDThoughtLevel, ConfigIDStream} {
		if _, ok := findConfigOption(resp.ConfigOptions, id); !ok {
			t.Fatalf("session/options configOptions missing %q: %#v", id, resp.ConfigOptions)
		}
	}

	// Flush pipe with a read-only round-trip before asserting zero notifications.
	var listResp ListSessionsResponse
	client.call(t, MethodSessionList, ListSessionsRequest{}, &listResp)

	if fix.sessions.createdCount() != 0 || fix.sessions.totalSessionCount() != 0 {
		t.Fatalf("session/options created sessions: created=%d total=%d, want 0", fix.sessions.createdCount(), fix.sessions.totalSessionCount())
	}
	if updates := client.sessionUpdatesSnapshot(); len(updates) != 0 {
		t.Fatalf("session/options emitted %d session/update notifications, want 0: %#v", len(updates), updates)
	}
}

// ============================================================================
// 4. Session Lifecycle: list, load, resume, set_title, close, delete
// ============================================================================

func TestACPSessionLifecycleListLoadResumeTitleDeleteClose(t *testing.T) {
	fix := newDefaultACPFixture(t)
	client := newTestACPClient(t, fix.system)
	client.initialize(t, ClientCapabilities{})

	var newRepo NewSessionResponse
	client.call(t, MethodSessionNew, NewSessionRequest{
		CWD:        "/repo",
		MCPServers: []json.RawMessage{},
	}, &newRepo)

	var newPlain NewSessionResponse
	client.call(t, MethodSessionNew, NewSessionRequest{
		CWD:        "/unmatched/workspace",
		MCPServers: []json.RawMessage{},
	}, &newPlain)

	// List all sessions across workspaces & plain roles.
	var listAll ListSessionsResponse
	client.call(t, MethodSessionList, ListSessionsRequest{}, &listAll)
	if len(listAll.Sessions) != 2 {
		t.Fatalf("session/list all returned %d sessions, want 2: %#v", len(listAll.Sessions), listAll.Sessions)
	}
	foundRepo, foundPlain := false, false
	for _, s := range listAll.Sessions {
		if s.SessionID == newRepo.SessionID {
			foundRepo = true
		}
		if s.SessionID == newPlain.SessionID {
			foundPlain = true
		}
	}
	if !foundRepo || !foundPlain {
		t.Fatalf("session/list all = %#v, want both %s and %s", listAll.Sessions, newRepo.SessionID, newPlain.SessionID)
	}

	// Filter session/list by workspace CWD.
	var listFiltered ListSessionsResponse
	client.call(t, MethodSessionList, ListSessionsRequest{CWD: "/repo"}, &listFiltered)
	if len(listFiltered.Sessions) != 1 || listFiltered.Sessions[0].SessionID != newRepo.SessionID {
		t.Fatalf("session/list(cwd=/repo) = %#v, want only %s", listFiltered.Sessions, newRepo.SessionID)
	}

	// Seed persisted conversation history onto the repo session.
	storedRepo := fix.sessions.onlySessionInScope(t, "ws-repo", "role-repo")
	now := time.Now().UTC()
	fix.sessions.appendMessages("ws-repo", "role-repo", storedRepo.ID,
		types.Message{
			ID:        "msg-u1",
			Type:      "user",
			Content:   "Explain the architecture",
			CreatedAt: now,
			UpdatedAt: now,
		},
		types.Message{
			ID:              "msg-a1",
			Type:            "assistant",
			Content:         "The architecture uses decoupled systems.",
			ParentMessageID: "msg-u1",
			Parts: []types.MessagePart{
				{ID: "part-r1", Type: "reasoning", Text: "Recalling architecture overview."},
			},
			CreatedAt: now.Add(time.Second),
			UpdatedAt: now.Add(time.Second),
		},
	)

	// Fresh system + client verifies session/load replays persisted messages BEFORE response arrives.
	sysLoad, err := NewSystem(Config{AgentName: "eucli-box", AgentVersion: "0.1.36"}, fix.runtime, fix.sessions, fix.roles, fix.workspaces, fix.providers)
	if err != nil {
		t.Fatalf("NewSystem(load): %v", err)
	}
	clientLoad := newTestACPClient(t, sysLoad)
	clientLoad.initialize(t, ClientCapabilities{})

	var loadResp LoadSessionResponse
	loadEntry := clientLoad.call(t, MethodSessionLoad, LoadSessionRequest{
		SessionID:  newRepo.SessionID,
		CWD:        "/repo",
		MCPServers: []json.RawMessage{},
	}, &loadResp)

	if loadResp.Modes == nil || loadResp.Modes.CurrentModeID != "role-repo" {
		t.Fatalf("session/load modes = %#v, want currentModeId=role-repo", loadResp.Modes)
	}
	if len(loadResp.ConfigOptions) == 0 {
		t.Fatal("session/load returned empty configOptions")
	}

	updatesOnLoad := clientLoad.sessionUpdatesSnapshot()
	sawUserBeforeResp := false
	sawThoughtBeforeResp := false
	sawAgentBeforeResp := false
	for _, rec := range updatesOnLoad {
		if rec.Notification.SessionID != newRepo.SessionID {
			continue
		}
		if rec.WireSeq >= loadEntry.WireSeq {
			continue
		}
		switch updateTypeOf(rec.Notification.Update) {
		case "user_message_chunk":
			if strings.Contains(updateContentText(rec.Notification.Update), "Explain the architecture") {
				sawUserBeforeResp = true
			}
		case "agent_thought_chunk":
			if strings.Contains(updateContentText(rec.Notification.Update), "Recalling architecture overview.") {
				sawThoughtBeforeResp = true
			}
		case "agent_message_chunk":
			if strings.Contains(updateContentText(rec.Notification.Update), "The architecture uses decoupled systems.") {
				sawAgentBeforeResp = true
			}
		}
	}
	if !sawUserBeforeResp || !sawThoughtBeforeResp || !sawAgentBeforeResp {
		t.Fatalf("session/load must replay user/thought/assistant chunks BEFORE load response (wireSeq=%d); got user=%v thought=%v agent=%v updates=%#v",
			loadEntry.WireSeq, sawUserBeforeResp, sawThoughtBeforeResp, sawAgentBeforeResp, updatesOnLoad)
	}
	clientLoad.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
		return n.SessionID == newRepo.SessionID && hasAvailableCommand(n.Update, "compact")
	})

	// Fresh system + client verifies session/resume activates session WITHOUT replaying historical message chunks.
	sysResume, err := NewSystem(Config{AgentName: "eucli-box", AgentVersion: "0.1.36"}, fix.runtime, fix.sessions, fix.roles, fix.workspaces, fix.providers)
	if err != nil {
		t.Fatalf("NewSystem(resume): %v", err)
	}
	clientResume := newTestACPClient(t, sysResume)
	clientResume.initialize(t, ClientCapabilities{})

	var resumeResp ResumeSessionResponse
	clientResume.call(t, MethodSessionResume, ResumeSessionRequest{
		SessionID: newRepo.SessionID,
		CWD:       "/repo",
	}, &resumeResp)
	if resumeResp.Modes == nil || resumeResp.Modes.CurrentModeID != "role-repo" {
		t.Fatalf("session/resume modes = %#v, want currentModeId=role-repo", resumeResp.Modes)
	}
	// Flush wire with session/list and assert zero replayed message chunks.
	var flushList ListSessionsResponse
	clientResume.call(t, MethodSessionList, ListSessionsRequest{}, &flushList)
	for _, rec := range clientResume.sessionUpdatesSnapshot() {
		kind := updateTypeOf(rec.Notification.Update)
		if kind == "user_message_chunk" || kind == "agent_message_chunk" || kind == "agent_thought_chunk" {
			t.Fatalf("session/resume must NOT replay historical chunks, got %s: %#v", kind, rec.Notification.Update)
		}
	}

	// session/set_title updates storage title and emits session_info_update.
	var titleResp SetSessionTitleResponse
	clientResume.call(t, MethodSessionSetTitle, SetSessionTitleRequest{
		SessionID: newRepo.SessionID,
		Title:     "Renamed Repo Thread",
	}, &titleResp)
	if titleResp.Title != "Renamed Repo Thread" {
		t.Fatalf("session/set_title response title = %q, want %q", titleResp.Title, "Renamed Repo Thread")
	}
	reloaded, err := fix.sessions.LoadWorkspaceSession(context.Background(), "ws-repo", "role-repo", storedRepo.ID)
	if err != nil || reloaded.Title != "Renamed Repo Thread" {
		t.Fatalf("stored session title = %q (err=%v), want %q", reloaded.Title, err, "Renamed Repo Thread")
	}
	clientResume.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
		if n.SessionID != newRepo.SessionID || updateTypeOf(n.Update) != "session_info_update" {
			return false
		}
		title, _ := n.Update["title"].(string)
		return title == "Renamed Repo Thread"
	})

	// session/close cancels any active run and closes session handle.
	runStartedCh := make(chan string, 1)
	fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
		runID := rt.nextRunID()
		state := types.RunState{
			ID:          runID,
			RoleID:      req.RoleID,
			WorkspaceID: req.WorkspaceID,
			SessionID:   req.SessionID,
			Stream:      true,
			Status:      types.RunStatusRunning,
			CreatedAt:   time.Now().UTC(),
			UpdatedAt:   time.Now().UTC(),
		}
		rt.setRunState(state)
		go func() {
			rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
			runStartedCh <- runID
		}()
		return state, nil
	}

	_, promptRespCh, err := clientResume.callAsync(MethodSessionPrompt, PromptRequest{
		SessionID: newRepo.SessionID,
		Prompt:    []ContentBlock{{Type: "text", Text: "long running task"}},
	})
	if err != nil {
		t.Fatalf("callAsync session/prompt: %v", err)
	}
	activeRunID := waitChan(t, runStartedCh, "run_started before session/close", testEventTimeout)

	var closeResp CloseSessionResponse
	clientResume.call(t, MethodSessionClose, CloseSessionRequest{
		SessionID: newRepo.SessionID,
	}, &closeResp)

	cancelledID := waitChan(t, fix.runtime.cancelCh, "CancelRun triggered by session/close", testEventTimeout)
	if cancelledID != activeRunID {
		t.Fatalf("CancelRun ID = %q, want %q", cancelledID, activeRunID)
	}
	// The in-flight prompt must also settle promptly without hanging.
	_ = clientResume.waitResponse(t, MethodSessionPrompt, promptRespCh, testEventTimeout)

	// session/delete removes session from storage; subsequent session/load returns -32002.
	var deleteResp DeleteSessionResponse
	clientResume.call(t, MethodSessionDelete, DeleteSessionRequest{
		SessionID: newRepo.SessionID,
	}, &deleteResp)

	if _, err := fix.sessions.LoadWorkspaceSession(context.Background(), "ws-repo", "role-repo", storedRepo.ID); err == nil {
		t.Fatal("deleted session still exists in storage")
	}

	rpcErr := clientResume.callExpectError(t, MethodSessionLoad, LoadSessionRequest{
		SessionID:  newRepo.SessionID,
		CWD:        "/repo",
		MCPServers: []json.RawMessage{},
	})
	if rpcErr.Code != ErrCodeResourceNotFound {
		t.Fatalf("loading deleted session error code = %d, want %d (message=%q)", rpcErr.Code, ErrCodeResourceNotFound, rpcErr.Message)
	}
}

// ============================================================================
// 5. Config Options Persistence & Legacy Mode Switching
// ============================================================================

func TestACPSessionConfigOptionsAndLegacyModeSwitching(t *testing.T) {
	fix := newDefaultACPFixture(t)
	client := newTestACPClient(t, fix.system)
	client.initialize(t, ClientCapabilities{})

	var newResp NewSessionResponse
	client.call(t, MethodSessionNew, NewSessionRequest{
		CWD:        "/plain/dir",
		MCPServers: []json.RawMessage{},
	}, &newResp)
	extSessionID := newResp.SessionID

	modelOpt, ok := findConfigOption(newResp.ConfigOptions, ConfigIDModel)
	if !ok {
		t.Fatalf("session/new missing model config option: %#v", newResp.ConfigOptions)
	}
	providerModelOpt, ok := findSelectOptionMatching(modelOpt.Options, func(o SessionConfigSelectOption) bool {
		return strings.HasPrefix(o.Value, "provider/") && strings.Contains(o.Value, "prov-1") && strings.Contains(o.Value, "gpt-5")
	})
	if !ok {
		t.Fatalf("missing provider model option in %#v", modelOpt.Options)
	}
	groupModelOpt, ok := findSelectOptionMatching(modelOpt.Options, func(o SessionConfigSelectOption) bool {
		return strings.HasPrefix(o.Value, "group/") && strings.Contains(o.Value, "grp-1") && strings.Contains(o.Value, "smart")
	})
	if !ok {
		t.Fatalf("missing group model option in %#v", modelOpt.Options)
	}

	// 1. Model override persistence + config_option_update notification.
	updatesBefore := len(client.sessionUpdatesSnapshot())
	var setModelResp SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDModel,
		Value:     mustRawJSON(t, providerModelOpt.Value),
	}, &setModelResp)
	if updatedModel, ok := findConfigOption(setModelResp.ConfigOptions, ConfigIDModel); !ok || updatedModel.CurrentValue != providerModelOpt.Value {
		t.Fatalf("after setting provider model, option = %#v, want %q", updatedModel, providerModelOpt.Value)
	}
	stored := fix.sessions.onlySessionInScope(t, "", "role-default")
	override, hasOverride := types.ModelOverrideFromSessionMetadata(stored.Metadata)
	if !hasOverride || override.Kind != types.ModelCoordinateKindProvider || override.ProviderID != "prov-1" || override.ModelID != "gpt-5" {
		t.Fatalf("persisted ModelOverride = %#v (ok=%v), want provider prov-1/gpt-5", override, hasOverride)
	}
	client.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
		return n.SessionID == extSessionID && updateTypeOf(n.Update) == "config_option_update"
	})

	// Switch to model group override and verify persistence.
	var setGroupResp SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDModel,
		Value:     mustRawJSON(t, groupModelOpt.Value),
	}, &setGroupResp)
	stored = fix.sessions.onlySessionInScope(t, "", "role-default")
	override, hasOverride = types.ModelOverrideFromSessionMetadata(stored.Metadata)
	if !hasOverride || override.Kind != types.ModelCoordinateKindGroup || override.GroupID != "grp-1" || override.ModelID != "smart" {
		t.Fatalf("persisted group ModelOverride = %#v (ok=%v), want model_group grp-1/smart", override, hasOverride)
	}

	// 2. Thought level persistence + config_option_update.
	var setThoughtResp SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDThoughtLevel,
		Value:     mustRawJSON(t, string(types.ReasoningEffortXHigh)),
	}, &setThoughtResp)
	if opt, ok := findConfigOption(setThoughtResp.ConfigOptions, ConfigIDThoughtLevel); !ok || opt.CurrentValue != string(types.ReasoningEffortXHigh) {
		t.Fatalf("after setting thought_level, option = %#v, want xhigh", opt)
	}
	stored = fix.sessions.onlySessionInScope(t, "", "role-default")
	if stored.Metadata[types.SessionMetadataReasoningEffort] != string(types.ReasoningEffortXHigh) {
		t.Fatalf("persisted reasoningEffort = %q, want xhigh", stored.Metadata[types.SessionMetadataReasoningEffort])
	}

	// 3. Stream toggle via select ("off"/"on") AND boolean (false/true).
	var setStreamOff SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDStream,
		Value:     mustRawJSON(t, StreamValueOff),
	}, &setStreamOff)
	stored = fix.sessions.onlySessionInScope(t, "", "role-default")
	if types.StreamEnabledFromSessionMetadata(stored.Metadata) {
		t.Fatalf("expected streamEnabled=false after setting 'off'")
	}
	var setStreamOn SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDStream,
		Value:     mustRawJSON(t, StreamValueOn),
	}, &setStreamOn)
	stored = fix.sessions.onlySessionInScope(t, "", "role-default")
	if !types.StreamEnabledFromSessionMetadata(stored.Metadata) {
		t.Fatalf("expected streamEnabled=true after setting 'on'")
	}

	// Boolean client verifies boolean false/true values persist StreamEnabled too.
	boolClient := newTestACPClient(t, fix.system)
	boolClient.initialize(t, ClientCapabilities{
		Session: &ClientSessionCapabilities{
			ConfigOptions: &ClientConfigOptionsCapabilities{
				Boolean: &EmptyCapability{},
			},
		},
	})
	var boolSess NewSessionResponse
	boolClient.call(t, MethodSessionNew, NewSessionRequest{
		CWD:        "/repo",
		MCPServers: []json.RawMessage{},
	}, &boolSess)
	var setBoolFalse SetSessionConfigOptionResponse
	boolClient.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: boolSess.SessionID,
		ConfigID:  ConfigIDStream,
		Type:      "boolean",
		Value:     mustRawJSON(t, false),
	}, &setBoolFalse)
	if opt, ok := findConfigOption(setBoolFalse.ConfigOptions, ConfigIDStream); !ok || opt.CurrentValue != false {
		t.Fatalf("boolean stream off option = %#v, want currentValue=false", opt)
	}
	storedBool := fix.sessions.onlySessionInScope(t, "ws-repo", "role-repo")
	if types.StreamEnabledFromSessionMetadata(storedBool.Metadata) {
		t.Fatal("expected streamEnabled=false after boolean false")
	}
	var setBoolTrue SetSessionConfigOptionResponse
	boolClient.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: boolSess.SessionID,
		ConfigID:  ConfigIDStream,
		Type:      "boolean",
		Value:     mustRawJSON(t, true),
	}, &setBoolTrue)
	if opt, ok := findConfigOption(setBoolTrue.ConfigOptions, ConfigIDStream); !ok || opt.CurrentValue != true {
		t.Fatalf("boolean stream on option = %#v, want currentValue=true", opt)
	}
	storedBool = fix.sessions.onlySessionInScope(t, "ws-repo", "role-repo")
	if !types.StreamEnabledFromSessionMetadata(storedBool.Metadata) {
		t.Fatal("expected streamEnabled=true after boolean true")
	}

	// Verify config_option_update notifications were emitted for option mutations.
	if after := client.sessionUpdatesSnapshot(); len(after) <= updatesBefore {
		t.Fatalf("expected config_option_update notifications after config changes")
	}

	// 4. Role switch on brand-new empty session via session/set_config_option AND legacy session/set_mode.
	var setRoleResp SetSessionConfigOptionResponse
	client.call(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDRole,
		Value:     mustRawJSON(t, "role-repo"),
	}, &setRoleResp)
	if opt, ok := findConfigOption(setRoleResp.ConfigOptions, ConfigIDRole); !ok || opt.CurrentValue != "role-repo" {
		t.Fatalf("after role switch via set_config_option, role option = %#v, want role-repo", opt)
	}

	// Legacy session/set_mode rebinds the still-empty session to role-sub while keeping extSessionID usable.
	var setModeResp SetSessionModeResponse
	client.call(t, MethodSessionSetMode, SetSessionModeRequest{
		SessionID: extSessionID,
		ModeID:    "role-sub",
	}, &setModeResp)
	client.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
		if n.SessionID != extSessionID || updateTypeOf(n.Update) != "current_mode_update" {
			return false
		}
		modeID, _ := n.Update["currentModeId"].(string)
		return modeID == "role-sub"
	})

	// Run a prompt on extSessionID: verifies runtime receives RoleID="role-sub" and appends messages.
	fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
		runID := rt.nextRunID()
		now := time.Now().UTC()
		state := types.RunState{
			ID:          runID,
			RoleID:      req.RoleID,
			WorkspaceID: req.WorkspaceID,
			SessionID:   req.SessionID,
			Stream:      true,
			Status:      types.RunStatusRunning,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		rt.setRunState(state)
		fix.sessions.appendMessages(req.WorkspaceID, req.RoleID, req.SessionID,
			types.Message{ID: "m-u1", Type: "user", Content: req.Message, CreatedAt: now, UpdatedAt: now},
			types.Message{ID: "m-a1", Type: "assistant", Content: "Ack from role-sub", CreatedAt: now, UpdatedAt: now},
		)
		go func() {
			rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
			done := state
			done.Status = types.RunStatusCompleted
			rt.setRunState(done)
			rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
		}()
		return state, nil
	}

	var promptResp PromptResponse
	client.call(t, MethodSessionPrompt, PromptRequest{
		SessionID: extSessionID,
		Prompt:    []ContentBlock{{Type: "text", Text: "hello rebound role"}},
	}, &promptResp)
	if promptResp.StopReason != StopReasonEndTurn {
		t.Fatalf("prompt after role rebind stopReason = %q, want %q", promptResp.StopReason, StopReasonEndTurn)
	}
	startedReq := waitChan(t, fix.runtime.startCh, "StartRun after role rebind", testEventTimeout)
	if startedReq.RoleID != "role-sub" {
		t.Fatalf("StartRun RoleID after rebind = %q, want role-sub", startedReq.RoleID)
	}

	// Switching role AFTER messages exist MUST fail with -32602 Invalid params.
	roleErr := client.callExpectError(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
		SessionID: extSessionID,
		ConfigID:  ConfigIDRole,
		Value:     mustRawJSON(t, "role-default"),
	})
	if roleErr.Code != ErrCodeInvalidParams {
		t.Fatalf("role switch via set_config_option after messages error code = %d, want %d (%q)", roleErr.Code, ErrCodeInvalidParams, roleErr.Message)
	}

	modeErr := client.callExpectError(t, MethodSessionSetMode, SetSessionModeRequest{
		SessionID: extSessionID,
		ModeID:    "role-default",
	})
	if modeErr.Code != ErrCodeInvalidParams {
		t.Fatalf("role switch via set_mode after messages error code = %d, want %d (%q)", modeErr.Code, ErrCodeInvalidParams, modeErr.Message)
	}

	// 5. Unknown configId or disallowed value MUST return -32602 Invalid params.
	invalidCases := []struct {
		name     string
		configID string
		value    any
	}{
		{name: "unknown_config_id", configID: "does_not_exist", value: "foo"},
		{name: "disallowed_thought_level", configID: ConfigIDThoughtLevel, value: "ultra_invalid"},
		{name: "disallowed_model", configID: ConfigIDModel, value: "provider/missing/model"},
		{name: "disallowed_stream", configID: ConfigIDStream, value: "maybe"},
	}
	for _, tc := range invalidCases {
		errObj := client.callExpectError(t, MethodSessionSetConfigOption, SetSessionConfigOptionRequest{
			SessionID: extSessionID,
			ConfigID:  tc.configID,
			Value:     mustRawJSON(t, tc.value),
		})
		if errObj.Code != ErrCodeInvalidParams {
			t.Fatalf("%s error code = %d, want %d (message=%q)", tc.name, errObj.Code, ErrCodeInvalidParams, errObj.Message)
		}
	}
}

// ============================================================================
// 6. Streaming Prompt, Tool Output Deltas, Usage, Non-Streaming, Fast Fail, Concurrency
// ============================================================================

func TestACPPromptStreamingToolsOutputAndUsage(t *testing.T) {
	t.Run("streaming_turn_with_tools_output_and_usage", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})

				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_delta",
					Payload: types.RunMessageDelta{
						RunID:          runID,
						RoleID:         req.RoleID,
						WorkspaceID:    req.WorkspaceID,
						SessionID:      req.SessionID,
						MessageID:      "msg-stream-1",
						MessageType:    "assistant",
						Stream:         true,
						Status:         types.RunStatusRunning,
						ReasoningDelta: "Checking repo status...",
						ContentDelta:   "Running status command.",
						PartsDelta: []types.MessagePart{
							{
								ID:       "part-tool-1",
								Type:     "tool",
								CallID:   "call-1",
								ToolName: "shell_command",
								Input:    map[string]any{"command": "git status"},
								State:    "requested",
							},
						},
						CreatedAt: now,
					},
				})

				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_delta",
					Payload: types.RunMessageDelta{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						MessageID:   "msg-stream-1",
						MessageType: "assistant",
						Stream:      true,
						Status:      types.RunStatusRunning,
						PartsDelta: []types.MessagePart{
							{
								ID:       "part-tool-1",
								Type:     "tool",
								CallID:   "call-1",
								ToolName: "shell_command",
								Input:    map[string]any{"command": "git status"},
								State:    "running",
							},
						},
						CreatedAt: now,
					},
				})

				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "tool_output_update",
					Payload: types.ToolOutputUpdateEventPayload{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						MessageID:   "msg-stream-1",
						CallID:      "call-1",
						ToolName:    "shell_command",
						Bytes:       18,
						Preview:     "On branch main\nok\n",
						CreatedAt:   now,
					},
				})

				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_update",
					Payload: types.RunAssistantMessageUpdate{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						Stream:      true,
						Status:      types.RunStatusRunning,
						Message: types.Message{
							ID:            "msg-stream-1",
							Type:          "assistant",
							Content:       "Running status command.",
							ContextTokens: intPtr(4096),
							Parts: []types.MessagePart{
								{ID: "part-r1", Type: "reasoning", Text: "Checking repo status..."},
								{
									ID:       "part-tool-1",
									Type:     "tool",
									CallID:   "call-1",
									ToolName: "shell_command",
									Input:    map[string]any{"command": "git status"},
									State:    "completed",
									Result: &types.ToolPartResult{
										ID:       "res-1",
										ActionID: "call-1",
										ToolName: "shell_command",
										Status:   types.ToolStatusSuccess,
										Content:  "On branch main\nok\n",
									},
								},
							},
							CreatedAt: now,
							UpdatedAt: now,
						},
						CreatedAt: now,
					},
				})

				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "model_output",
					Payload: types.ModelResponse{
						ID:      "resp-1",
						Content: "Running status command.",
						Usage: &types.TokenUsage{
							InputTokens:  intPtr(3000),
							OutputTokens: intPtr(250),
							TotalTokens:  intPtr(3250),
						},
						CreatedAt: now,
					},
				})

				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "check git status"}},
		}, &resp)

		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}
		if resp.Usage == nil || resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 3000 ||
			resp.Usage.OutputTokens == nil || *resp.Usage.OutputTokens != 250 ||
			resp.Usage.TotalTokens == nil || *resp.Usage.TotalTokens != 3250 {
			t.Fatalf("PromptResponse.Usage = %#v, want input=3000 output=250 total=3250", resp.Usage)
		}

		var sawThought, sawText, sawToolCall, sawTerminalDelta, sawToolCompleted, sawUsageUpdate bool
		for _, rec := range client.sessionUpdatesSnapshot() {
			if rec.Notification.SessionID != sess.SessionID {
				continue
			}
			u := rec.Notification.Update
			switch updateTypeOf(u) {
			case "agent_thought_chunk":
				if strings.Contains(updateContentText(u), "Checking repo status...") {
					sawThought = true
				}
			case "agent_message_chunk":
				if strings.Contains(updateContentText(u), "Running status command.") {
					sawText = true
				}
			case "tool_call":
				sawToolCall = true
			case "tool_call_update":
				if data, ok := extractTerminalOutputDeltaData(u); ok && strings.Contains(data, "On branch main") {
					if strings.Contains(extractToolCallContentText(u), "On branch main") {
						sawTerminalDelta = true
					}
				}
				if status, _ := u["status"].(string); status == string(ToolCallStatusCompleted) {
					sawToolCompleted = true
				}
			case "usage_update":
				if used, ok := u["used"].(float64); ok && int(used) == 4096 {
					sawUsageUpdate = true
				}
			}
		}
		if !sawThought || !sawText || !sawToolCall || !sawTerminalDelta || !sawToolCompleted || !sawUsageUpdate {
			t.Fatalf("missing streaming updates: thought=%v text=%v toolCall=%v terminalDelta+preview=%v toolCompleted=%v usageUpdate=%v",
				sawThought, sawText, sawToolCall, sawTerminalDelta, sawToolCompleted, sawUsageUpdate)
		}
	})

	t.Run("non_streaming_snapshot_only_delivers_thought_and_text_chunks", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      false,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				// Emit ONLY assistant_message_update snapshot (no assistant_message_delta events).
				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_update",
					Payload: types.RunAssistantMessageUpdate{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						Stream:      false,
						Status:      types.RunStatusRunning,
						Message: types.Message{
							ID:      "msg-nonstream-1",
							Type:    "assistant",
							Content: "Final non-stream answer.",
							Parts: []types.MessagePart{
								{ID: "part-r-ns", Type: "reasoning", Text: "Non-stream internal reasoning."},
							},
							CreatedAt: now,
							UpdatedAt: now,
						},
						CreatedAt: now,
					},
				})
				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{
			CWD:           "/unmatched",
			MCPServers:    []json.RawMessage{},
			ConfigOptions: []InitialConfigOptionValue{{ConfigID: ConfigIDStream, Value: StreamValueOff}},
		}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "answer without streaming"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("non-streaming stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}

		var sawThought, sawText bool
		for _, rec := range client.sessionUpdatesSnapshot() {
			if rec.Notification.SessionID != sess.SessionID {
				continue
			}
			switch updateTypeOf(rec.Notification.Update) {
			case "agent_thought_chunk":
				if strings.Contains(updateContentText(rec.Notification.Update), "Non-stream internal reasoning.") {
					sawThought = true
				}
			case "agent_message_chunk":
				if strings.Contains(updateContentText(rec.Notification.Update), "Final non-stream answer.") {
					sawText = true
				}
			}
		}
		if !sawThought || !sawText {
			t.Fatalf("non-streaming snapshot chunks missing: thought=%v text=%v", sawThought, sawText)
		}
	})

	t.Run("immediate_start_run_failed_status_returns_error_without_hanging", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Status:      types.RunStatusFailed,
				Reason:      "upstream rejected request",
				Error: &types.ErrorPayload{
					Code:    "model.upstream_error",
					Message: "upstream 500 failure",
				},
				CreatedAt: time.Now().UTC(),
				UpdatedAt: time.Now().UTC(),
			}
			rt.setRunState(state)
			// Return failed status with nil Go error and NO published events.
			return state, nil
		}

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/unmatched", MCPServers: []json.RawMessage{}}, &sess)

		rpcErr := client.callExpectError(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "trigger immediate failure"}},
		})
		if rpcErr.Message == "" {
			t.Fatalf("expected descriptive RPC error for immediate RunStatusFailed, got %#v", rpcErr)
		}
	})

	t.Run("concurrent_prompt_on_same_session_returns_error", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		startedCh := make(chan struct{}, 1)
		releaseCh := make(chan struct{})
		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   time.Now().UTC(),
				UpdatedAt:   time.Now().UTC(),
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				startedCh <- struct{}{}
				<-releaseCh
				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/unmatched", MCPServers: []json.RawMessage{}}, &sess)

		_, firstRespCh, err := client.callAsync(MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "first turn"}},
		})
		if err != nil {
			t.Fatalf("callAsync first prompt: %v", err)
		}
		waitChan(t, startedCh, "first prompt run_started", testEventTimeout)

		secondErr := client.callExpectError(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "overlapping second turn"}},
		})
		if secondErr == nil {
			t.Fatal("expected error for concurrent session/prompt on same session")
		}

		close(releaseCh)
		firstEntry := client.waitResponse(t, MethodSessionPrompt, firstRespCh, testEventTimeout)
		if firstEntry.Message.Error != nil {
			t.Fatalf("first prompt failed unexpectedly: %#v", firstEntry.Message.Error)
		}
		var firstResp PromptResponse
		if err := json.Unmarshal(firstEntry.Message.Result, &firstResp); err != nil {
			t.Fatalf("unmarshal first prompt response: %v", err)
		}
		if firstResp.StopReason != StopReasonEndTurn {
			t.Fatalf("first prompt stopReason = %q, want %q", firstResp.StopReason, StopReasonEndTurn)
		}
	})
}

// ============================================================================
// 7. /compact Slash Command
// ============================================================================

func TestACPPromptCompactSlashCommand(t *testing.T) {
	fix := newDefaultACPFixture(t)
	const summaryText = "Compacted summary: preserved key design constraints and decisions."

	fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
		runID := rt.nextRunID()
		now := time.Now().UTC()
		state := types.RunState{
			ID:          runID,
			RoleID:      req.RoleID,
			WorkspaceID: req.WorkspaceID,
			SessionID:   req.SessionID,
			Stream:      false,
			Status:      types.RunStatusRunning,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		rt.setRunState(state)
		go func() {
			rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
			fix.sessions.appendMessages(req.WorkspaceID, req.RoleID, req.SessionID,
				types.Message{
					ID:      "msg-compact-boundary",
					Type:    types.MessageTypeSystemControl,
					Content: "已执行 /compact，上下文已压缩。",
					Control: &types.MessageControl{
						Kind:           types.MessageControlKindCompressionBoundary,
						CommandName:    "compact",
						Source:         "manual",
						SourceText:     "/compact",
						SummaryVersion: 1,
					},
					CreatedAt: now,
					UpdatedAt: now,
				},
				types.Message{
					ID:      "msg-compact-summary",
					Type:    types.MessageTypeSystemControl,
					Content: summaryText,
					Control: &types.MessageControl{
						Kind:           types.MessageControlKindCompressionSummary,
						CommandName:    "compact",
						Source:         "manual",
						SourceText:     "/compact",
						SummaryVersion: 1,
					},
					CreatedAt: now.Add(time.Millisecond),
					UpdatedAt: now.Add(time.Millisecond),
				},
			)
			done := state
			done.Status = types.RunStatusCompleted
			rt.setRunState(done)
			rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
		}()
		return state, nil
	}

	client := newTestACPClient(t, fix.system)
	client.initialize(t, ClientCapabilities{})
	var sess NewSessionResponse
	client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

	var resp PromptResponse
	client.call(t, MethodSessionPrompt, PromptRequest{
		SessionID: sess.SessionID,
		Prompt:    []ContentBlock{{Type: "text", Text: "/compact"}},
	}, &resp)

	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("/compact stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}
	req := waitChan(t, fix.runtime.startCh, "/compact StartRun request", testEventTimeout)
	if strings.TrimSpace(req.Message) != "/compact" {
		t.Fatalf("StartRun request message = %q, want %q", req.Message, "/compact")
	}

	client.waitSessionUpdate(t, testEventTimeout, func(n SessionNotification) bool {
		if n.SessionID != sess.SessionID || updateTypeOf(n.Update) != "compaction_update" {
			return false
		}
		status, _ := n.Update["status"].(string)
		return status == "completed" && strings.Contains(extractCompactionSummary(n.Update), summaryText)
	})
}

// ============================================================================
// 8. Permission Approval: Direct, Reject, Two-Layer, Relayed, Multi-Client Race
// ============================================================================

func TestACPPermissionApprovalDirectTwoLayerRelayedAndMultiClientRace(t *testing.T) {
	t.Run("direct_approve_with_allow_session", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		confirmedCh := make(chan types.ToolConfirmation, 1)

		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				plan := types.ToolRunPlan{
					ID:     "plan-direct-1",
					RoleID: req.RoleID,
					Scope:  types.ToolRunScope{RunID: runID, RoleID: req.RoleID, WorkspaceID: req.WorkspaceID, SessionID: req.SessionID},
					Action: types.ToolAction{
						ID:        "act-1",
						CallRef:   "call-1",
						ToolName:  "shell_command",
						Arguments: map[string]any{"command": "echo hello"},
					},
					Decision: types.PermissionDecision{
						ID:       "dec-direct-1",
						ActionID: "act-1",
						ToolName: "shell_command",
						Status:   types.PermissionStatusNeedsConfirmation,
						Reason:   "role policy asks before shell_command",
					},
					PlanStatus: types.ToolPlanStatusNeedsConfirmation,
					CreatedAt:  now,
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_required", Payload: plan})

				conf := <-confirmedCh
				applied := plan.Decision
				applied.Status = types.PermissionStatusAllowed
				if !conf.Approved {
					applied.Status = types.PermissionStatusDenied
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_applied", Payload: applied})

				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}
		fix.runtime.onSubmitConfirmation = func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error {
			confirmedCh <- conf
			return nil
		}

		client := newTestACPClient(t, fix.system)
		client.setPermissionHandler(func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError) {
			hasAllowSession := false
			for _, opt := range req.Options {
				if opt.OptionID == "allow_session" {
					hasAllowSession = true
				}
			}
			if !hasAllowSession {
				t.Errorf("direct confirmation options missing allow_session: %#v", req.Options)
			}
			return &RequestPermissionResponse{
				Outcome: RequestPermissionOutcome{
					Outcome:  "selected",
					OptionID: "allow_session",
				},
			}, nil
		})
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "run shell"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}

		confs := fix.runtime.confirmationsSnapshot()
		if len(confs) != 1 || confs[0].DecisionID != "dec-direct-1" || !confs[0].Approved || !confs[0].RememberForSession {
			t.Fatalf("SubmitToolConfirmation calls = %#v, want 1 call with DecisionID=dec-direct-1 Approved=true RememberForSession=true", confs)
		}
	})

	t.Run("reject_once", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		confirmedCh := make(chan types.ToolConfirmation, 1)

		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				plan := types.ToolRunPlan{
					ID:     "plan-reject-1",
					RoleID: req.RoleID,
					Scope:  types.ToolRunScope{RunID: runID, RoleID: req.RoleID, WorkspaceID: req.WorkspaceID, SessionID: req.SessionID},
					Action: types.ToolAction{ID: "act-rej", CallRef: "call-rej", ToolName: "shell_command", Arguments: map[string]any{"command": "rm -rf /tmp/x"}},
					Decision: types.PermissionDecision{
						ID:       "dec-reject-1",
						ActionID: "act-rej",
						ToolName: "shell_command",
						Status:   types.PermissionStatusNeedsConfirmation,
						Reason:   "confirm destructive shell command",
					},
					PlanStatus: types.ToolPlanStatusNeedsConfirmation,
					CreatedAt:  now,
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_required", Payload: plan})
				<-confirmedCh
				rejected := plan.Decision
				rejected.Status = types.PermissionStatusDenied
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_rejected", Payload: rejected})
				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}
		fix.runtime.onSubmitConfirmation = func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error {
			confirmedCh <- conf
			return nil
		}

		client := newTestACPClient(t, fix.system)
		client.setPermissionHandler(func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError) {
			return &RequestPermissionResponse{
				Outcome: RequestPermissionOutcome{
					Outcome:  "selected",
					OptionID: "reject_once",
				},
			}, nil
		})
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "delete temp"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}
		confs := fix.runtime.confirmationsSnapshot()
		if len(confs) != 1 || confs[0].DecisionID != "dec-reject-1" || confs[0].Approved {
			t.Fatalf("SubmitToolConfirmation calls = %#v, want 1 call with DecisionID=dec-reject-1 Approved=false", confs)
		}
	})

	t.Run("two_layer_confirmation_fence_then_role_ask", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		confirmedCh := make(chan types.ToolConfirmation, 2)

		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				action := types.ToolAction{
					ID:        "act-2layer",
					CallRef:   "call-2layer",
					ToolName:  "file_editor",
					Arguments: map[string]any{"path": "/etc/hosts"},
				}
				// Layer 1: Workspace fence confirmation.
				fencePlan := types.ToolRunPlan{
					ID:     "plan-layer-1",
					RoleID: req.RoleID,
					Scope:  types.ToolRunScope{RunID: runID, RoleID: req.RoleID, WorkspaceID: req.WorkspaceID, SessionID: req.SessionID},
					Action: action,
					Decision: types.PermissionDecision{
						ID:       "dec-fence-1",
						ActionID: action.ID,
						ToolName: action.ToolName,
						Status:   types.PermissionStatusNeedsConfirmation,
						Reason:   "path is outside workspace fence",
					},
					WorkspaceFence: &types.ToolWorkspaceFence{
						WorkspaceID:          req.WorkspaceID,
						RequiresConfirmation: true,
						Paths: []types.ToolWorkspaceFencePath{
							{Argument: "path", RawPath: "/etc/hosts", AbsolutePath: "/etc/hosts", WithinWorkspace: false, Reason: "outside workspace"},
						},
					},
					PlanStatus: types.ToolPlanStatusNeedsConfirmation,
					CreatedAt:  now,
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_required", Payload: fencePlan})
				<-confirmedCh

				// Layer 2: Role ask confirmation with a distinct Decision.ID.
				rolePlan := types.ToolRunPlan{
					ID:     "plan-layer-2",
					RoleID: req.RoleID,
					Scope:  types.ToolRunScope{RunID: runID, RoleID: req.RoleID, WorkspaceID: req.WorkspaceID, SessionID: req.SessionID},
					Action: action,
					Decision: types.PermissionDecision{
						ID:       "dec-role-2",
						ActionID: action.ID,
						ToolName: action.ToolName,
						Status:   types.PermissionStatusNeedsConfirmation,
						Reason:   "role policy requires confirmation for file_editor",
					},
					PlanStatus: types.ToolPlanStatusNeedsConfirmation,
					CreatedAt:  now.Add(time.Millisecond),
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_required", Payload: rolePlan})
				<-confirmedCh

				applied := rolePlan.Decision
				applied.Status = types.PermissionStatusAllowed
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_applied", Payload: applied})

				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}
		fix.runtime.onSubmitConfirmation = func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error {
			confirmedCh <- conf
			return nil
		}

		var permCount atomic.Int32
		client := newTestACPClient(t, fix.system)
		client.setPermissionHandler(func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError) {
			permCount.Add(1)
			return &RequestPermissionResponse{
				Outcome: RequestPermissionOutcome{
					Outcome:  "selected",
					OptionID: "allow_once",
				},
			}, nil
		})
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "edit /etc/hosts"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("two-layer stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}
		if permCount.Load() != 2 {
			t.Fatalf("client received %d permission requests, want 2", permCount.Load())
		}
		confs := fix.runtime.confirmationsSnapshot()
		if len(confs) != 2 || confs[0].DecisionID != "dec-fence-1" || !confs[0].Approved ||
			confs[1].DecisionID != "dec-role-2" || !confs[1].Approved {
			t.Fatalf("two-layer confirmations = %#v, want [dec-fence-1, dec-role-2] both approved", confs)
		}
	})

	t.Run("relayed_child_role_confirmation_via_assistant_message_update", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		confirmedCh := make(chan types.ToolConfirmation, 1)

		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				// Child-role confirmation is projected onto parent assistant_message_update (no direct tool_confirmation_required).
				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_update",
					Payload: types.RunAssistantMessageUpdate{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						Stream:      true,
						Status:      types.RunStatusRunning,
						Message: types.Message{
							ID:   "msg-parent-relay",
							Type: "assistant",
							Parts: []types.MessagePart{
								{
									ID:       "part-relay-1",
									Type:     "tool",
									CallID:   "call-relay-1",
									ToolName: "send_session_message -> file_editor",
									Input:    map[string]any{"path": "/repo/app.go"},
									State:    "needs_confirmation",
									Decision: &types.ToolDecision{
										ID:        "dec-relayed",
										ActionID:  "act-child-1",
										ToolName:  "file_editor",
										Status:    types.PermissionStatusNeedsConfirmation,
										Reason:    "child role asks permission for file_editor",
										CreatedAt: now,
									},
									CreatedAt: now,
									UpdatedAt: now,
								},
							},
							CreatedAt: now,
							UpdatedAt: now,
						},
						CreatedAt: now,
					},
				})

				<-confirmedCh

				// Projection clears back to running then completes.
				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_update",
					Payload: types.RunAssistantMessageUpdate{
						RunID:       runID,
						RoleID:      req.RoleID,
						WorkspaceID: req.WorkspaceID,
						SessionID:   req.SessionID,
						Stream:      true,
						Status:      types.RunStatusRunning,
						Message: types.Message{
							ID:      "msg-parent-relay",
							Type:    "assistant",
							Content: "Child role completed the edit.",
							Parts: []types.MessagePart{
								{
									ID:       "part-relay-1",
									Type:     "tool",
									CallID:   "call-relay-1",
									ToolName: "send_session_message",
									State:    "completed",
									Result: &types.ToolPartResult{
										ID:       "res-relay-1",
										ActionID: "call-relay-1",
										ToolName: "send_session_message",
										Status:   types.ToolStatusSuccess,
										Content:  "done",
									},
								},
							},
							CreatedAt: now,
							UpdatedAt: now,
						},
						CreatedAt: now,
					},
				})
				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}
		fix.runtime.onSubmitConfirmation = func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error {
			confirmedCh <- conf
			return nil
		}

		client := newTestACPClient(t, fix.system)
		client.setPermissionHandler(func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError) {
			return &RequestPermissionResponse{
				Outcome: RequestPermissionOutcome{
					Outcome:  "selected",
					OptionID: "allow_once",
				},
			}, nil
		})
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "delegate to child role"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("relayed confirmation stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}
		confs := fix.runtime.confirmationsSnapshot()
		if len(confs) != 1 || confs[0].DecisionID != "dec-relayed" || !confs[0].Approved {
			t.Fatalf("relayed SubmitToolConfirmation = %#v, want DecisionID=dec-relayed Approved=true", confs)
		}
	})

	t.Run("multi_client_race_resolved_externally_and_late_reply_is_harmless", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		permArrivedCh := make(chan struct{}, 1)
		releaseLateReplyCh := make(chan struct{})
		lateReplySentCh := make(chan struct{}, 1)

		fix.runtime.onStartRun = func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				plan := types.ToolRunPlan{
					ID:     "plan-race-1",
					RoleID: req.RoleID,
					Scope:  types.ToolRunScope{RunID: runID, RoleID: req.RoleID, WorkspaceID: req.WorkspaceID, SessionID: req.SessionID},
					Action: types.ToolAction{ID: "act-race", CallRef: "call-race", ToolName: "shell_command", Arguments: map[string]any{"command": "pwd"}},
					Decision: types.PermissionDecision{
						ID:       "dec-race",
						ActionID: "act-race",
						ToolName: "shell_command",
						Status:   types.PermissionStatusNeedsConfirmation,
						Reason:   "awaiting approval",
					},
					PlanStatus: types.ToolPlanStatusNeedsConfirmation,
					CreatedAt:  now,
				}
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_required", Payload: plan})

				// Wait until ACP client has received session/request_permission, then simulate Studio approving first.
				<-permArrivedCh
				applied := plan.Decision
				applied.Status = types.PermissionStatusAllowed
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "tool_confirmation_applied", Payload: applied})
				rt.publish(types.RunEvent{
					RunID:       runID,
					WorkspaceID: req.WorkspaceID,
					Type:        "assistant_message_delta",
					Payload: types.RunMessageDelta{
						RunID:        runID,
						RoleID:       req.RoleID,
						WorkspaceID:  req.WorkspaceID,
						SessionID:    req.SessionID,
						MessageID:    "msg-race",
						MessageType:  "assistant",
						Stream:       true,
						Status:       types.RunStatusRunning,
						ContentDelta: "Approved externally by Studio.",
						CreatedAt:    now,
					},
				})
				done := state
				done.Status = types.RunStatusCompleted
				rt.setRunState(done)
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_completed", Payload: done})
			}()
			return state, nil
		}
		// If a late confirmation reaches runtime after resolution, real runtime returns not_found.
		fix.runtime.onSubmitConfirmation = func(ctx context.Context, rt *fakeACPRuntime, conf types.ToolConfirmation) error {
			return apperrors.Wrap("agent-runtime-system", "runtime.not_found", "pending confirmation was not found", os.ErrNotExist)
		}

		client := newTestACPClient(t, fix.system)
		client.setPermissionHandler(func(ctx context.Context, reqID json.RawMessage, req RequestPermissionRequest) (*RequestPermissionResponse, *RPCError) {
			permArrivedCh <- struct{}{}
			select {
			case <-releaseLateReplyCh:
			case <-ctx.Done():
				return nil, nil
			}
			defer func() { lateReplySentCh <- struct{}{} }()
			return &RequestPermissionResponse{
				Outcome: RequestPermissionOutcome{
					Outcome:  "selected",
					OptionID: "allow_once",
				},
			}, nil
		})
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/repo", MCPServers: []json.RawMessage{}}, &sess)

		var resp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "run pwd"}},
		}, &resp)
		if resp.StopReason != StopReasonEndTurn {
			t.Fatalf("multi-client race stopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
		}

		// Now deliver the late client reply and verify connection remains completely healthy.
		close(releaseLateReplyCh)
		waitChan(t, lateReplySentCh, "late permission reply sent", testEventTimeout)

		var listResp ListSessionsResponse
		client.call(t, MethodSessionList, ListSessionsRequest{}, &listResp)
	})
}

// ============================================================================
// 9. Cancellation (session/cancel, $/cancel_request) & Disconnect Cleanup
// ============================================================================

func TestACPCancellationAndDisconnectCleanup(t *testing.T) {
	newHangingRunStarter := func(startedCh chan<- string) func(context.Context, *fakeACPRuntime, types.RunRequest) (types.RunState, error) {
		return func(ctx context.Context, rt *fakeACPRuntime, req types.RunRequest) (types.RunState, error) {
			runID := rt.nextRunID()
			now := time.Now().UTC()
			state := types.RunState{
				ID:          runID,
				RoleID:      req.RoleID,
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Stream:      true,
				Status:      types.RunStatusRunning,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			rt.setRunState(state)
			go func() {
				rt.publish(types.RunEvent{RunID: runID, WorkspaceID: req.WorkspaceID, Type: "run_started", Payload: state})
				startedCh <- runID
			}()
			return state, nil
		}
	}

	t.Run("session_cancel_returns_cancelled_and_allows_followup_prompt", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		startedCh := make(chan string, 1)
		fix.runtime.onStartRun = newHangingRunStarter(startedCh)

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/unmatched", MCPServers: []json.RawMessage{}}, &sess)

		_, promptRespCh, err := client.callAsync(MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "start slow run"}},
		})
		if err != nil {
			t.Fatalf("callAsync prompt: %v", err)
		}
		runID := waitChan(t, startedCh, "run_started", testEventTimeout)

		client.notify(t, MethodSessionCancel, CancelNotification{SessionID: sess.SessionID})

		cancelledID := waitChan(t, fix.runtime.cancelCh, "runtime.CancelRun", testEventTimeout)
		if cancelledID != runID {
			t.Fatalf("CancelRun ID = %q, want %q", cancelledID, runID)
		}

		entry := client.waitResponse(t, MethodSessionPrompt, promptRespCh, testEventTimeout)
		if entry.Message.Error != nil {
			t.Fatalf("session/cancel prompt returned RPC error %#v, want PromptResponse{stopReason: cancelled}", entry.Message.Error)
		}
		var cancelResp PromptResponse
		if err := json.Unmarshal(entry.Message.Result, &cancelResp); err != nil {
			t.Fatalf("unmarshal cancelled PromptResponse: %v", err)
		}
		if cancelResp.StopReason != StopReasonCancelled {
			t.Fatalf("stopReason = %q, want %q", cancelResp.StopReason, StopReasonCancelled)
		}

		// Follow-up prompt on the same session must succeed cleanly.
		fix.runtime.onStartRun = nil // use default immediate completion
		var followResp PromptResponse
		client.call(t, MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "follow up after cancel"}},
		}, &followResp)
		if followResp.StopReason != StopReasonEndTurn {
			t.Fatalf("follow-up prompt stopReason = %q, want %q", followResp.StopReason, StopReasonEndTurn)
		}
	})

	t.Run("protocol_cancel_request_cancels_inflight_prompt", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		startedCh := make(chan string, 1)
		fix.runtime.onStartRun = newHangingRunStarter(startedCh)

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/unmatched", MCPServers: []json.RawMessage{}}, &sess)

		reqID, promptRespCh, err := client.callAsync(MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "cancel via $/cancel_request"}},
		})
		if err != nil {
			t.Fatalf("callAsync prompt: %v", err)
		}
		runID := waitChan(t, startedCh, "run_started", testEventTimeout)

		client.notify(t, MethodProtocolCancelRequest, CancelRequestParams{RequestID: reqID})

		cancelledID := waitChan(t, fix.runtime.cancelCh, "runtime.CancelRun via $/cancel_request", testEventTimeout)
		if cancelledID != runID {
			t.Fatalf("CancelRun ID = %q, want %q", cancelledID, runID)
		}

		entry := client.waitResponse(t, MethodSessionPrompt, promptRespCh, testEventTimeout)
		if entry.Message.Error != nil {
			if entry.Message.Error.Code != ErrCodeRequestCancelled {
				t.Fatalf("$/cancel_request error code = %d, want %d or stopReason=cancelled", entry.Message.Error.Code, ErrCodeRequestCancelled)
			}
		} else {
			var resp PromptResponse
			if err := json.Unmarshal(entry.Message.Result, &resp); err != nil {
				t.Fatalf("unmarshal PromptResponse: %v", err)
			}
			if resp.StopReason != StopReasonCancelled {
				t.Fatalf("$/cancel_request stopReason = %q, want %q", resp.StopReason, StopReasonCancelled)
			}
		}

		// Connection stays usable after $/cancel_request.
		var listResp ListSessionsResponse
		client.call(t, MethodSessionList, ListSessionsRequest{}, &listResp)
	})

	t.Run("client_disconnect_mid_run_cancels_run_and_exits_serve_transport", func(t *testing.T) {
		fix := newDefaultACPFixture(t)
		startedCh := make(chan string, 1)
		fix.runtime.onStartRun = newHangingRunStarter(startedCh)

		client := newTestACPClient(t, fix.system)
		client.initialize(t, ClientCapabilities{})
		var sess NewSessionResponse
		client.call(t, MethodSessionNew, NewSessionRequest{CWD: "/unmatched", MCPServers: []json.RawMessage{}}, &sess)

		if _, _, err := client.callAsync(MethodSessionPrompt, PromptRequest{
			SessionID: sess.SessionID,
			Prompt:    []ContentBlock{{Type: "text", Text: "disconnect mid-run"}},
		}); err != nil {
			t.Fatalf("callAsync prompt: %v", err)
		}
		runID := waitChan(t, startedCh, "run_started before disconnect", testEventTimeout)

		// Abruptly close client transport mid-run.
		client.closeClientTransport()

		cancelledID := waitChan(t, fix.runtime.cancelCh, "CancelRun on transport disconnect", testEventTimeout)
		if cancelledID != runID {
			t.Fatalf("CancelRun on disconnect ID = %q, want %q", cancelledID, runID)
		}
		_ = client.waitServeDone(t, testEventTimeout)
		if cancelled := fix.runtime.cancelledRunsSnapshot(); len(cancelled) == 0 {
			t.Fatal("expected at least one CancelRun call on disconnect")
		}
	})
}

// ============================================================================
// 10. Extension Method / Notification Dispatch & Unknown Handling
// ============================================================================

func TestACPExtensionDispatchAndUnknownHandling(t *testing.T) {
	fix := newDefaultACPFixture(t)

	if err := fix.system.Extensions().RegisterMethod("_eucli/echo", func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage) (any, error) {
		var req struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
		}
		if err := extCtx.SendNotification(ctx, "_eucli/echo_event", map[string]any{
			"echoed": req.Message,
		}); err != nil {
			return nil, err
		}
		return map[string]any{
			"reply": "echo:" + req.Message,
		}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(_eucli/echo) failed: %v", err)
	}

	pingCh := make(chan map[string]any, 1)
	if err := fix.system.Extensions().RegisterNotification("_eucli/ping", func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage) {
		var payload map[string]any
		_ = json.Unmarshal(params, &payload)
		pingCh <- payload
	}); err != nil {
		t.Fatalf("RegisterNotification(_eucli/ping) failed: %v", err)
	}

	client := newTestACPClient(t, fix.system)
	client.initialize(t, ClientCapabilities{})

	// 1. Registered custom method returns result and emits notification via ExtensionContext.
	var echoResp map[string]any
	client.call(t, "_eucli/echo", map[string]any{"message": "hello ext"}, &echoResp)
	if echoResp["reply"] != "echo:hello ext" {
		t.Fatalf("_eucli/echo reply = %#v, want echo:hello ext", echoResp)
	}
	extNotif := client.waitNotification(t, testEventTimeout, func(m RPCMessage) bool {
		return m.Method == "_eucli/echo_event"
	})
	var extPayload map[string]any
	if err := json.Unmarshal(extNotif.Message.Params, &extPayload); err != nil || extPayload["echoed"] != "hello ext" {
		t.Fatalf("_eucli/echo_event params = %s (err=%v), want echoed=hello ext", string(extNotif.Message.Params), err)
	}

	// 2. Unknown custom method returns -32601 Method not found.
	unknownErr := client.callExpectError(t, "_eucli/unknown", map[string]any{})
	if unknownErr.Code != ErrCodeMethodNotFound {
		t.Fatalf("_eucli/unknown error code = %d, want %d (%q)", unknownErr.Code, ErrCodeMethodNotFound, unknownErr.Message)
	}

	// 3. Registered custom notification invokes handler.
	client.notify(t, "_eucli/ping", map[string]any{"seq": 7})
	pingPayload := waitChan(t, pingCh, "_eucli/ping handler", testEventTimeout)
	if seq, ok := pingPayload["seq"].(float64); !ok || int(seq) != 7 {
		t.Fatalf("_eucli/ping payload = %#v, want seq=7", pingPayload)
	}

	// 4. Unknown custom notification MUST NOT emit an error response.
	client.notify(t, "_eucli/ignored", map[string]any{"noop": true})
	// Flush wire with a normal synchronous RPC call.
	var flushEcho map[string]any
	client.call(t, "_eucli/echo", map[string]any{"message": "flush"}, &flushEcho)
	if flushEcho["reply"] != "echo:flush" {
		t.Fatalf("flush _eucli/echo reply = %#v, want echo:flush", flushEcho)
	}
	if unmatched := client.unmatchedResponsesSnapshot(); len(unmatched) != 0 {
		t.Fatalf("unknown notification _eucli/ignored emitted unexpected response frames: %#v", unmatched)
	}
}
