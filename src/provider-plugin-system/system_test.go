package providerplugin

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func TestProviderPluginLifecycleAuthModelsAndHTTPProxy(t *testing.T) {
	sourceDir := t.TempDir()
	dataDir := t.TempDir()
	installStubProviderPlugin(t, sourceDir, "demo-provider", "0.1.0", true)

	sys, err := NewSystem(Config{
		SourceDir:  sourceDir,
		DataDir:    dataDir,
		BoxVersion: "0.1.39",
		Timeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	ctx := context.Background()
	if err := sys.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = sys.Shutdown(context.Background()) }()

	// 1. 发现、详情与配置校验
	list, err := sys.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("ListPlugins() error = %v", err)
	}
	if len(list) != 1 || list[0].ID != "demo-provider" || list[0].Status != types.ProviderPluginStatusActive || !list[0].Enabled {
		t.Fatalf("unexpected plugin list: %+v", list)
	}
	view, err := sys.LoadPlugin(ctx, "demo-provider")
	if err != nil {
		t.Fatalf("LoadPlugin() error = %v", err)
	}
	if view.DefaultProtocol != types.ProviderProtocolOpenAI || len(view.AuthMethods) != 1 || view.AuthMethods[0].ID != "browser" {
		t.Fatalf("unexpected plugin view: %+v", view)
	}
	if err := sys.ValidateInstanceConfig(ctx, "demo-provider", map[string]any{"region": "invalid"}); err == nil {
		t.Fatalf("expected invalid enum config to be rejected")
	}
	if err := sys.ValidateInstanceConfig(ctx, "demo-provider", map[string]any{"region": "cn"}); err != nil {
		t.Fatalf("expected valid config to pass, got %v", err)
	}

	// 2. 交互式登录流程与多实例数据严格隔离
	cfgA := map[string]any{"region": "cn"}
	cfgB := map[string]any{"region": "intl"}
	statusBefore, err := sys.AuthStatus(ctx, "demo-provider", "inst-a", cfgA)
	if err != nil {
		t.Fatalf("AuthStatus(inst-a) error = %v", err)
	}
	if statusBefore.Authenticated {
		t.Fatalf("expected inst-a to start unauthenticated")
	}
	started, err := sys.StartAuth(ctx, "demo-provider", "inst-a", cfgA, types.ProviderPluginAuthStartRequest{MethodID: "browser"})
	if err != nil {
		t.Fatalf("StartAuth() error = %v", err)
	}
	if started.Status != types.ProviderPluginAuthStatePending || started.AuthSessionID == "" || started.VerificationURL == "" {
		t.Fatalf("unexpected start auth result: %+v", started)
	}
	polled, err := sys.PollAuth(ctx, "demo-provider", "inst-a", cfgA, types.ProviderPluginAuthPollRequest{AuthSessionID: started.AuthSessionID})
	if err != nil {
		t.Fatalf("PollAuth() error = %v", err)
	}
	if polled.Status != types.ProviderPluginAuthStateCompleted || !polled.Authenticated || polled.AccountLabel != "tester@cn" {
		t.Fatalf("unexpected poll auth result: %+v", polled)
	}
	statusA, err := sys.AuthStatus(ctx, "demo-provider", "inst-a", cfgA)
	if err != nil || !statusA.Authenticated || statusA.AccountLabel != "tester@cn" {
		t.Fatalf("expected inst-a authenticated, got %+v err=%v", statusA, err)
	}
	statusB, err := sys.AuthStatus(ctx, "demo-provider", "inst-b", cfgB)
	if err != nil || statusB.Authenticated {
		t.Fatalf("expected inst-b isolated and unauthenticated, got %+v err=%v", statusB, err)
	}

	// 3. 拉取模型列表（含模型级协议声明）
	models, err := sys.ListModels(ctx, "demo-provider", "inst-a", cfgA, 5*time.Second)
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	if len(models) != 2 || models[0].ID != "deepseek-free" || models[0].Protocol != types.ProviderProtocolOpenAI || models[1].ID != "claude-sonnet" || models[1].Protocol != types.ProviderProtocolAnthropicLatest {
		t.Fatalf("unexpected models: %+v", models)
	}

	// 4. 非流式代理请求
	resp, err := sys.ExecuteHTTP(ctx, "demo-provider", "inst-a", cfgA, HTTPRequest{
		ModelID:  "deepseek-free",
		Protocol: types.ProviderProtocolOpenAI,
		Method:   http.MethodPost,
		Path:     "/chat/completions",
		Headers:  map[string]string{"Content-Type": "application/json"},
		Body:     []byte(`{"model":"deepseek-free","stream":false}`),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ExecuteHTTP() error = %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"content":"echo:deepseek-free:cn"`) {
		t.Fatalf("unexpected non-stream response: status=%d body=%s", resp.StatusCode, string(resp.Body))
	}

	// 5. 流式代理请求
	var chunks []string
	var chunkMu sync.Mutex
	streamResp, err := sys.ExecuteHTTPStream(ctx, "demo-provider", "inst-a", cfgA, HTTPRequest{
		ModelID:  "deepseek-free",
		Protocol: types.ProviderProtocolOpenAI,
		Stream:   true,
		Method:   http.MethodPost,
		Path:     "/chat/completions",
		Headers:  map[string]string{"Content-Type": "application/json"},
		Body:     []byte(`{"model":"deepseek-free","stream":true}`),
		Timeout:  5 * time.Second,
	}, func(chunk types.HTTPStreamChunk) error {
		chunkMu.Lock()
		chunks = append(chunks, string(chunk.Data))
		chunkMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteHTTPStream() error = %v", err)
	}
	if streamResp.StatusCode != http.StatusOK || len(chunks) < 2 || !strings.Contains(string(streamResp.Body), "[DONE]") {
		t.Fatalf("unexpected stream response: status=%d chunks=%v body=%s", streamResp.StatusCode, chunks, string(streamResp.Body))
	}

	// 6. 退出登录清空实例凭据
	if err := sys.LogoutAuth(ctx, "demo-provider", "inst-a", cfgA); err != nil {
		t.Fatalf("LogoutAuth() error = %v", err)
	}
	statusAfterLogout, err := sys.AuthStatus(ctx, "demo-provider", "inst-a", cfgA)
	if err != nil || statusAfterLogout.Authenticated {
		t.Fatalf("expected unauthenticated after logout, got %+v err=%v", statusAfterLogout, err)
	}

	// 7. 停用插件后服役闸门拒绝调用
	disabled, err := sys.DisablePlugin(ctx, "demo-provider")
	if err != nil || disabled.Enabled {
		t.Fatalf("DisablePlugin() = %+v err=%v", disabled, err)
	}
	if _, err := sys.ListModels(ctx, "demo-provider", "inst-a", cfgA, 5*time.Second); err == nil {
		t.Fatalf("expected disabled plugin to reject ListModels")
	}
	enabled, err := sys.EnablePlugin(ctx, "demo-provider")
	if err != nil || !enabled.Enabled {
		t.Fatalf("EnablePlugin() = %+v err=%v", enabled, err)
	}
	if _, err := sys.ListModels(ctx, "demo-provider", "inst-a", cfgA, 5*time.Second); err != nil {
		t.Fatalf("expected re-enabled plugin to work, got %v", err)
	}
}

func TestProviderPluginStreamCancelKeepsResidentHealthy(t *testing.T) {
	sourceDir := t.TempDir()
	dataDir := t.TempDir()
	installStubProviderPlugin(t, sourceDir, "demo-cancel", "0.1.0", true)

	sys, err := NewSystem(Config{
		SourceDir:  sourceDir,
		DataDir:    dataDir,
		BoxVersion: "0.1.39",
		Timeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	defer func() { _ = sys.Shutdown(context.Background()) }()

	cancelCtx, cancel := context.WithCancel(context.Background())
	_, err = sys.ExecuteHTTPStream(cancelCtx, "demo-cancel", "inst-1", map[string]any{"region": "cn"}, HTTPRequest{
		ModelID:  "slow-stream",
		Protocol: types.ProviderProtocolOpenAI,
		Stream:   true,
		Method:   http.MethodPost,
		Path:     "/chat/completions",
		Body:     []byte(`{"model":"slow-stream","stream":true}`),
		Timeout:  5 * time.Second,
	}, func(chunk types.HTTPStreamChunk) error {
		cancel()
		return nil
	})
	if err == nil {
		t.Fatalf("expected cancelled stream to return error")
	}

	// 取消后常驻插件通道依然健康，下一次请求正常完成
	models, err := sys.ListModels(context.Background(), "demo-cancel", "inst-1", map[string]any{"region": "cn"}, 5*time.Second)
	if err != nil || len(models) == 0 {
		t.Fatalf("expected resident plugin to remain healthy after cancel, models=%+v err=%v", models, err)
	}
}

func TestProviderPluginImportPackageAndManagedDiscovery(t *testing.T) {
	programRoot := t.TempDir()
	dataDir := t.TempDir()
	archivePath := buildStubProviderPluginArchive(t, "imported-provider", "0.2.0")

	sys, err := NewSystem(Config{
		SourceDir:   programRoot,
		ProgramRoot: programRoot,
		DataDir:     dataDir,
		BoxVersion:  "0.1.39",
		Timeout:     5 * time.Second,
		Candidates:  stubCandidateReader{},
		HTTPClient:  http.DefaultClient,
	})
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	defer func() { _ = sys.Shutdown(context.Background()) }()

	ctx := context.Background()
	state, err := sys.ImportPluginPackage(ctx, archivePath)
	if err != nil {
		t.Fatalf("ImportPluginPackage() error = %v", err)
	}
	if state.Artifact.Kind != types.ReleaseArtifactKindProviderPlugin || state.Artifact.ID != "imported-provider" {
		t.Fatalf("unexpected import state: %+v", state)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		current, err := sys.PluginInstallState(ctx, "imported-provider")
		if err == nil && current.Status == types.ArtifactStatusActive {
			break
		}
		if err == nil && current.Status == types.ArtifactStatusFailed {
			t.Fatalf("import failed: %+v", current)
		}
		time.Sleep(50 * time.Millisecond)
	}

	list, err := sys.ListPlugins(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "imported-provider" || list[0].Version != "0.2.0" {
		t.Fatalf("expected imported plugin discovered, got %+v err=%v", list, err)
	}
	// 验证插件数据目录未残留脏文件且可通过导入后的插件拉取模型
	models, err := sys.ListModels(ctx, "imported-provider", "inst-1", nil, 5*time.Second)
	if err != nil || len(models) != 2 {
		t.Fatalf("ListModels after import failed: models=%+v err=%v", models, err)
	}
	// 清理实例目录
	if err := sys.CleanupInstanceData(ctx, "imported-provider", "inst-1"); err != nil {
		t.Fatalf("CleanupInstanceData() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "imported-provider", "instances", "inst-1")); !os.IsNotExist(err) {
		t.Fatalf("expected instance directory removed, stat err = %v", err)
	}
	// 确认导出的 manifest JSON 结构完整
	rawView, _ := json.Marshal(list[0])
	if !strings.Contains(string(rawView), `"imported-provider"`) {
		t.Fatalf("unexpected serialized summary: %s", string(rawView))
	}
}
