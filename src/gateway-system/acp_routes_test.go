package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"eucli-box/pkg/types"
)

const (
	acpTestFixedKey        = "acp-direct-fixed-key"
	acpTestPersistentKey   = "acp-business-long-term-key"
	acpTestPersistentKeyID = "persistent-key-1"
	acpTestRelayKey        = "ebr_acp_isolated_relay_key"
	acpTestWrongKey        = "acp-wrong-key"
)

// fakeGatewayACP 是 ACP 子系统的测试替身：
// 收到任意 JSON 帧即原样回显，并持续阻塞在 conn.ReadMessage() 直到对端断开或网关/访问层关闭连接。
type fakeGatewayACP struct {
	exited chan error
}

func newFakeGatewayACP() *fakeGatewayACP {
	return &fakeGatewayACP{
		exited: make(chan error, 32),
	}
}

func (f *fakeGatewayACP) ServeWebSocket(ctx context.Context, conn *websocket.Conn) error {
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopWatch:
		}
	}()

	var exitErr error
	defer func() {
		select {
		case f.exited <- exitErr:
		default:
		}
	}()

	for {
		messageType, payload, err := conn.ReadMessage()
		if err != nil {
			exitErr = err
			return err
		}
		if err := conn.WriteMessage(messageType, payload); err != nil {
			exitErr = err
			return err
		}
	}
}

func (f *fakeGatewayACP) waitExit(t *testing.T, label string) {
	t.Helper()
	select {
	case <-f.exited:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: ACP ServeWebSocket did not exit", label)
	}
}

// acpTrackingAccess 复用 relayMatrixAccess（内嵌 fakeGatewayAccess）实现完整业务/中转密钥隔离，
// 同时记录长期连接登记与注销，便于在测试中模拟停用/删除长期 Key 时主动断开活跃连接。
type acpTrackingAccess struct {
	*relayMatrixAccess

	connMu         sync.Mutex
	connections    map[string][]interface{ Close() error }
	registeredCh   chan string
	unregisteredCh chan string
}

func newACPTrackingAccess(withPersistentKeyRecord bool) *acpTrackingAccess {
	base := newRelayMatrixAccess()
	base.relayKey = acpTestRelayKey
	if withPersistentKeyRecord {
		base.persistentKey = acpTestPersistentKey
		base.keys = []types.PersistentKeyView{
			{ID: acpTestPersistentKeyID, Name: "acp-business-key", Enabled: true},
		}
	} else {
		base.persistentKey = ""
		base.keys = nil
	}
	return &acpTrackingAccess{
		relayMatrixAccess: base,
		connections:       map[string][]interface{ Close() error }{},
		registeredCh:      make(chan string, 32),
		unregisteredCh:    make(chan string, 32),
	}
}

func (f *acpTrackingAccess) RegisterConnection(keyID string, closer interface{ Close() error }) {
	f.connMu.Lock()
	f.connections[keyID] = append(f.connections[keyID], closer)
	f.connMu.Unlock()
	select {
	case f.registeredCh <- keyID:
	default:
	}
}

func (f *acpTrackingAccess) UnregisterConnection(keyID string, closer interface{ Close() error }) {
	f.connMu.Lock()
	kept := make([]interface{ Close() error }, 0, len(f.connections[keyID]))
	for _, item := range f.connections[keyID] {
		if item != closer {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(f.connections, keyID)
	} else {
		f.connections[keyID] = kept
	}
	f.connMu.Unlock()
	select {
	case f.unregisteredCh <- keyID:
	default:
	}
}

func (f *acpTrackingAccess) activeConnectionCount(keyID string) int {
	f.connMu.Lock()
	defer f.connMu.Unlock()
	return len(f.connections[keyID])
}

func (f *acpTrackingAccess) waitRegistered(t *testing.T, wantKeyID string) {
	t.Helper()
	select {
	case got := <-f.registeredCh:
		if got != wantKeyID {
			t.Fatalf("RegisterConnection keyID = %q, want %q", got, wantKeyID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("RegisterConnection(%q) was not called", wantKeyID)
	}
}

func (f *acpTrackingAccess) waitUnregistered(t *testing.T, wantKeyID string) {
	t.Helper()
	select {
	case got := <-f.unregisteredCh:
		if got != wantKeyID {
			t.Fatalf("UnregisterConnection keyID = %q, want %q", got, wantKeyID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("UnregisterConnection(%q) was not called", wantKeyID)
	}
}

func (f *acpTrackingAccess) revokeConnections(keyID string) int {
	f.connMu.Lock()
	closers := append([]interface{ Close() error }(nil), f.connections[keyID]...)
	f.connMu.Unlock()
	for _, closer := range closers {
		_ = closer.Close()
	}
	return len(closers)
}

func newACPTestGateway(t *testing.T, fakes *gatewayFakes, config Config) System {
	t.Helper()
	if strings.TrimSpace(config.Addr) == "" {
		config.Addr = "127.0.0.1:0"
	}
	if config.SessionChanges == nil {
		config.SessionChanges = fakes.sessionChanges
	}
	return newTestGatewayWithConfig(t, fakes, config)
}

func acpBearerHeader(key string) http.Header {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+key)
	return header
}

func acpTokenQuery(key string) string {
	return "?token=" + url.QueryEscape(key)
}

func dialACPWebSocket(t *testing.T, label string, serverURL string, header http.Header, query string) *websocket.Conn {
	t.Helper()
	target := "ws" + strings.TrimPrefix(serverURL, "http") + "/ws/acp" + query
	conn, resp, err := websocket.DefaultDialer.Dial(target, header)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("%s: Dial(%s) error = %v status=%d", label, target, err, status)
	}
	return conn
}

func assertACPWebSocketRejected(t *testing.T, label string, serverURL string, header http.Header, query string, wantStatus int) {
	t.Helper()
	target := "ws" + strings.TrimPrefix(serverURL, "http") + "/ws/acp" + query
	conn, resp, err := websocket.DefaultDialer.Dial(target, header)
	if resp != nil {
		defer resp.Body.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		t.Fatalf("%s: Dial(%s) succeeded, want rejection status %d", label, target, wantStatus)
	}
	if resp == nil {
		t.Fatalf("%s: Dial(%s) error = %v with nil response, want status %d", label, target, err, wantStatus)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s: Dial(%s) status = %d, want %d (err=%v)", label, target, resp.StatusCode, wantStatus, err)
	}
}

type acpEchoMessage struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
}

func assertACPEchoRoundTrip(t *testing.T, label string, conn *websocket.Conn) {
	t.Helper()
	want := acpEchoMessage{JSONRPC: "2.0", ID: 1, Method: "ping"}
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := conn.WriteJSON(want); err != nil {
		t.Fatalf("%s: WriteJSON() error = %v", label, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var got acpEchoMessage
	if err := conn.ReadJSON(&got); err != nil {
		t.Fatalf("%s: ReadJSON() error = %v", label, err)
	}
	if got != want {
		t.Fatalf("%s: echoed = %#v, want %#v", label, got, want)
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})
}

func assertACPAllowed(t *testing.T, label string, acp *fakeGatewayACP, serverURL string, header http.Header, query string) {
	t.Helper()
	conn := dialACPWebSocket(t, label, serverURL, header, query)
	assertACPEchoRoundTrip(t, label, conn)
	if err := conn.Close(); err != nil {
		t.Fatalf("%s: conn.Close() error = %v", label, err)
	}
	acp.waitExit(t, label)
}

func assertWebSocketClosedImmediately(t *testing.T, label string, conn *websocket.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := conn.ReadMessage()
	if err == nil {
		t.Fatalf("%s: expected WebSocket close error, got nil", label)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("%s: WebSocket remained open until read deadline (%v)", label, err)
	}
}

// TestACPWebSocketRouteAbsentWhenUnconfigured 验证未装配 ACP 子系统时，
// GET /ws/acp 不注册且直接返回 404。
func TestACPWebSocketRouteAbsentWhenUnconfigured(t *testing.T) {
	fakes := newGatewayFakes()
	access := newACPTrackingAccess(true)
	system := newACPTestGateway(t, fakes, Config{
		Key:    acpTestFixedKey,
		Access: access,
		ACP:    nil,
	})

	directServer := httptest.NewServer(system.Handler())
	defer directServer.Close()
	longTermServer := httptest.NewServer(system.LongTermHandler())
	defer longTermServer.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws/acp", nil)
	req.Header.Set("Authorization", "Bearer "+acpTestFixedKey)
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("Handler() GET /ws/acp status = %d, want 404 body=%s", rec.Code, rec.Body.String())
	}

	assertACPWebSocketRejected(t, "Handler() unconfigured ACP", directServer.URL, acpBearerHeader(acpTestFixedKey), "", http.StatusNotFound)
	assertACPWebSocketRejected(t, "LongTermHandler() unconfigured ACP", longTermServer.URL, acpBearerHeader(acpTestPersistentKey), "", http.StatusNotFound)
}

// TestACPWebSocketAuthMatrix 验证 /ws/acp 在直连网关与长期端口双入口上的完整鉴权与密钥隔离矩阵。
func TestACPWebSocketAuthMatrix(t *testing.T) {
	t.Run("configured_auth", func(t *testing.T) {
		fakes := newGatewayFakes()
		access := newACPTrackingAccess(true)
		if !access.VerifyRelayKey(context.Background(), acpTestRelayKey).Valid {
			t.Fatalf("test fixture expects %q to be a valid relay key", acpTestRelayKey)
		}
		acp := newFakeGatewayACP()
		system := newACPTestGateway(t, fakes, Config{
			Key:    acpTestFixedKey,
			Access: access,
			ACP:    acp,
		})

		directServer := httptest.NewServer(system.Handler())
		defer directServer.Close()
		longTermServer := httptest.NewServer(system.LongTermHandler())
		defer longTermServer.Close()

		// 直连固定 Key：直连网关允许，长期端口拒绝 401。
		assertACPAllowed(t, "Handler fixed key Bearer", acp, directServer.URL, acpBearerHeader(acpTestFixedKey), "")
		assertACPAllowed(t, "Handler fixed key query", acp, directServer.URL, nil, acpTokenQuery(acpTestFixedKey))
		assertACPWebSocketRejected(t, "LongTermHandler fixed key Bearer", longTermServer.URL, acpBearerHeader(acpTestFixedKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler fixed key query", longTermServer.URL, nil, acpTokenQuery(acpTestFixedKey), http.StatusUnauthorized)

		// 业务长期 Key（Bearer 请求头与 ?token= 查询参数）：双入口均允许。
		assertACPAllowed(t, "Handler persistent key Bearer", acp, directServer.URL, acpBearerHeader(acpTestPersistentKey), "")
		assertACPAllowed(t, "Handler persistent key query", acp, directServer.URL, nil, acpTokenQuery(acpTestPersistentKey))
		assertACPAllowed(t, "LongTermHandler persistent key Bearer", acp, longTermServer.URL, acpBearerHeader(acpTestPersistentKey), "")
		assertACPAllowed(t, "LongTermHandler persistent key query", acp, longTermServer.URL, nil, acpTokenQuery(acpTestPersistentKey))

		// API 中转密钥（ebr_*）：双入口严格拒绝 401（双向密钥隔离）。
		relayAPIKeyHeader := http.Header{"x-api-key": {acpTestRelayKey}}
		assertACPWebSocketRejected(t, "Handler relay key Bearer", directServer.URL, acpBearerHeader(acpTestRelayKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler relay key query", directServer.URL, nil, acpTokenQuery(acpTestRelayKey), http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler relay key x-api-key", directServer.URL, relayAPIKeyHeader, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler relay key Bearer", longTermServer.URL, acpBearerHeader(acpTestRelayKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler relay key query", longTermServer.URL, nil, acpTokenQuery(acpTestRelayKey), http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler relay key x-api-key", longTermServer.URL, relayAPIKeyHeader, "", http.StatusUnauthorized)

		// 缺失 Key 或错误 Key：双入口均拒绝 401。
		assertACPWebSocketRejected(t, "Handler missing key", directServer.URL, nil, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler missing key", longTermServer.URL, nil, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler wrong key Bearer", directServer.URL, acpBearerHeader(acpTestWrongKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler wrong key query", directServer.URL, nil, acpTokenQuery(acpTestWrongKey), http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler wrong key Bearer", longTermServer.URL, acpBearerHeader(acpTestWrongKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler wrong key query", longTermServer.URL, nil, acpTokenQuery(acpTestWrongKey), http.StatusUnauthorized)
	})

	t.Run("unauthenticated_allowed_only_without_fixed_key_or_persistent_keys", func(t *testing.T) {
		// 1. Config.Key == "" 且 Access == nil：直连允许免鉴权（与 /ws/events 一致）。
		fakesNoAccess := newGatewayFakes()
		acpNoAccess := newFakeGatewayACP()
		systemNoAccess := newACPTestGateway(t, fakesNoAccess, Config{
			Key: "",
			ACP: acpNoAccess,
		})
		serverNoAccess := httptest.NewServer(systemNoAccess.Handler())
		defer serverNoAccess.Close()
		assertACPAllowed(t, "Handler no key and nil access", acpNoAccess, serverNoAccess.URL, nil, "")

		// 2. Config.Key == "" 且 Access 无任何长期 Key 记录：直连允许免鉴权；长期端口仍拒绝 401。
		fakesEmptyKeys := newGatewayFakes()
		accessEmptyKeys := newACPTrackingAccess(false)
		acpEmptyKeys := newFakeGatewayACP()
		systemEmptyKeys := newACPTestGateway(t, fakesEmptyKeys, Config{
			Key:    "",
			Access: accessEmptyKeys,
			ACP:    acpEmptyKeys,
		})
		directEmptyServer := httptest.NewServer(systemEmptyKeys.Handler())
		defer directEmptyServer.Close()
		longTermEmptyServer := httptest.NewServer(systemEmptyKeys.LongTermHandler())
		defer longTermEmptyServer.Close()

		assertACPAllowed(t, "Handler no fixed key and no persistent keys", acpEmptyKeys, directEmptyServer.URL, nil, "")
		assertACPWebSocketRejected(t, "LongTermHandler no persistent keys missing auth", longTermEmptyServer.URL, nil, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler no persistent keys relay key", longTermEmptyServer.URL, acpBearerHeader(acpTestRelayKey), "", http.StatusUnauthorized)

		// 3. Config.Key == "" 但已存在长期 Key 记录：免鉴权关闭，缺凭证/错误凭证/中转密钥均拒绝 401，仅有效长期 Key 允许。
		fakesWithKeys := newGatewayFakes()
		accessWithKeys := newACPTrackingAccess(true)
		acpWithKeys := newFakeGatewayACP()
		systemWithKeys := newACPTestGateway(t, fakesWithKeys, Config{
			Key:    "",
			Access: accessWithKeys,
			ACP:    acpWithKeys,
		})
		directWithKeysServer := httptest.NewServer(systemWithKeys.Handler())
		defer directWithKeysServer.Close()
		longTermWithKeysServer := httptest.NewServer(systemWithKeys.LongTermHandler())
		defer longTermWithKeysServer.Close()

		assertACPWebSocketRejected(t, "Handler persistent keys exist missing auth", directWithKeysServer.URL, nil, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler persistent keys exist wrong key", directWithKeysServer.URL, acpBearerHeader(acpTestWrongKey), "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "Handler persistent keys exist relay key", directWithKeysServer.URL, acpBearerHeader(acpTestRelayKey), "", http.StatusUnauthorized)
		assertACPAllowed(t, "Handler persistent keys exist valid Bearer", acpWithKeys, directWithKeysServer.URL, acpBearerHeader(acpTestPersistentKey), "")
		assertACPAllowed(t, "Handler persistent keys exist valid query", acpWithKeys, directWithKeysServer.URL, nil, acpTokenQuery(acpTestPersistentKey))

		assertACPWebSocketRejected(t, "LongTermHandler persistent keys exist missing auth", longTermWithKeysServer.URL, nil, "", http.StatusUnauthorized)
		assertACPWebSocketRejected(t, "LongTermHandler persistent keys exist relay key", longTermWithKeysServer.URL, acpBearerHeader(acpTestRelayKey), "", http.StatusUnauthorized)
		assertACPAllowed(t, "LongTermHandler persistent keys exist valid Bearer", acpWithKeys, longTermWithKeysServer.URL, acpBearerHeader(acpTestPersistentKey), "")
		assertACPAllowed(t, "LongTermHandler persistent keys exist valid query", acpWithKeys, longTermWithKeysServer.URL, nil, acpTokenQuery(acpTestPersistentKey))
	})
}

// TestACPWebSocketLongTermKeyRevocationClosesConnection 验证通过长期端口建立的 /ws/acp 连接
// 会向访问系统登记，且在长期 Key 停用/删除触发连接关闭时立即断开并注销登记。
func TestACPWebSocketLongTermKeyRevocationClosesConnection(t *testing.T) {
	fakes := newGatewayFakes()
	access := newACPTrackingAccess(true)
	acp := newFakeGatewayACP()
	system := newACPTestGateway(t, fakes, Config{
		Key:    acpTestFixedKey,
		Access: access,
		ACP:    acp,
	})

	longTermServer := httptest.NewServer(system.LongTermHandler())
	defer longTermServer.Close()

	conn := dialACPWebSocket(t, "LongTermHandler /ws/acp", longTermServer.URL, acpBearerHeader(acpTestPersistentKey), "")
	defer conn.Close()

	assertACPEchoRoundTrip(t, "live before revocation", conn)
	access.waitRegistered(t, acpTestPersistentKeyID)
	if got := access.activeConnectionCount(acpTestPersistentKeyID); got != 1 {
		t.Fatalf("activeConnectionCount(%q) before revocation = %d, want 1", acpTestPersistentKeyID, got)
	}

	if closed := access.revokeConnections(acpTestPersistentKeyID); closed != 1 {
		t.Fatalf("revokeConnections(%q) closed = %d, want 1", acpTestPersistentKeyID, closed)
	}

	assertWebSocketClosedImmediately(t, "after persistent key revocation", conn)
	acp.waitExit(t, "after persistent key revocation")
	access.waitUnregistered(t, acpTestPersistentKeyID)
	if got := access.activeConnectionCount(acpTestPersistentKeyID); got != 0 {
		t.Fatalf("activeConnectionCount(%q) after revocation = %d, want 0", acpTestPersistentKeyID, got)
	}
}

// TestACPWebSocketGatewayShutdownClosesConnection 验证调用网关 Shutdown 会干净关闭活跃的 /ws/acp WebSocket 连接。
func TestACPWebSocketGatewayShutdownClosesConnection(t *testing.T) {
	fakes := newGatewayFakes()
	acp := newFakeGatewayACP()
	system := newACPTestGateway(t, fakes, Config{
		Key: acpTestFixedKey,
		ACP: acp,
	})

	server := httptest.NewServer(system.Handler())
	defer server.Close()

	conn := dialACPWebSocket(t, "Handler /ws/acp", server.URL, acpBearerHeader(acpTestFixedKey), "")
	defer conn.Close()

	assertACPEchoRoundTrip(t, "live before shutdown", conn)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := system.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	assertWebSocketClosedImmediately(t, "after gateway shutdown", conn)
	acp.waitExit(t, "after gateway shutdown")
}
