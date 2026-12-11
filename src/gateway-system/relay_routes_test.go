package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

const (
	relayMatrixFixedKey      = "gateway-fixed-key"
	relayMatrixPersistentKey = "business-long-term-key"
	relayMatrixValidKey      = "relay-key-valid-value"
	relayMatrixWrongKey      = "relay-key-wrong-value"
)

// relayMatrixAccess 是完整鉴权隔离矩阵的访问系统替身：
// 固定比较中转 Key 与业务长期 Key 的具体取值，并记录中转连接的取消器。
type relayMatrixAccess struct {
	*fakeGatewayAccess
	relayKey      string
	persistentKey string

	mu      sync.Mutex
	closers []interface{ Close() error }
}

func newRelayMatrixAccess() *relayMatrixAccess {
	return &relayMatrixAccess{
		fakeGatewayAccess: &fakeGatewayAccess{},
		relayKey:          relayMatrixValidKey,
		persistentKey:     relayMatrixPersistentKey,
	}
}

func (f *relayMatrixAccess) VerifyRelayKey(ctx context.Context, providedKey string) types.RelayKeyVerifyResult {
	if strings.TrimSpace(providedKey) == "" || providedKey != f.relayKey {
		return types.RelayKeyVerifyResult{Valid: false}
	}
	return types.RelayKeyVerifyResult{Valid: true, KeyID: "relay-key-1"}
}

func (f *relayMatrixAccess) VerifyKey(ctx context.Context, providedKey string) types.PersistentKeyVerifyResult {
	if strings.TrimSpace(providedKey) == "" || providedKey != f.persistentKey {
		return types.PersistentKeyVerifyResult{Valid: false}
	}
	return types.PersistentKeyVerifyResult{Valid: true, KeyID: "persistent-key-1"}
}

func (f *relayMatrixAccess) RegisterRelayConnection(keyID string, closer interface{ Close() error }) {
	f.mu.Lock()
	f.closers = append(f.closers, closer)
	f.mu.Unlock()
}

func (f *relayMatrixAccess) UnregisterRelayConnection(keyID string, closer interface{ Close() error }) {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := make([]interface{ Close() error }, 0, len(f.closers))
	for _, item := range f.closers {
		if item != closer {
			kept = append(kept, item)
		}
	}
	f.closers = kept
}

func (f *relayMatrixAccess) lastRegisteredCloser() interface{ Close() error } {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.closers) == 0 {
		return nil
	}
	return f.closers[len(f.closers)-1]
}

func (f *relayMatrixAccess) registeredCloserCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.closers)
}

// relayMatrixRelay 是中转子系统替身：hold 为真时一直等待请求上下文被取消，
// 用于验证密钥停用能立即断开正在进行中的中转请求。
type relayMatrixRelay struct {
	hold    bool
	started chan struct{}
	settled chan struct{}
}

func newRelayMatrixRelay(hold bool) *relayMatrixRelay {
	return &relayMatrixRelay{hold: hold, started: make(chan struct{}, 1), settled: make(chan struct{}, 1)}
}

func (f *relayMatrixRelay) HandleListModels(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (f *relayMatrixRelay) HandleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	f.holdUntilCancelled(w, r)
}

func (f *relayMatrixRelay) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (f *relayMatrixRelay) holdUntilCancelled(w http.ResponseWriter, r *http.Request) {
	if !f.hold {
		w.WriteHeader(http.StatusOK)
		return
	}
	f.started <- struct{}{}
	<-r.Context().Done()
	f.settled <- struct{}{}
}

func newRelayMatrixGateway(t *testing.T, fakes *gatewayFakes, config Config) System {
	t.Helper()
	if strings.TrimSpace(config.Addr) == "" {
		config.Addr = "127.0.0.1:0"
	}
	if config.SessionChanges == nil {
		config.SessionChanges = fakes.sessionChanges
	}
	system, err := NewSystem(config, fakes.runtime, fakes.roles, fakes.groups, fakes.workspaces, fakes.providers, fakes.tools, fakes.sessions, fakes.stickers, fakes.hooks, fakes.placeholders, fakes.systemPlugins, fakes.assist, fakes.releaseSource, fakes.requestRecords, fakes.promptLibraries, fakes.promptFolders, fakes.taskTrees)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	return system
}

// relayMatrixRequest 构造一次中转端点请求；headerName 为空时使用 Authorization Bearer。
func relayMatrixRequest(method string, path string, key string, headerName string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	if key == "" {
		return req
	}
	if headerName == "x-api-key" {
		req.Header.Set("x-api-key", key)
		return req
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return req
}

var relayMatrixRoutes = []struct {
	method string
	path   string
}{
	{method: http.MethodGet, path: "/v1/models"},
	{method: http.MethodPost, path: "/v1/chat/completions"},
	{method: http.MethodPost, path: "/v1/messages"},
}

// TestRelayRoutesAcceptValidRelayKey 验证有效中转 Key 可凭两种标准请求头
// 通过两个入口访问全部中转端点。
func TestRelayRoutesAcceptValidRelayKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := newRelayMatrixAccess()
	system := newRelayMatrixGateway(t, fakes, Config{Key: relayMatrixFixedKey, Access: access, Relay: newRelayMatrixRelay(false)})
	for _, entry := range []struct {
		name    string
		handler http.Handler
	}{
		{name: "Handler", handler: system.Handler()},
		{name: "LongTermHandler", handler: system.LongTermHandler()},
	} {
		for _, headerName := range []string{"Authorization", "x-api-key"} {
			for _, route := range relayMatrixRoutes {
				rec := httptest.NewRecorder()
				entry.handler.ServeHTTP(rec, relayMatrixRequest(route.method, route.path, relayMatrixValidKey, headerName))
				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s %s(%s) status = %d body=%s", entry.name, route.method, route.path, headerName, rec.Code, rec.Body.String())
				}
			}
		}
	}
}

// TestRelayRoutesRejectBusinessKeys 验证直连固定 Key 与业务长期 Key 都被中转端点拒绝，
// 且错误体严格跟随对应协议风格。
func TestRelayRoutesRejectBusinessKeys(t *testing.T) {
	fakes := newGatewayFakes()
	access := newRelayMatrixAccess()
	system := newRelayMatrixGateway(t, fakes, Config{Key: relayMatrixFixedKey, Access: access, Relay: newRelayMatrixRelay(false)})
	for _, entry := range []struct {
		name    string
		handler http.Handler
	}{
		{name: "Handler", handler: system.Handler()},
		{name: "LongTermHandler", handler: system.LongTermHandler()},
	} {
		for _, credential := range []string{relayMatrixFixedKey, relayMatrixPersistentKey} {
			chatRec := httptest.NewRecorder()
			entry.handler.ServeHTTP(chatRec, relayMatrixRequest(http.MethodPost, "/v1/chat/completions", credential, ""))
			assertRelayOpenAIUnauthorized(t, entry.name+" fixed-key /v1/chat/completions", chatRec)

			messagesRec := httptest.NewRecorder()
			entry.handler.ServeHTTP(messagesRec, relayMatrixRequest(http.MethodPost, "/v1/messages", credential, ""))
			assertRelayAnthropicUnauthorized(t, entry.name+" /v1/messages", messagesRec)

			modelsRec := httptest.NewRecorder()
			modelsRequest := relayMatrixRequest(http.MethodGet, "/v1/models", credential, "")
			modelsRequest.Header.Set(anthropicVersionHeaderName, "2023-06-01")
			entry.handler.ServeHTTP(modelsRec, modelsRequest)
			assertRelayAnthropicUnauthorized(t, entry.name+" /v1/models(anthropic)", modelsRec)
		}

		modelsRec := httptest.NewRecorder()
		entry.handler.ServeHTTP(modelsRec, relayMatrixRequest(http.MethodGet, "/v1/models", relayMatrixFixedKey, ""))
		assertRelayOpenAIUnauthorized(t, entry.name+" /v1/models(openai)", modelsRec)
	}
}

// TestRelayRoutesRejectMissingAndWrongKey 验证空 Key 与错误 Key 一律拒绝；
// 即使直连固定 Key 未配置，中转端点也绝不免鉴权。
func TestRelayRoutesRejectMissingAndWrongKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := newRelayMatrixAccess()
	system := newRelayMatrixGateway(t, fakes, Config{Key: "", Access: access, Relay: newRelayMatrixRelay(false)})
	for _, entry := range []struct {
		name    string
		handler http.Handler
	}{
		{name: "Handler", handler: system.Handler()},
		{name: "LongTermHandler", handler: system.LongTermHandler()},
	} {
		for _, credential := range []string{"", relayMatrixWrongKey, relayMatrixFixedKey} {
			for _, route := range relayMatrixRoutes {
				rec := httptest.NewRecorder()
				entry.handler.ServeHTTP(rec, relayMatrixRequest(route.method, route.path, credential, ""))
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("%s %s %s credential=%q status = %d body=%s", entry.name, route.method, route.path, credential, rec.Code, rec.Body.String())
				}
			}
		}
	}
}

// TestBusinessRoutesRejectRelayKey 验证反向隔离：有效中转 Key 无权访问任何业务与管理路由。
func TestBusinessRoutesRejectRelayKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := newRelayMatrixAccess()
	system := newRelayMatrixGateway(t, fakes, Config{Key: relayMatrixFixedKey, Access: access, Relay: newRelayMatrixRelay(false)})
	for _, entry := range []struct {
		name    string
		handler http.Handler
	}{
		{name: "Handler", handler: system.Handler()},
		{name: "LongTermHandler", handler: system.LongTermHandler()},
	} {
		for _, route := range []struct {
			method string
			path   string
		}{
			{method: http.MethodGet, path: "/api/box/info"},
			{method: http.MethodGet, path: "/api/roles"},
			{method: http.MethodGet, path: "/api/access/relay-keys"},
			{method: http.MethodGet, path: "/ws/events"},
		} {
			rec := httptest.NewRecorder()
			entry.handler.ServeHTTP(rec, relayMatrixRequest(route.method, route.path, relayMatrixValidKey, ""))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s %s status = %d body=%s", entry.name, route.method, route.path, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestRelayKeyDeactivationCancelsInFlightRequest 验证中转密钥停用/删除时
// 登记在连接表上的取消器能立即取消正在进行中的请求上下文。
func TestRelayKeyDeactivationCancelsInFlightRequest(t *testing.T) {
	for _, entryName := range []string{"Handler", "LongTermHandler"} {
		t.Run(entryName, func(t *testing.T) {
			fakes := newGatewayFakes()
			access := newRelayMatrixAccess()
			relay := newRelayMatrixRelay(true)
			system := newRelayMatrixGateway(t, fakes, Config{Key: relayMatrixFixedKey, Access: access, Relay: relay})
			handler := system.Handler()
			if entryName == "LongTermHandler" {
				handler = system.LongTermHandler()
			}
			rec := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				handler.ServeHTTP(rec, relayMatrixRequest(http.MethodPost, "/v1/chat/completions", relayMatrixValidKey, ""))
				close(done)
			}()
			select {
			case <-relay.started:
			case <-time.After(2 * time.Second):
				t.Fatal("relay request did not start")
			}
			closer := access.lastRegisteredCloser()
			if closer == nil {
				t.Fatal("relay connection was not registered")
			}
			if err := closer.Close(); err != nil {
				t.Fatalf("closer.Close() error = %v", err)
			}
			select {
			case <-relay.settled:
			case <-time.After(2 * time.Second):
				t.Fatal("relay request context was not cancelled")
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("relay handler did not return after cancellation")
			}
			if got := access.registeredCloserCount(); got != 0 {
				t.Fatalf("registered closers after request = %d", got)
			}
		})
	}
}

func assertRelayOpenAIUnauthorized(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("%s status = %d body=%s", label, rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Message string  `json:"message"`
			Type    string  `json:"type"`
			Code    *string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s decode error = %v body=%s", label, err, rec.Body.String())
	}
	if body.Error.Message != relayAuthMismatchMessage || body.Error.Type != relayAuthenticationType || body.Error.Code == nil || *body.Error.Code != "invalid_api_key" {
		t.Fatalf("%s OpenAI error body = %s", label, rec.Body.String())
	}
}

func assertRelayAnthropicUnauthorized(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("%s status = %d body=%s", label, rec.Code, rec.Body.String())
	}
	var body struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s decode error = %v body=%s", label, err, rec.Body.String())
	}
	if body.Type != "error" || body.Error.Type != relayAuthenticationType || body.Error.Message != relayAuthMismatchMessage {
		t.Fatalf("%s Anthropic error body = %s", label, rec.Body.String())
	}
}
