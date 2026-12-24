package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/types"
	apirelay "eucli-box/src/api-relay-system"
	datastorage "eucli-box/src/data-storage-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	providerplugin "eucli-box/src/provider-plugin-system"
	requestrecord "eucli-box/src/request-record-system"
)

// TestRealCompiledProviderPluginsEndToEnd 在指定 EUCLI_REAL_PROVIDER_PLUGINS_DIR 时，
// 使用真实编译的 opencode-zen-free 与 workbuddy 单文件二进制跑通完整链路：
// 发现 -> 数据迁移 -> 握手 -> 双实例隔离认证 -> 刷新多协议模型 -> 非流式/流式对话 -> API 中转。
func TestRealCompiledProviderPluginsEndToEnd(t *testing.T) {
	pluginsRoot := strings.TrimSpace(os.Getenv("EUCLI_REAL_PROVIDER_PLUGINS_DIR"))
	if pluginsRoot == "" {
		t.Skip("set EUCLI_REAL_PROVIDER_PLUGINS_DIR to run real compiled provider plugins E2E")
	}

	// Mock OpenCode Zen upstream
	zenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"deepseek-v4.1-flash-free"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(
				`data: {"id":"zen-1","model":"deepseek-v4.1-flash-free","choices":[{"index":0,"delta":{"role":"assistant","content":"zen-ok"},"finish_reason":"stop"}]}` + "\n\n" +
					"data: [DONE]\n\n",
			))
		default:
			http.NotFound(w, r)
		}
	}))
	defer zenSrv.Close()

	// Mock WorkBuddy upstream
	wbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/state":
			_, _ = w.Write([]byte(`{"code":0,"data":{"state":"e2e-st","authUrl":"https://copilot.tencent.com/login"}}`))
		case "/v2/plugin/auth/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"accessToken":"wb-acc-1","refreshToken":"wb-ref-1","expiresIn":7200,"refreshExpiresIn":86400,"domain":"copilot.tencent.com"}}`))
		case "/v2/plugin/login/account":
			_, _ = w.Write([]byte(`{"code":0,"data":{"uid":"uid-e2e","nickname":"晶晶测试号","type":"personal"}}`))
		case "/v3/config":
			_, _ = w.Write([]byte(`{"code":0,"data":{
				"agents":[{"name":"cli","models":["deepseek-v4.1-flash","claude-sonnet-5.5"]}],
				"models":[
					{"id":"deepseek-v4.1-flash","name":"DeepSeek Free","credits":"x0.00","supportsReasoning":true,"reasoning":{"supportedEfforts":["low","high"],"defaultEffort":"high"}},
					{"id":"claude-sonnet-5.5","name":"Claude Sonnet","credits":"x1.00","supportsReasoning":true,"reasoning":{"supportedEfforts":["low","high"]}}
				]
			}}`))
		case "/v2/chat/completions":
			var bodyBytes []byte
			if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				bodyBytes, _ = io.ReadAll(gz)
				_ = gz.Close()
			} else {
				bodyBytes, _ = io.ReadAll(r.Body)
			}
			var reqObj map[string]any
			_ = json.Unmarshal(bodyBytes, &reqObj)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(
				`data: {"id":"wb-chat-1","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"wb-deepseek-ok"},"finish_reason":"stop"}]}` + "\n\n" +
					"data: [DONE]\n\n",
			))
		case "/v1/messages":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"wb-msg-1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\n" +
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
					"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"wb-claude-ok\"}}\n\n" +
					"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
					"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			))
		default:
			http.NotFound(w, r)
		}
	}))
	defer wbSrv.Close()

	t.Setenv("OPENCODE_ZEN_BASE_URL", zenSrv.URL+"/v1")
	t.Setenv("OPENCODE_ZEN_CATALOG_URL", zenSrv.URL+"/missing-catalog")
	t.Setenv("OPENCODE_ZEN_DOCS_URL", zenSrv.URL+"/missing-docs")
	t.Setenv("WORKBUDDY_CHINA_ENDPOINT", wbSrv.URL)

	ctx := context.Background()
	dataDir := t.TempDir()
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(ctx, dataDir, datastorage.StorageVersion{Version: "1.2.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if err := storage.Initialize(ctx); err != nil {
		t.Fatalf("storage.Initialize() error = %v", err)
	}

	boxRelease, err := boxrelease.Load()
	if err != nil {
		t.Fatalf("boxrelease.Load() error = %v", err)
	}

	pluginSys, err := providerplugin.NewSystem(providerplugin.Config{
		SourceDir:        pluginsRoot,
		DataDir:          filepath.Join(dataDir, "provider-plugins-data"),
		BoxVersion:       boxRelease.Version,
		Timeout:          15 * time.Second,
		MigrationTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("providerplugin.NewSystem() error = %v", err)
	}
	if err := pluginSys.Start(ctx); err != nil {
		t.Fatalf("pluginSys.Start() error = %v", err)
	}
	t.Cleanup(func() { _ = pluginSys.Shutdown(context.Background()) })

	plugins, err := pluginSys.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("ListPlugins() error = %v", err)
	}
	found := map[string]types.ProviderPluginSummary{}
	for _, p := range plugins {
		found[p.ID] = p
	}
	for _, id := range []string{"opencode-zen-free", "workbuddy"} {
		p, ok := found[id]
		if !ok || p.Status != types.ProviderPluginStatusActive || !p.Enabled {
			t.Fatalf("plugin %s not active: %#v", id, p)
		}
	}

	network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: 5 * time.Minute})
	if err != nil {
		t.Fatalf("networkrequest.NewSystem() error = %v", err)
	}
	records, err := requestrecord.NewSystem(network, storage)
	if err != nil {
		t.Fatalf("requestrecord.NewSystem() error = %v", err)
	}
	modelSys, err := modelprovider.NewSystem(modelprovider.Config{ProviderPlugins: pluginSys}, records, storage)
	if err != nil {
		t.Fatalf("modelprovider.NewSystem() error = %v", err)
	}
	relaySys, err := apirelay.NewSystem(modelSys)
	if err != nil {
		t.Fatalf("apirelay.NewSystem() error = %v", err)
	}

	// 1. OpenCode Zen Free：免登录刷新模型 -> 登记 -> 非流式对话
	zenProvider := types.Provider{
		ID:             "prov-zen",
		Name:           "OpenCode Zen Free",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "opencode-zen-free",
		PluginConfig:   map[string]any{"workingDirectory": "E:/demo"},
	}
	if err := modelSys.SaveProvider(ctx, zenProvider); err != nil {
		t.Fatalf("SaveProvider(zen) error = %v", err)
	}
	zenModels, err := modelSys.RefreshModels(ctx, "prov-zen")
	if err != nil || len(zenModels) == 0 {
		t.Fatalf("RefreshModels(zen) models=%#v err=%v", zenModels, err)
	}
	loadedZen, err := modelSys.LoadProvider(ctx, "prov-zen")
	if err != nil {
		t.Fatalf("LoadProvider(zen) error = %v", err)
	}
	loadedZen.RegisteredModels = []types.ProviderRegisteredModel{
		{ID: "zen-ds", SourceModelID: "deepseek-v4.1-flash-free", Protocol: types.ProviderProtocolOpenAI},
	}
	if err := modelSys.SaveProvider(ctx, loadedZen); err != nil {
		t.Fatalf("SaveProvider(zen registered) error = %v", err)
	}
	zenResp, err := modelSys.Complete(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "prov-zen", ModelID: "zen-ds"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hello"}},
	})
	if err != nil || zenResp.Content != "zen-ok" {
		t.Fatalf("Complete(zen) resp=%#v err=%v", zenResp, err)
	}

	// 2. WorkBuddy 双实例隔离认证 + 同一实例内双协议（OpenAI DeepSeek + Anthropic Claude）+ 流式对话 + API 中转
	wb1 := types.Provider{
		ID:             "prov-wb-1",
		Name:           "WorkBuddy 主号",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "workbuddy",
		PluginConfig:   map[string]any{"edition": "china", "freeOnly": false},
	}
	wb2 := types.Provider{
		ID:             "prov-wb-2",
		Name:           "WorkBuddy 小号",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "workbuddy",
		PluginConfig:   map[string]any{"edition": "china", "freeOnly": true},
	}
	if err := modelSys.SaveProvider(ctx, wb1); err != nil {
		t.Fatalf("SaveProvider(wb1) error = %v", err)
	}
	if err := modelSys.SaveProvider(ctx, wb2); err != nil {
		t.Fatalf("SaveProvider(wb2) error = %v", err)
	}

	authStart, err := pluginSys.StartAuth(ctx, "workbuddy", "prov-wb-1", wb1.PluginConfig, types.ProviderPluginAuthStartRequest{MethodID: "browser"})
	if err != nil || authStart.Status != types.ProviderPluginAuthStatePending {
		t.Fatalf("StartAuth(wb1) = %#v err=%v", authStart, err)
	}
	authPoll, err := pluginSys.PollAuth(ctx, "workbuddy", "prov-wb-1", wb1.PluginConfig, types.ProviderPluginAuthPollRequest{AuthSessionID: authStart.AuthSessionID})
	if err != nil || authPoll.Status != types.ProviderPluginAuthStateCompleted || authPoll.AccountLabel != "晶晶测试号" {
		t.Fatalf("PollAuth(wb1) = %#v err=%v", authPoll, err)
	}
	// 实例 2 尚未登录，验证凭据完全隔离
	st2, err := pluginSys.AuthStatus(ctx, "workbuddy", "prov-wb-2", wb2.PluginConfig)
	if err != nil || st2.Authenticated {
		t.Fatalf("expected prov-wb-2 unauthenticated, got %#v err=%v", st2, err)
	}

	wbModels, err := modelSys.RefreshModels(ctx, "prov-wb-1")
	if err != nil || len(wbModels) != 2 {
		t.Fatalf("RefreshModels(wb1) models=%#v err=%v", wbModels, err)
	}
	loadedWB1, err := modelSys.LoadProvider(ctx, "prov-wb-1")
	if err != nil {
		t.Fatalf("LoadProvider(wb1) error = %v", err)
	}
	loadedWB1.RegisteredModels = []types.ProviderRegisteredModel{
		{ID: "wb-ds", SourceModelID: "deepseek-v4.1-flash", Protocol: types.ProviderProtocolOpenAI},
		{ID: "wb-claude", SourceModelID: "claude-sonnet-5.5", Protocol: types.ProviderProtocolAnthropicLatest},
	}
	if err := modelSys.SaveProvider(ctx, loadedWB1); err != nil {
		t.Fatalf("SaveProvider(wb1 registered) error = %v", err)
	}

	dsResp, err := modelSys.Complete(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "prov-wb-1", ModelID: "wb-ds"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi deepseek"}},
	})
	if err != nil || dsResp.Content != "wb-deepseek-ok" {
		t.Fatalf("Complete(wb-ds) resp=%#v err=%v", dsResp, err)
	}

	claudeResp, err := modelSys.Complete(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "prov-wb-1", ModelID: "wb-claude"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi claude"}},
	})
	if err != nil || claudeResp.Content != "wb-claude-ok" {
		t.Fatalf("Complete(wb-claude) resp=%#v err=%v", claudeResp, err)
	}

	var streamed strings.Builder
	streamResp, err := modelSys.CompleteStream(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "prov-wb-1", ModelID: "wb-ds"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "stream"}},
	}, func(event types.ModelStreamEvent) error {
		streamed.WriteString(event.ContentDelta)
		return nil
	})
	if err != nil || streamResp.Content != "wb-deepseek-ok" || streamed.String() != "wb-deepseek-ok" {
		t.Fatalf("CompleteStream(wb-ds) resp=%#v streamed=%q err=%v", streamResp, streamed.String(), err)
	}

	// 验证 API 中转服务可直接复用供应商插件模型
	relayCatalog, err := relaySys.ListModels(ctx)
	if err != nil || len(relayCatalog) < 3 {
		t.Fatalf("relaySys.ListModels() catalog=%#v err=%v", relayCatalog, err)
	}
}
