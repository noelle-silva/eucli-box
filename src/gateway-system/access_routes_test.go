package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"eucli-box/pkg/types"
)

// fakeGatewayAccess 是访问系统的测试替身。
type fakeGatewayAccess struct {
	ports             []types.PersistentPort
	keys              []types.PersistentKeyView
	relayKeys         []types.RelayKeyView
	verifyResult      types.PersistentKeyVerifyResult
	relayVerifyResult types.RelayKeyVerifyResult
}

func (f *fakeGatewayAccess) ListPorts(ctx context.Context) ([]types.PersistentPort, error) {
	return f.ports, nil
}

func (f *fakeGatewayAccess) AddPort(ctx context.Context, name string, port int) (types.PersistentPort, error) {
	record := types.PersistentPort{ID: "port-1", Name: name, Port: port, DesiredState: types.PersistentPortDesiredDisabled, ActualState: types.PersistentPortActualStopped, CreatedAt: "2026-01-01T00:00:00Z"}
	f.ports = append(f.ports, record)
	return record, nil
}

func (f *fakeGatewayAccess) EnablePort(ctx context.Context, id string) (types.PersistentPort, error) {
	for i := range f.ports {
		if f.ports[i].ID == id {
			f.ports[i].DesiredState = types.PersistentPortDesiredEnabled
			f.ports[i].ActualState = types.PersistentPortActualRunning
			return f.ports[i], nil
		}
	}
	return types.PersistentPort{}, &accessNotFoundError{}
}

func (f *fakeGatewayAccess) DisablePort(ctx context.Context, id string) (types.PersistentPort, error) {
	for i := range f.ports {
		if f.ports[i].ID == id {
			f.ports[i].DesiredState = types.PersistentPortDesiredDisabled
			f.ports[i].ActualState = types.PersistentPortActualStopped
			return f.ports[i], nil
		}
	}
	return types.PersistentPort{}, &accessNotFoundError{}
}

func (f *fakeGatewayAccess) DeletePort(ctx context.Context, id string) error {
	for i := range f.ports {
		if f.ports[i].ID == id {
			f.ports = append(f.ports[:i], f.ports[i+1:]...)
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) ListKeys(ctx context.Context) ([]types.PersistentKeyView, error) {
	return f.keys, nil
}

func (f *fakeGatewayAccess) CreateKey(ctx context.Context, name string, expiresAt *string) (types.PersistentKeyCreated, error) {
	record := types.PersistentKeyCreated{ID: "key-1", Name: name, PlainKey: "plain-key-value", ExpiresAt: expiresAt, CreatedAt: "2026-01-01T00:00:00Z"}
	f.keys = append(f.keys, types.PersistentKeyView{ID: record.ID, Name: name, Enabled: true, ExpiresAt: expiresAt, CreatedAt: record.CreatedAt})
	return record, nil
}

func (f *fakeGatewayAccess) RevealKey(ctx context.Context, id string) (string, error) {
	if id != "key-1" {
		return "", &accessNotFoundError{}
	}
	return "plain-key-value", nil
}

func (f *fakeGatewayAccess) SetKeyEnabled(ctx context.Context, id string, enabled bool) error {
	for i := range f.keys {
		if f.keys[i].ID == id {
			f.keys[i].Enabled = enabled
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) SetKeyExpiration(ctx context.Context, id string, expiresAt *string) error {
	for i := range f.keys {
		if f.keys[i].ID == id {
			f.keys[i].ExpiresAt = expiresAt
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) DeleteKey(ctx context.Context, id string) error {
	for i := range f.keys {
		if f.keys[i].ID == id {
			f.keys = append(f.keys[:i], f.keys[i+1:]...)
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) VerifyKey(ctx context.Context, providedKey string) types.PersistentKeyVerifyResult {
	if strings.TrimSpace(providedKey) == "" {
		return types.PersistentKeyVerifyResult{Valid: false}
	}
	if f.verifyResult.Valid && f.verifyResult.KeyID != "" {
		return f.verifyResult
	}
	return types.PersistentKeyVerifyResult{Valid: false}
}

func (f *fakeGatewayAccess) RegisterConnection(keyID string, closer interface{ Close() error })   {}
func (f *fakeGatewayAccess) UnregisterConnection(keyID string, closer interface{ Close() error }) {}

func (f *fakeGatewayAccess) ListRelayKeys(ctx context.Context) ([]types.RelayKeyView, error) {
	return f.relayKeys, nil
}

func (f *fakeGatewayAccess) CreateRelayKey(ctx context.Context, name string, expiresAt *string) (types.RelayKeyCreated, error) {
	record := types.RelayKeyCreated{ID: "relay-key-1", Name: name, PlainKey: "plain-relay-key-value", ExpiresAt: expiresAt, CreatedAt: "2026-01-01T00:00:00Z"}
	f.relayKeys = append(f.relayKeys, types.RelayKeyView{ID: record.ID, Name: name, Enabled: true, ExpiresAt: expiresAt, CreatedAt: record.CreatedAt})
	return record, nil
}

func (f *fakeGatewayAccess) RevealRelayKey(ctx context.Context, id string) (string, error) {
	if id != "relay-key-1" {
		return "", &accessNotFoundError{}
	}
	return "plain-relay-key-value", nil
}

func (f *fakeGatewayAccess) SetRelayKeyEnabled(ctx context.Context, id string, enabled bool) error {
	for i := range f.relayKeys {
		if f.relayKeys[i].ID == id {
			f.relayKeys[i].Enabled = enabled
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) SetRelayKeyExpiration(ctx context.Context, id string, expiresAt *string) error {
	for i := range f.relayKeys {
		if f.relayKeys[i].ID == id {
			f.relayKeys[i].ExpiresAt = expiresAt
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) DeleteRelayKey(ctx context.Context, id string) error {
	for i := range f.relayKeys {
		if f.relayKeys[i].ID == id {
			f.relayKeys = append(f.relayKeys[:i], f.relayKeys[i+1:]...)
			return nil
		}
	}
	return &accessNotFoundError{}
}

func (f *fakeGatewayAccess) VerifyRelayKey(ctx context.Context, providedKey string) types.RelayKeyVerifyResult {
	if strings.TrimSpace(providedKey) == "" {
		return types.RelayKeyVerifyResult{Valid: false}
	}
	if f.relayVerifyResult.Valid && f.relayVerifyResult.KeyID != "" {
		return f.relayVerifyResult
	}
	return types.RelayKeyVerifyResult{Valid: false}
}

func (f *fakeGatewayAccess) RegisterRelayConnection(keyID string, closer interface{ Close() error }) {
}
func (f *fakeGatewayAccess) UnregisterRelayConnection(keyID string, closer interface{ Close() error }) {
}

type accessNotFoundError struct{}

func (e *accessNotFoundError) Error() string { return "not found" }

func newAccessTestGateway(t *testing.T, fakes *gatewayFakes, access AccessSystem) System {
	t.Helper()
	system, err := NewSystem(Config{Addr: "127.0.0.1:0", Key: "session-credential-0000000000000000000000000000000000000000000000000000000000000000", Access: access, SessionChanges: fakes.sessionChanges}, fakes.runtime, fakes.roles, fakes.groups, fakes.workspaces, fakes.providers, fakes.tools, fakes.sessions, fakes.stickers, fakes.hooks, fakes.placeholders, fakes.systemPlugins, fakes.assist, fakes.releaseSource, fakes.requestRecords, fakes.promptLibraries, fakes.promptFolders, fakes.taskTrees)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	return system
}

func accessRequest(method string, path string, credential string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	return req
}

func accessRequestWithBody(method string, path string, credential string, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	return req
}

func TestAccessRoutesRequireGatewayKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{verifyResult: types.PersistentKeyVerifyResult{Valid: true, KeyID: "key-1"}}
	system := newAccessTestGateway(t, fakes, access)
	for _, path := range []string{
		"/api/access/persistent-ports",
		"/api/access/persistent-keys",
	} {
		rec := httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, path, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s 无 Key status = %d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAccessRoutesAllowGatewayKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/persistent-ports", "session-credential-0000000000000000000000000000000000000000000000000000000000000000"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET persistent-ports status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAccessRoutesAddPortValidatesRange(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	credential := "session-credential-0000000000000000000000000000000000000000000000000000000000000000"
	for _, body := range []string{`{"name":"a","port":0}`, `{"name":"a","port":65536}`, `{"name":"","port":8080}`} {
		req := accessRequestWithBody(http.MethodPost, "/api/access/persistent-ports", credential, body)
		rec := httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST persistent-ports %s status = %d body=%s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestAccessRoutesKeyRevealAndExpiration(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	credential := "session-credential-0000000000000000000000000000000000000000000000000000000000000000"

	// 先创建 Key
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequestWithBody(http.MethodPost, "/api/access/persistent-keys", credential, `{"name":"测试 Key"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/persistent-keys/key-1/reveal", credential))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "plain-key-value") {
		t.Fatalf("reveal status = %d body=%s", rec.Code, rec.Body.String())
	}

	req := accessRequestWithBody(http.MethodPut, "/api/access/persistent-keys/key-1/expiration", credential, `{"expiresAt":null}`)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expiration status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBoxInfoRoute(t *testing.T) {
	fakes := newGatewayFakes()
	system := newAccessTestGateway(t, fakes, nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/box/info", "session-credential-0000000000000000000000000000000000000000000000000000000000000000"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "version") {
		t.Fatalf("GET /api/box/info status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestLongTermHandlerRejectsWithoutKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	rec := httptest.NewRecorder()
	system.LongTermHandler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/release", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("LongTermHandler() 无 Key status = %d body=%s", rec.Code, rec.Body.String())
	}
}

// 长期端口入口是纯业务访问身份：长期 Key 即使有效，也不能管理访问设置。
func TestLongTermHandlerCannotManageAccessSettings(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{verifyResult: types.PersistentKeyVerifyResult{Valid: true, KeyID: "key-1"}}
	system := newAccessTestGateway(t, fakes, access)
	for _, path := range []string{
		"/api/access/persistent-ports",
		"/api/access/persistent-keys",
		"/api/access/persistent-keys/key-1/reveal",
	} {
		rec := httptest.NewRecorder()
		system.LongTermHandler().ServeHTTP(rec, accessRequest(http.MethodGet, path, "some-long-term-key"))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("LongTermHandler() %s status = %d body=%s", path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "长期 Key 无权管理访问设置") {
			t.Fatalf("LongTermHandler() %s body = %s", path, rec.Body.String())
		}
	}
}

// 网关直连入口接受有效长期 Key 作为身份（客户端以"地址+长期 Key"直连网关）。
func TestDirectGatewayAcceptsLongTermKey(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{verifyResult: types.PersistentKeyVerifyResult{Valid: true, KeyID: "key-1"}}
	system := newAccessTestGateway(t, fakes, access)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/box/info", "some-long-term-key"))
	if rec.Code != http.StatusOK {
		t.Fatalf("直连长期 Key status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/persistent-keys", "some-long-term-key"))
	if rec.Code != http.StatusOK {
		t.Fatalf("直连长期 Key 管理访问设置 status = %d body=%s", rec.Code, rec.Body.String())
	}
}

// 网关未配置固定 Key 且访问系统没有任何长期 Key 记录时：
// 允许无凭证访问（首次建立连接，客户端尚未配置任何身份），但已配置了长期 Key 记录后必须验证身份。
func TestDirectGatewayRequiresIdentityOnceAnyKeyExists(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system, err := NewSystem(Config{Addr: "127.0.0.1:0", Access: access, SessionChanges: fakes.sessionChanges}, fakes.runtime, fakes.roles, fakes.groups, fakes.workspaces, fakes.providers, fakes.tools, fakes.sessions, fakes.stickers, fakes.hooks, fakes.placeholders, fakes.systemPlugins, fakes.assist, fakes.releaseSource, fakes.requestRecords, fakes.promptLibraries, fakes.promptFolders, fakes.taskTrees)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/box/info", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("无身份状态 status = %d body=%s", rec.Code, rec.Body.String())
	}
	access.keys = []types.PersistentKeyView{{ID: "key-1", Name: "测试 Key", Enabled: true}}
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/box/info", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("已配置身份后无 Key status = %d body=%s", rec.Code, rec.Body.String())
	}
}

// 网关直连身份下完整走通 7 条中转密钥管理路由。
func TestRelayKeyManagementRoutesLifecycle(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	credential := "session-credential-0000000000000000000000000000000000000000000000000000000000000000"

	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequestWithBody(http.MethodPost, "/api/access/relay-keys", credential, `{"name":"测试中转 Key"}`))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "plainKey") || !strings.Contains(rec.Body.String(), "plain-relay-key-value") {
		t.Fatalf("创建中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/relay-keys", credential))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "relay-key-1") || !strings.Contains(rec.Body.String(), "测试中转 Key") {
		t.Fatalf("列出中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/relay-keys/relay-key-1/reveal", credential))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "plainKey") || !strings.Contains(rec.Body.String(), "plain-relay-key-value") {
		t.Fatalf("查看中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	for _, test := range []struct {
		action      string
		wantEnabled string
	}{
		{action: "disable", wantEnabled: `"enabled":false`},
		{action: "enable", wantEnabled: `"enabled":true`},
	} {
		rec = httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, accessRequest(http.MethodPut, "/api/access/relay-keys/relay-key-1/"+test.action, credential))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), test.wantEnabled) {
			t.Fatalf("%s 中转 Key status = %d body=%s", test.action, rec.Code, rec.Body.String())
		}
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequestWithBody(http.MethodPut, "/api/access/relay-keys/relay-key-1/expiration", credential, `{"expiresAt":null}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "relay-key-1") {
		t.Fatalf("设置中转 Key 有效期 status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodDelete, "/api/access/relay-keys/relay-key-1", credential))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("删除中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/relay-keys", credential))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "relay-key-1") {
		t.Fatalf("删除后列出中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}
}

// 创建名称不能为空白；操作不存在的 ID 必须如实返回错误。
func TestRelayKeyManagementRoutesValidation(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)
	credential := "session-credential-0000000000000000000000000000000000000000000000000000000000000000"

	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequestWithBody(http.MethodPost, "/api/access/relay-keys", credential, `{"name":"   "}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "中转 Key 名称不能为空") {
		t.Fatalf("空名称创建中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/relay-keys/missing/reveal", credential))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "gateway.dependency_failed") {
		t.Fatalf("查看不存在中转 Key status = %d body=%s", rec.Code, rec.Body.String())
	}

	for _, test := range []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodPut, path: "/api/access/relay-keys/missing/enable"},
		{method: http.MethodPut, path: "/api/access/relay-keys/missing/disable"},
		{method: http.MethodPut, path: "/api/access/relay-keys/missing/expiration", body: `{"expiresAt":null}`},
		{method: http.MethodDelete, path: "/api/access/relay-keys/missing"},
	} {
		rec = httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, accessRequestWithBody(test.method, test.path, credential, test.body))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "gateway.invalid_request") {
			t.Fatalf("%s %s status = %d body=%s", test.method, test.path, rec.Code, rec.Body.String())
		}
	}
}

// 长期端口入口是纯业务访问身份：长期 Key 即使有效，也不能管理任何中转密钥路由。
func TestLongTermHandlerCannotManageRelayKeys(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{verifyResult: types.PersistentKeyVerifyResult{Valid: true, KeyID: "key-1"}}
	system := newAccessTestGateway(t, fakes, access)
	for _, test := range []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodGet, path: "/api/access/relay-keys"},
		{method: http.MethodPost, path: "/api/access/relay-keys", body: `{"name":"测试中转 Key"}`},
		{method: http.MethodGet, path: "/api/access/relay-keys/relay-key-1/reveal"},
		{method: http.MethodPut, path: "/api/access/relay-keys/relay-key-1/enable"},
		{method: http.MethodPut, path: "/api/access/relay-keys/relay-key-1/disable"},
		{method: http.MethodPut, path: "/api/access/relay-keys/relay-key-1/expiration", body: `{"expiresAt":null}`},
		{method: http.MethodDelete, path: "/api/access/relay-keys/relay-key-1"},
	} {
		rec := httptest.NewRecorder()
		system.LongTermHandler().ServeHTTP(rec, accessRequestWithBody(test.method, test.path, "some-long-term-key", test.body))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "长期 Key 无权管理访问设置") {
			t.Fatalf("LongTermHandler() %s %s status = %d body=%s", test.method, test.path, rec.Code, rec.Body.String())
		}
	}
}

// 仅持有效中转 Key 的客户端不是网关管理身份，无权访问 /api/access/relay-keys。
func TestRelayKeyCannotAccessManagementRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{relayVerifyResult: types.RelayKeyVerifyResult{Valid: true, KeyID: "relay-key-1"}}
	system := newAccessTestGateway(t, fakes, access)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, accessRequest(http.MethodGet, "/api/access/relay-keys", "plain-relay-key-value"))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "gateway.unauthorized") {
		t.Fatalf("仅持中转 Key 访问管理路由 status = %d body=%s", rec.Code, rec.Body.String())
	}
}
