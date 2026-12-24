package modelprovider

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

type fakeProviderPluginSystem struct {
	plugins      map[string]types.ProviderPluginView
	models       map[string][]types.ModelInfo
	validateErr  error
	cleanedUp    []string
	lastReq      types.ProviderPluginHTTPRequest
	lastInstance string
	lastConfig   map[string]any
	respByModel  map[string]types.HTTPResponse
	streamChunks map[string][]string
}

func (f *fakeProviderPluginSystem) LoadPlugin(_ context.Context, pluginID string) (types.ProviderPluginView, error) {
	if view, ok := f.plugins[pluginID]; ok {
		return view, nil
	}
	return types.ProviderPluginView{}, providerNotFound("provider plugin not found", nil)
}

func (f *fakeProviderPluginSystem) ValidateInstanceConfig(_ context.Context, _ string, _ map[string]any) error {
	return f.validateErr
}

func (f *fakeProviderPluginSystem) CleanupInstanceData(_ context.Context, pluginID string, instanceID string) error {
	f.cleanedUp = append(f.cleanedUp, pluginID+"/"+instanceID)
	return nil
}

func (f *fakeProviderPluginSystem) ListModels(_ context.Context, pluginID string, instanceID string, instanceConfig map[string]any, _ time.Duration) ([]types.ModelInfo, error) {
	f.lastInstance = instanceID
	f.lastConfig = instanceConfig
	return f.models[pluginID], nil
}

func (f *fakeProviderPluginSystem) ExecuteHTTP(_ context.Context, _ string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginHTTPRequest) (types.HTTPResponse, error) {
	f.lastInstance = instanceID
	f.lastConfig = instanceConfig
	f.lastReq = req
	if resp, ok := f.respByModel[req.ModelID]; ok {
		return resp, nil
	}
	return types.HTTPResponse{
		StatusCode: http.StatusOK,
		Body:       []byte(`{"id":"chat-1","choices":[{"message":{"role":"assistant","content":"plugin-ok"}}]}`),
	}, nil
}

func (f *fakeProviderPluginSystem) ExecuteHTTPStream(_ context.Context, _ string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginHTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	f.lastInstance = instanceID
	f.lastConfig = instanceConfig
	f.lastReq = req
	chunks := f.streamChunks[req.ModelID]
	var joined strings.Builder
	for _, chunk := range chunks {
		joined.WriteString(chunk)
		if onChunk != nil {
			if err := onChunk(types.HTTPStreamChunk{Data: []byte(chunk)}); err != nil {
				return types.HTTPResponse{}, err
			}
		}
	}
	return types.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(joined.String())}, nil
}

func TestProviderConnectionModeValidationAndPluginDispatch(t *testing.T) {
	storage := newFakeProviderStorage()
	network := &fakeNetwork{}
	plugins := &fakeProviderPluginSystem{
		plugins: map[string]types.ProviderPluginView{
			"workbuddy": {
				ID:              "workbuddy",
				Name:            "WorkBuddy",
				Status:          types.ProviderPluginStatusActive,
				Enabled:         true,
				DefaultProtocol: types.ProviderProtocolOpenAI,
			},
		},
		models: map[string][]types.ModelInfo{
			"workbuddy": {
				{ID: "deepseek-v3", Name: "DeepSeek V3", Protocol: types.ProviderProtocolOpenAI, SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortMedium},
				{ID: "claude-sonnet", Name: "Claude Sonnet", Protocol: types.ProviderProtocolAnthropicLatest, SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortHigh},
			},
		},
		respByModel: map[string]types.HTTPResponse{
			"claude-sonnet": {
				StatusCode: http.StatusOK,
				Body:       []byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"anthropic-from-plugin"}],"stop_reason":"end_turn"}`),
			},
		},
		streamChunks: map[string][]string{
			"deepseek-v3": {
				"data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"content\":\"free \"}}]}\n\n",
				"data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"content\":\"deepseek\"}}]}\n\ndata: [DONE]\n\n",
			},
		},
	}

	sys, err := NewSystem(Config{ProviderPlugins: plugins}, network, storage)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	ctx := context.Background()

	// 1. 缺少接入模式必须快速失败，不做静默兜底
	if err := sys.SaveProvider(ctx, types.Provider{
		ID:       "bad-no-mode",
		Name:     "No Mode",
		BaseURL:  "https://api.example.com/v1",
		Protocol: types.ProviderProtocolOpenAI,
		APIKeys:  []types.ProviderAPIKey{{ID: "k1", Name: "K1", Key: "sk-1", Enabled: true, Weight: 1}},
	}); err == nil {
		t.Fatalf("expected missing connectionMode to fail fast")
	}

	// 2. 插件模式不能要求 BaseURL/APIKeys，但必须提供合法 PluginID
	if err := sys.SaveProvider(ctx, types.Provider{
		ID:             "bad-plugin",
		Name:           "Missing Plugin",
		ConnectionMode: types.ProviderConnectionModePlugin,
	}); err == nil {
		t.Fatalf("expected plugin mode without pluginId to fail")
	}

	// 3. 保存插件模式供应商并刷新模型
	provider := types.Provider{
		ID:             "wb-acct-1",
		Name:           "WorkBuddy 账号一",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "workbuddy",
		PluginConfig:   map[string]any{"edition": "china"},
	}
	if err := sys.SaveProvider(ctx, provider); err != nil {
		t.Fatalf("SaveProvider(plugin) error = %v", err)
	}
	models, err := sys.RefreshModels(ctx, "wb-acct-1")
	if err != nil || len(models) != 2 {
		t.Fatalf("RefreshModels(plugin) models=%+v err=%v", models, err)
	}
	if plugins.lastInstance != "wb-acct-1" || plugins.lastConfig["edition"] != "china" {
		t.Fatalf("unexpected plugin call context: inst=%q cfg=%+v", plugins.lastInstance, plugins.lastConfig)
	}

	// 4. 登记两个不同协议的模型并分别执行非流式 Anthropic 与流式 OpenAI
	loaded, err := sys.LoadProvider(ctx, "wb-acct-1")
	if err != nil {
		t.Fatalf("LoadProvider() error = %v", err)
	}
	loaded.RegisteredModels = []types.ProviderRegisteredModel{
		{ID: "ds", SourceModelID: "deepseek-v3", Protocol: types.ProviderProtocolOpenAI, SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortMedium},
		{ID: "cl", SourceModelID: "claude-sonnet", Protocol: types.ProviderProtocolAnthropicLatest, SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortHigh},
	}
	if err := sys.SaveProvider(ctx, loaded); err != nil {
		t.Fatalf("SaveProvider(registered models) error = %v", err)
	}

	anthropicResp, err := sys.Complete(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "wb-acct-1", ModelID: "cl"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete(claude-sonnet via plugin) error = %v", err)
	}
	if anthropicResp.Content != "anthropic-from-plugin" {
		t.Fatalf("unexpected anthropic response: %+v", anthropicResp)
	}
	if plugins.lastReq.Protocol != types.ProviderProtocolAnthropicLatest || plugins.lastReq.Path != "/messages" {
		t.Fatalf("expected anthropic protocol & /messages path, got %+v", plugins.lastReq)
	}

	var streamed strings.Builder
	streamResp, err := sys.CompleteStream(ctx, types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "wb-acct-1", ModelID: "ds"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
	}, func(event types.ModelStreamEvent) error {
		streamed.WriteString(event.ContentDelta)
		return nil
	})
	if err != nil {
		t.Fatalf("CompleteStream(deepseek-v3 via plugin) error = %v", err)
	}
	if streamResp.Content != "free deepseek" || streamed.String() != "free deepseek" {
		t.Fatalf("unexpected stream response: content=%q streamed=%q", streamResp.Content, streamed.String())
	}
	if plugins.lastReq.Protocol != types.ProviderProtocolOpenAI || plugins.lastReq.Path != "/chat/completions" || !plugins.lastReq.Stream {
		t.Fatalf("expected openai stream request, got %+v", plugins.lastReq)
	}

	// 5. 删除插件模式供应商时自动清理实例数据目录
	if err := sys.DeleteProvider(ctx, "wb-acct-1"); err != nil {
		t.Fatalf("DeleteProvider() error = %v", err)
	}
	if len(plugins.cleanedUp) != 1 || plugins.cleanedUp[0] != "workbuddy/wb-acct-1" {
		t.Fatalf("expected instance cleanup called, got %+v", plugins.cleanedUp)
	}
}
