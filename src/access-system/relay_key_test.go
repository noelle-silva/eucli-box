package accesssystem

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func newTestRelayKeyManager(t *testing.T, dataDir string) *RelayKeyManager {
	t.Helper()
	manager, err := NewRelayKeyManager(dataDir)
	if err != nil {
		t.Fatalf("NewRelayKeyManager() error = %v", err)
	}
	return manager.WithProtector(fakeProtector{})
}

func TestRelayKeyLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	manager := newTestRelayKeyManager(t, dir)

	created, err := manager.Create(ctx, "中转 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if !strings.HasPrefix(created.PlainKey, "ebr_") {
		t.Fatalf("Create() PlainKey = %q，期望 ebr_ 前缀", created.PlainKey)
	}
	if created.ID == "" || created.Name != "中转 Key" || created.CreatedAt == "" {
		t.Fatalf("Create() 返回缺少内容：%#v", created)
	}
	if created.ExpiresAt != nil {
		t.Fatalf("Create() ExpiresAt = %q，期望永不过期", *created.ExpiresAt)
	}

	views, err := manager.List(ctx)
	if err != nil || len(views) != 1 {
		t.Fatalf("List() = %#v, err = %v", views, err)
	}
	if views[0].ID != created.ID || !views[0].Enabled || views[0].LastUsedAt != nil {
		t.Fatalf("List() 摘要错误：%#v", views[0])
	}
	payload, err := os.ReadFile(relayKeysPath(dir))
	if err != nil {
		t.Fatalf("读取 relay-keys.json error = %v", err)
	}
	if strings.Contains(string(payload), created.PlainKey) {
		t.Fatalf("relay-keys.json 不应包含明文 Key")
	}

	plain, err := manager.Reveal(ctx, created.ID)
	if err != nil || plain != created.PlainKey {
		t.Fatalf("Reveal() = %q, err = %v", plain, err)
	}

	if err := manager.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatalf("SetEnabled(false) error = %v", err)
	}
	if views, err = manager.List(ctx); err != nil || views[0].Enabled {
		t.Fatalf("SetEnabled(false) 后 List() = %#v, err = %v", views, err)
	}
	if manager.HasValidKey() {
		t.Fatalf("停用后 HasValidKey() = true，期望 false")
	}
	if err := manager.SetEnabled(ctx, created.ID, true); err != nil {
		t.Fatalf("SetEnabled(true) error = %v", err)
	}
	if !manager.HasValidKey() {
		t.Fatalf("启用后 HasValidKey() = false，期望 true")
	}

	// 永不过期
	if err := manager.SetExpiration(ctx, created.ID, nil); err != nil {
		t.Fatalf("SetExpiration(nil) error = %v", err)
	}
	if views, err = manager.List(ctx); err != nil || views[0].ExpiresAt != nil {
		t.Fatalf("SetExpiration(nil) 后 List() = %#v, err = %v", views, err)
	}
	// 未过期
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	if err := manager.SetExpiration(ctx, created.ID, &future); err != nil {
		t.Fatalf("SetExpiration(future) error = %v", err)
	}
	if views, err = manager.List(ctx); err != nil || views[0].ExpiresAt == nil || *views[0].ExpiresAt != future {
		t.Fatalf("SetExpiration(future) 后 List() = %#v, err = %v", views, err)
	}
	if !manager.HasValidKey() {
		t.Fatalf("未过期时 HasValidKey() = false，期望 true")
	}
	// 已过期
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	if err := manager.SetExpiration(ctx, created.ID, &past); err != nil {
		t.Fatalf("SetExpiration(past) error = %v", err)
	}
	if manager.HasValidKey() {
		t.Fatalf("已过期时 HasValidKey() = true，期望 false")
	}
	if result := manager.VerifyKey(ctx, created.PlainKey); result.Valid {
		t.Fatalf("已过期 Key 通过 VerifyKey：%#v", result)
	}

	// 恢复永不过期后删除
	if err := manager.SetExpiration(ctx, created.ID, nil); err != nil {
		t.Fatalf("SetExpiration(nil) error = %v", err)
	}
	if err := manager.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if views, err = manager.List(ctx); err != nil || len(views) != 0 {
		t.Fatalf("Delete() 后 List() = %#v, err = %v", views, err)
	}
	if _, err := manager.Reveal(ctx, created.ID); err == nil {
		t.Fatalf("Delete() 后 Reveal() 未报错")
	}
	if manager.HasValidKey() {
		t.Fatalf("Delete() 后 HasValidKey() = true，期望 false")
	}
}

func TestRelayKeyCreateValidation(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())
	if _, err := manager.Create(ctx, "   ", nil); err == nil {
		t.Fatalf("Create() 空名称未被拒绝")
	}
	empty := ""
	if _, err := manager.Create(ctx, "空有效期", &empty); err == nil {
		t.Fatalf("Create() 空有效期字符串未被拒绝")
	}
	invalid := "not-a-time"
	if _, err := manager.Create(ctx, "无效有效期", &invalid); err == nil {
		t.Fatalf("Create() 非法有效期未被拒绝")
	}
}

func TestRelayKeyMissingIDErrors(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())
	cases := []struct {
		name string
		call func() error
	}{
		{name: "Reveal", call: func() error {
			_, err := manager.Reveal(ctx, "missing")
			return err
		}},
		{name: "SetEnabled", call: func() error {
			return manager.SetEnabled(ctx, "missing", false)
		}},
		{name: "SetExpiration", call: func() error {
			return manager.SetExpiration(ctx, "missing", nil)
		}},
		{name: "Delete", call: func() error {
			return manager.Delete(ctx, "missing")
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := test.call()
			if err == nil || !strings.Contains(err.Error(), "中转 Key 不存在") {
				t.Fatalf("%s() error = %v，期望「中转 Key 不存在」", test.name, err)
			}
		})
	}
}

func TestRelayKeyVerificationIsolation(t *testing.T) {
	ctx := context.Background()
	system, err := NewSystemWithProtector(t.TempDir(), fakeProtector{})
	if err != nil {
		t.Fatalf("NewSystemWithProtector() error = %v", err)
	}

	relayCreated, err := system.CreateRelayKey(ctx, "中转 Key", nil)
	if err != nil {
		t.Fatalf("CreateRelayKey() error = %v", err)
	}
	persistentCreated, err := system.CreateKey(ctx, "长期 Key", nil)
	if err != nil {
		t.Fatalf("CreateKey() error = %v", err)
	}

	relayResult := system.VerifyRelayKey(ctx, relayCreated.PlainKey)
	if !relayResult.Valid || relayResult.KeyID != relayCreated.ID {
		t.Fatalf("VerifyRelayKey() = %#v，期望通过", relayResult)
	}
	if verify := system.VerifyKey(ctx, relayCreated.PlainKey); verify.Valid {
		t.Fatalf("中转 Key 不应通过业务长期 Key 核验：%#v", verify)
	}
	views, err := system.ListRelayKeys(ctx)
	if err != nil || len(views) != 1 || views[0].LastUsedAt == nil {
		t.Fatalf("VerifyRelayKey() 未更新 LastUsedAt：%#v, err = %v", views, err)
	}

	if verify := system.VerifyRelayKey(ctx, persistentCreated.PlainKey); verify.Valid {
		t.Fatalf("业务长期 Key 不应通过中转 Key 核验：%#v", verify)
	}
	if verify := system.VerifyKey(ctx, persistentCreated.PlainKey); !verify.Valid || verify.KeyID != persistentCreated.ID {
		t.Fatalf("业务长期 Key 核验失败：%#v", verify)
	}
	if verify := system.VerifyRelayKey(ctx, "   "); verify.Valid {
		t.Fatalf("空白 Key 通过中转 Key 核验：%#v", verify)
	}

	if err := system.SetRelayKeyEnabled(ctx, relayCreated.ID, false); err != nil {
		t.Fatalf("SetRelayKeyEnabled(false) error = %v", err)
	}
	if verify := system.VerifyRelayKey(ctx, relayCreated.PlainKey); verify.Valid {
		t.Fatalf("已停用中转 Key 通过核验：%#v", verify)
	}

	expired := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	expiredCreated, err := system.CreateRelayKey(ctx, "过期 Key", &expired)
	if err != nil {
		t.Fatalf("CreateRelayKey(过期) error = %v", err)
	}
	if verify := system.VerifyRelayKey(ctx, expiredCreated.PlainKey); verify.Valid {
		t.Fatalf("已过期中转 Key 通过核验：%#v", verify)
	}

	if err := system.DeleteRelayKey(ctx, relayCreated.ID); err != nil {
		t.Fatalf("DeleteRelayKey() error = %v", err)
	}
	if verify := system.VerifyRelayKey(ctx, relayCreated.PlainKey); verify.Valid {
		t.Fatalf("已删除中转 Key 通过核验：%#v", verify)
	}
}

func TestRelayKeyDisableEndsConnections(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())
	created, err := manager.Create(ctx, "连接 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	registered := &recordingCloser{}
	unregistered := &recordingCloser{}
	manager.RegisterConnection(created.ID, registered)
	manager.RegisterConnection(created.ID, unregistered)
	manager.UnregisterConnection(created.ID, unregistered)
	if err := manager.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatalf("SetEnabled(false) error = %v", err)
	}
	if !registered.closed {
		t.Fatalf("SetEnabled(false) 未结束已登记连接")
	}
	if unregistered.closed {
		t.Fatalf("SetEnabled(false) 结束了已注销连接")
	}
}

func TestRelayKeyDeleteEndsConnections(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())
	created, err := manager.Create(ctx, "连接 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	closer := &recordingCloser{}
	manager.RegisterConnection(created.ID, closer)
	if err := manager.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if !closer.closed {
		t.Fatalf("Delete() 未结束持续连接")
	}
}

func TestRelayKeyExpirationEndsConnections(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())
	created, err := manager.Create(ctx, "连接 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	closer := &recordingCloser{}
	manager.RegisterConnection(created.ID, closer)
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	if err := manager.SetExpiration(ctx, created.ID, &past); err != nil {
		t.Fatalf("SetExpiration(past) error = %v", err)
	}
	if !closer.closed {
		t.Fatalf("SetExpiration(已过期) 未结束持续连接")
	}
}

func TestRelayKeyShutdownEndsConnections(t *testing.T) {
	ctx := context.Background()
	system, err := NewSystemWithProtector(t.TempDir(), fakeProtector{})
	if err != nil {
		t.Fatalf("NewSystemWithProtector() error = %v", err)
	}
	created, err := system.CreateRelayKey(ctx, "连接 Key", nil)
	if err != nil {
		t.Fatalf("CreateRelayKey() error = %v", err)
	}
	closer := &recordingCloser{}
	system.RegisterRelayConnection(created.ID, closer)
	system.Shutdown(ctx)
	if !closer.closed {
		t.Fatalf("Shutdown() 未结束中转持续连接")
	}
}

func TestRelayKeyRegisterConnectionRejectsUnusableKey(t *testing.T) {
	ctx := context.Background()
	manager := newTestRelayKeyManager(t, t.TempDir())

	missing := &recordingCloser{}
	manager.RegisterConnection("missing", missing)
	if !missing.closed {
		t.Fatalf("不存在的 Key 注册连接未被立即关闭")
	}

	disabled, err := manager.Create(ctx, "停用 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := manager.SetEnabled(ctx, disabled.ID, false); err != nil {
		t.Fatalf("SetEnabled(false) error = %v", err)
	}
	disabledCloser := &recordingCloser{}
	manager.RegisterConnection(disabled.ID, disabledCloser)
	if !disabledCloser.closed {
		t.Fatalf("已停用 Key 注册连接未被立即关闭")
	}

	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	expired, err := manager.Create(ctx, "过期 Key", &past)
	if err != nil {
		t.Fatalf("Create(过期) error = %v", err)
	}
	expiredCloser := &recordingCloser{}
	manager.RegisterConnection(expired.ID, expiredCloser)
	if !expiredCloser.closed {
		t.Fatalf("已过期 Key 注册连接未被立即关闭")
	}
}

func TestRelayKeyCorruptionRecoversByCreate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	system, err := NewSystemWithProtector(dir, fakeProtector{})
	if err != nil {
		t.Fatalf("NewSystemWithProtector() error = %v", err)
	}
	persistentCreated, err := system.CreateKey(ctx, "长期 Key", nil)
	if err != nil {
		t.Fatalf("CreateKey() error = %v", err)
	}

	target := relayKeysPath(dir)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(target, []byte("not-json"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	reopened, err := NewSystemWithProtector(dir, fakeProtector{})
	if err != nil {
		t.Fatalf("损坏的 relay-keys.json 不应阻断启动：%v", err)
	}
	if _, err := reopened.ListRelayKeys(ctx); err == nil {
		t.Fatalf("ListRelayKeys() error = nil，期望记录不可用")
	}
	if result := reopened.VerifyRelayKey(ctx, "ebr_invalid"); result.Valid {
		t.Fatalf("记录不可用时 VerifyRelayKey() = %#v，期望无效", result)
	}
	if _, err := reopened.CreateRelayKey(ctx, "重建中转 Key", nil); err != nil {
		t.Fatalf("CreateRelayKey() 重建失败：%v", err)
	}
	views, err := reopened.ListRelayKeys(ctx)
	if err != nil || len(views) != 1 || views[0].Name != "重建中转 Key" {
		t.Fatalf("重建后 ListRelayKeys() = %#v, err = %v", views, err)
	}
	persistentViews, err := reopened.ListKeys(ctx)
	if err != nil || len(persistentViews) != 1 || persistentViews[0].ID != persistentCreated.ID {
		t.Fatalf("重建中转 Key 不应影响长期 Key：%#v, err = %v", persistentViews, err)
	}
}

func TestRelayKeyWriteFailureKeepsMemoryState(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	manager := newTestRelayKeyManager(t, dir)
	existing, err := manager.Create(ctx, "原有 Key", nil)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	breakRelayKeyStorage(t, dir)

	if _, err := manager.Create(ctx, "失败 Key", nil); err == nil {
		t.Fatalf("Create() 落盘失败时未报错")
	}
	assertRelayKeysUnchanged(t, manager, existing)

	if err := manager.SetEnabled(ctx, existing.ID, false); err == nil {
		t.Fatalf("SetEnabled() 落盘失败时未报错")
	}
	assertRelayKeysUnchanged(t, manager, existing)

	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	if err := manager.SetExpiration(ctx, existing.ID, &future); err == nil {
		t.Fatalf("SetExpiration() 落盘失败时未报错")
	}
	assertRelayKeysUnchanged(t, manager, existing)

	if err := manager.Delete(ctx, existing.ID); err == nil {
		t.Fatalf("Delete() 落盘失败时未报错")
	}
	assertRelayKeysUnchanged(t, manager, existing)
}

// breakRelayKeyStorage 用同名目录替换 relay-keys.json，使原子替换落盘必定失败。
func breakRelayKeyStorage(t *testing.T, dataDir string) {
	t.Helper()
	target := relayKeysPath(dataDir)
	if err := os.Remove(target); err != nil {
		t.Fatalf("移除 relay-keys.json 失败：%v", err)
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("建立同名目录失败：%v", err)
	}
}

// assertRelayKeysUnchanged 验证内存记录仍保持指定 Key 的原始启用、永不过期状态。
func assertRelayKeysUnchanged(t *testing.T, manager *RelayKeyManager, expected types.RelayKeyCreated) {
	t.Helper()
	views, err := manager.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(views) != 1 || views[0].ID != expected.ID {
		t.Fatalf("List() = %#v，期望仅保留原记录", views)
	}
	if !views[0].Enabled || views[0].ExpiresAt != nil {
		t.Fatalf("List() = %#v，内存状态被落盘失败污染", views)
	}
}

func TestPortManagerEnableWithRelayKeyOnly(t *testing.T) {
	ctx := context.Background()
	system, err := NewSystemWithProtector(t.TempDir(), fakeProtector{})
	if err != nil {
		t.Fatalf("NewSystemWithProtector() error = %v", err)
	}
	portNumber := freeTCPPort(t)
	record, err := system.AddPort(ctx, "中转端口", portNumber)
	if err != nil {
		t.Fatalf("AddPort() error = %v", err)
	}
	system.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	if _, err := system.EnablePort(ctx, record.ID); err == nil || !strings.Contains(err.Error(), "没有有效的长期 Key 或中转 Key") {
		t.Fatalf("没有任何 Key 时 EnablePort() error = %v，期望明确拒绝", err)
	}

	relayCreated, err := system.CreateRelayKey(ctx, "仅中转 Key", nil)
	if err != nil {
		t.Fatalf("CreateRelayKey() error = %v", err)
	}
	enabled, err := system.EnablePort(ctx, record.ID)
	if err != nil {
		t.Fatalf("仅有中转 Key 时 EnablePort() error = %v", err)
	}
	if enabled.ActualState != types.PersistentPortActualRunning {
		t.Fatalf("EnablePort() ActualState = %q，期望 running", enabled.ActualState)
	}
	assertHTTPServing(t, portNumber)
	disabled, err := system.DisablePort(ctx, record.ID)
	if err != nil || disabled.ActualState != types.PersistentPortActualStopped {
		t.Fatalf("DisablePort() = %#v, err = %v", disabled, err)
	}

	// 删除中转 Key 后改用业务长期 Key，复合有效性校验同样成立。
	if err := system.DeleteRelayKey(ctx, relayCreated.ID); err != nil {
		t.Fatalf("DeleteRelayKey() error = %v", err)
	}
	if _, err := system.CreateKey(ctx, "长期 Key", nil); err != nil {
		t.Fatalf("CreateKey() error = %v", err)
	}
	enabled, err = system.EnablePort(ctx, record.ID)
	if err != nil {
		t.Fatalf("仅有长期 Key 时 EnablePort() error = %v", err)
	}
	if enabled.ActualState != types.PersistentPortActualRunning {
		t.Fatalf("EnablePort() ActualState = %q，期望 running", enabled.ActualState)
	}
	system.Shutdown(ctx)
}

// freeTCPPort 预留一个当前空闲的本地端口供端口管理器监听。
func freeTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("预留空闲端口失败：%v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("释放预留端口失败：%v", err)
	}
	return port
}

// assertHTTPServing 验证长期端口正在真实监听并处理请求。
func assertHTTPServing(t *testing.T, port int) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port))
	if err != nil {
		t.Fatalf("访问长期端口失败：%v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("长期端口状态码 = %d，期望 %d", response.StatusCode, http.StatusNoContent)
	}
}
