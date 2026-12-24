package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

func float64Ptr(value float64) *float64 {
	return &value
}

func TestNewSystemRejectsMissingDependencies(t *testing.T) {
	storage := newFakeProviderStorage()
	if _, err := NewSystem(Config{}, nil, storage); err == nil {
		t.Fatalf("expected missing network error")
	}
	network := &fakeNetwork{}
	if _, err := NewSystem(Config{}, network, nil); err == nil {
		t.Fatalf("expected missing storage error")
	}
}

func TestSaveProviderValidatesProvider(t *testing.T) {
	system := newTestProviderSystem(t, &fakeNetwork{}, newFakeProviderStorage())
	err := system.SaveProvider(context.Background(), types.Provider{ID: "bad", Name: "Bad", ConnectionMode: types.ProviderConnectionModeAPI, BaseURL: "https://example.com", Key: "key", Protocol: "bad"})
	assertAppErrorCode(t, err, "provider.unsupported_protocol")
}

func TestRefreshModelsUsesNetworkSystemAndSavesModels(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testOpenAIProvider()
	provider.BaseURL = "https://api.example.test/v1/"
	storage.providers[provider.ID] = provider
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"data":[{"id":"gpt-4.1"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	models, err := system.RefreshModels(context.Background(), provider.ID)
	if err != nil {
		t.Fatalf("RefreshModels() error = %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-4.1" {
		t.Fatalf("models = %#v", models)
	}
	if network.lastRequest.URL != "https://api.example.test/v1/models" {
		t.Fatalf("url = %s", network.lastRequest.URL)
	}
	if network.lastRequest.Headers["Authorization"] != "Bearer secret" {
		t.Fatalf("authorization header = %#v", network.lastRequest.Headers)
	}
	if storage.providers[provider.ID].Models[0].ID != "gpt-4.1" {
		t.Fatalf("saved provider = %#v", storage.providers[provider.ID])
	}
}

func TestRefreshModelsUsesConfiguredTimeout(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.modelRequestConfig = types.ModelRequestConfig{ListModelsTimeoutMs: 45_000, CompletionTimeoutMs: types.ModelRequestCompletionTimeoutDefaultMs, StreamIdleTimeoutMs: types.ModelRequestStreamIdleTimeoutDefaultMs}
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"data":[{"id":"gpt-4.1"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.RefreshModels(context.Background(), "openai-main")
	if err != nil {
		t.Fatalf("RefreshModels() error = %v", err)
	}
	if network.lastRequest.Timeout != 45*time.Second {
		t.Fatalf("timeout = %s", network.lastRequest.Timeout)
	}
}

func TestResolveModelFailsWhenModelMissing(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	system := newTestProviderSystem(t, &fakeNetwork{}, storage)
	_, _, err := system.ResolveModel(context.Background(), types.ModelCoordinate{ProviderID: "openai-main", ModelID: "missing"})
	assertAppErrorCode(t, err, "provider.model_not_found")
}

func TestResolveModelMapsRegisteredModelToSourceModel(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testOpenAIProvider()
	provider.RegisteredModels = []types.ProviderRegisteredModel{{ID: "fast", SourceModelID: "gpt-4.1"}}
	storage.providers["openai-main"] = provider
	system := newTestProviderSystem(t, &fakeNetwork{}, storage)

	_, model, err := system.ResolveModel(context.Background(), types.ModelCoordinate{ProviderID: "openai-main", ModelID: "fast"})
	if err != nil {
		t.Fatalf("ResolveModel() error = %v", err)
	}
	// 注册模型退役展示名后，解析出的模型名就是上游真名。
	if model.ID != "gpt-4.1" || model.Name != "gpt-4.1" {
		t.Fatalf("model = %#v", model)
	}
}

func TestResolveModelCarriesRegisteredReasoningProfile(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testOpenAIProvider()
	provider.RegisteredModels = []types.ProviderRegisteredModel{{ID: "thinking", SourceModelID: "gpt-4.1", SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortHigh}}
	storage.providers["openai-main"] = provider
	system := newTestProviderSystem(t, &fakeNetwork{}, storage)

	_, model, err := system.ResolveModel(context.Background(), types.ModelCoordinate{ProviderID: "openai-main", ModelID: "thinking"})
	if err != nil {
		t.Fatalf("ResolveModel() error = %v", err)
	}
	if !model.SupportsReasoning || model.DefaultReasoningEffort != types.ReasoningEffortHigh {
		t.Fatalf("model reasoning profile = %#v", model)
	}
}

func TestResolveModelGroupUsesRegisteredMemberModel(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	storage.modelGroups = []types.ModelGroup{{ID: "main-group", Name: "Main Group", Models: []types.ModelGroupModel{{ID: "balanced", Strategy: types.RotationStrategySequential, Members: []types.ModelGroupMember{{ProviderID: "openai-main", ModelID: "gpt-4.1", Weight: 1}}}}}}
	system := newTestProviderSystem(t, &fakeNetwork{}, storage)

	provider, model, err := system.ResolveModel(context.Background(), types.ModelCoordinate{Kind: "model_group", GroupID: "main-group", ModelID: "balanced"})
	if err != nil {
		t.Fatalf("ResolveModel() error = %v", err)
	}
	if provider.ID != "openai-main" || model.ID != "gpt-4.1" {
		t.Fatalf("provider = %#v model = %#v", provider, model)
	}
}

func TestResolveModelGroupOverridesReasoningProfile(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testOpenAIProvider()
	provider.RegisteredModels = []types.ProviderRegisteredModel{{ID: "gpt-4.1", SourceModelID: "gpt-4.1", SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortLow}}
	storage.providers["openai-main"] = provider
	storage.modelGroups = []types.ModelGroup{{ID: "main-group", Name: "Main Group", Models: []types.ModelGroupModel{{ID: "balanced", Strategy: types.RotationStrategySequential, SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortXHigh, Members: []types.ModelGroupMember{{ProviderID: "openai-main", ModelID: "gpt-4.1", Weight: 1}}}}}}
	system := newTestProviderSystem(t, &fakeNetwork{}, storage)

	_, model, err := system.ResolveModel(context.Background(), types.ModelCoordinate{Kind: "model_group", GroupID: "main-group", ModelID: "balanced"})
	if err != nil {
		t.Fatalf("ResolveModel() error = %v", err)
	}
	if !model.SupportsReasoning || model.DefaultReasoningEffort != types.ReasoningEffortXHigh {
		t.Fatalf("model group reasoning profile = %#v", model)
	}
}

func TestCompleteOpenAIWritesToolsIntoRequest(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"hello","tool_calls":[{"id":"call-1","function":{"name":"file-reader","arguments":"{\"path\":\"README.md\"}"}}]}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate:  types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages:    []types.PromptMessage{{Role: "user", Content: "hi"}},
		Temperature: float64Ptr(0.7),
		Tools:       []types.ToolDefinition{{Name: "file-reader", Description: "Read file", InputSchema: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Content != "hello" || len(response.ToolIntents) != 1 || response.ToolIntents[0].ToolName != "file-reader" {
		t.Fatalf("response = %#v", response)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	if _, ok := body["tools"]; !ok {
		t.Fatalf("request body missing tools: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteOpenAIKeepsUnparseableToolArgumentsAsIntentError(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"hello","tool_calls":[{"id":"call-1","function":{"name":"file-reader","arguments":"{not json"}}]}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if len(response.ToolIntents) != 1 || response.ToolIntents[0].ToolName != "file-reader" {
		t.Fatalf("tool intents = %#v", response.ToolIntents)
	}
	if strings.TrimSpace(response.ToolIntents[0].ArgumentError) == "" || response.ToolIntents[0].Arguments != nil {
		t.Fatalf("tool intent = %#v", response.ToolIntents[0])
	}
}

func TestCompleteOpenAIUsesReasoningEffortAndOmitsTemperature(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testOpenAIProvider()
	provider.RegisteredModels[0].SupportsReasoning = true
	provider.RegisteredModels[0].DefaultReasoningEffort = types.ReasoningEffortXHigh
	storage.providers["openai-main"] = provider
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}, Temperature: float64Ptr(0.7)})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	if body["reasoning_effort"] != "xhigh" {
		t.Fatalf("reasoning_effort = %#v body=%s", body["reasoning_effort"], string(network.lastRequest.Body))
	}
	if _, ok := body["temperature"]; ok {
		t.Fatalf("temperature should be omitted when reasoning is enabled: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteOpenAISendsTemperatureWhenProvided(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}, Temperature: float64Ptr(0.2)})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	if body["temperature"] != 0.2 {
		t.Fatalf("temperature = %#v body=%s", body["temperature"], string(network.lastRequest.Body))
	}
}

func TestCompleteOpenAIParsesReasoningText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done","reasoning_content":"先分析上下文"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Content != "done" || response.Reasoning != "先分析上下文" {
		t.Fatalf("response = %#v", response)
	}
}

func TestCompleteOpenAIParsesEncryptedReasoningDataWithoutText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done","reasoning":{"encrypted_content":"ciphertext"}}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Content != "done" {
		t.Fatalf("content = %q", response.Content)
	}
	if response.Reasoning != "" {
		t.Fatalf("reasoning text should be empty: %q", response.Reasoning)
	}
	if response.ReasoningData != "ciphertext" {
		t.Fatalf("reasoningData = %q", response.ReasoningData)
	}
	if response.ReasoningSource != "op" {
		t.Fatalf("reasoningSource = %q", response.ReasoningSource)
	}
}

func TestCompleteAnthropicUsesReasoningEffortAndOmitsTemperature(t *testing.T) {
	storage := newFakeProviderStorage()
	provider := testAnthropicProvider()
	provider.RegisteredModels[0].SupportsReasoning = true
	storage.providers["anthropic-main"] = provider
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}, Temperature: float64Ptr(0.2), ReasoningEffort: types.ReasoningEffortHigh})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	thinking, ok := body["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(3072) {
		t.Fatalf("thinking = %#v body=%s", body["thinking"], string(network.lastRequest.Body))
	}
	if _, ok := body["temperature"]; ok {
		t.Fatalf("temperature should be omitted when reasoning is enabled: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteAnthropicParsesThinkingText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"thinking","thinking":"先看问题结构"},{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Content != "done" || response.Reasoning != "先看问题结构" {
		t.Fatalf("response = %#v", response)
	}
}

func TestCompleteAnthropicParsesThinkingSignatureAndData(t *testing.T) {
	// 思考记录必须携带签名和加密数据字段，用于多轮上下文连续
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"thinking","thinking":"先看结构","signature":"EosnCkYICxIMMb3LzNrMu","data":"encrypted_payload"},{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Reasoning != "先看结构" {
		t.Fatalf("reasoning = %q", response.Reasoning)
	}
	if response.ReasoningSignature != "EosnCkYICxIMMb3LzNrMu" {
		t.Fatalf("reasoningSignature = %q", response.ReasoningSignature)
	}
	if response.ReasoningData != "encrypted_payload" {
		t.Fatalf("reasoningData = %q", response.ReasoningData)
	}
	if response.ReasoningSource != "an" {
		t.Fatalf("reasoningSource = %q", response.ReasoningSource)
	}
}

func TestCompleteAnthropicPreservesReasoningSourceWithoutVisibleThinkingText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"thinking","thinking":"","signature":"sig-only","data":"cipher-only"},{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Reasoning != "" {
		t.Fatalf("reasoning = %q", response.Reasoning)
	}
	if response.ReasoningSignature != "sig-only" {
		t.Fatalf("reasoningSignature = %q", response.ReasoningSignature)
	}
	if response.ReasoningData != "cipher-only" {
		t.Fatalf("reasoningData = %q", response.ReasoningData)
	}
	if response.ReasoningSource != "an" {
		t.Fatalf("reasoningSource = %q", response.ReasoningSource)
	}
}

func TestCompleteOpenAISendsReasoningWithEncryptedData(t *testing.T) {
	// OpenAI 历史消息中，加密数据走 reasoning.encrypted_content 结构
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{
				{Type: "reasoning", Text: "先分析", Source: "op", Signature: "sig1", Data: "encrypted"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	bodyStr := string(network.lastRequest.Body)
	// reasoning_content 字段传递文本内容
	if !strings.Contains(bodyStr, `"reasoning_content":"先分析"`) {
		t.Fatalf("reasoning_content missing: %s", bodyStr)
	}
	// 加密数据走 reasoning.encrypted_content
	if !strings.Contains(bodyStr, `"reasoning"`) || !strings.Contains(bodyStr, `encrypted_content`) {
		t.Fatalf("encrypted reasoning data missing: %s", bodyStr)
	}
}

func TestCompleteOpenAIDropsAnthropicSourceReasoning(t *testing.T) {
	// 按协议隔离：Anthropic 来源（"an"）的思维链明文与载体都不进 OpenAI 请求。
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{{
				Type:      "reasoning",
				Text:      "可见思考文字",
				Source:    "an",
				Signature: "anthropic-signature",
				Data:      "anthropic-data",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	bodyStr := string(network.lastRequest.Body)
	if strings.Contains(bodyStr, "可见思考文字") {
		t.Fatalf("cross-provider reasoning text leaked into OpenAI request: %s", bodyStr)
	}
	if strings.Contains(bodyStr, "anthropic-data") || strings.Contains(bodyStr, "anthropic-signature") {
		t.Fatalf("cross-provider carrier leaked into OpenAI request: %s", bodyStr)
	}
	if strings.Contains(bodyStr, `reasoning_content`) {
		t.Fatalf("no op-source reasoning should be sent: %s", bodyStr)
	}
	if strings.Contains(bodyStr, `encrypted_content`) {
		t.Fatalf("cross-provider encrypted carrier should not be injected into OpenAI request: %s", bodyStr)
	}
}

func TestCompleteAnthropicSendsThinkingBlockWithSignature(t *testing.T) {
	// Anthropic 历史消息中，thinking 块必须携带 signature 字段
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{
				{Type: "reasoning", Text: "先判断", Source: "an", Signature: "EosnCkYICxIM", Data: "encrypted"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	bodyStr := string(network.lastRequest.Body)
	// thinking 块必须在请求中出现
	if !strings.Contains(bodyStr, `"type":"thinking"`) {
		t.Fatalf("thinking block missing: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"signature":"EosnCkYICxIM"`) {
		t.Fatalf("signature missing from thinking block: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"data":"encrypted"`) {
		t.Fatalf("data missing from thinking block: %s", bodyStr)
	}
}

func TestCompleteAnthropicDropsOpenAISourceReasoning(t *testing.T) {
	// 对称守卫：OpenAI 来源（"op"）的思维链明文与加密体都不进 Anthropic 请求，
	// 也不能因为别家的明文而伪造出一个没有来源依据的 thinking 块。
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{{
				Type:   "reasoning",
				Text:   "可见思考文字",
				Source: "op",
				Data:   "openai-encrypted",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	bodyStr := string(network.lastRequest.Body)
	if strings.Contains(bodyStr, "openai-encrypted") {
		t.Fatalf("cross-provider carrier leaked into Anthropic request: %s", bodyStr)
	}
	if strings.Contains(bodyStr, "可见思考文字") {
		t.Fatalf("cross-provider reasoning text leaked into Anthropic request: %s", bodyStr)
	}
	if strings.Contains(bodyStr, `"type":"thinking"`) {
		t.Fatalf("no an-source reasoning should mean no thinking block: %s", bodyStr)
	}
}

func TestCompleteAnthropicUsesThinkingBlockWhenAssistantContentEmpty(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "",
			Parts: []types.MessagePart{
				{Type: "reasoning", Text: "仅有思考", Source: "an", Signature: "sig-only"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	assistant := messages[0].(map[string]any)
	blocks, ok := assistant["content"].([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("assistant content = %#v body=%s", assistant["content"], string(network.lastRequest.Body))
	}
	thinking := blocks[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "仅有思考" || thinking["signature"] != "sig-only" {
		t.Fatalf("thinking block = %#v", thinking)
	}
}

func TestCompleteUsesConfiguredTimeout(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.modelRequestConfig = types.ModelRequestConfig{ListModelsTimeoutMs: types.ModelRequestListModelsTimeoutDefaultMs, CompletionTimeoutMs: 180_000, StreamIdleTimeoutMs: types.ModelRequestStreamIdleTimeoutDefaultMs}
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if network.lastRequest.Timeout != 180*time.Second {
		t.Fatalf("timeout = %s", network.lastRequest.Timeout)
	}
}

func TestModelToolDescriptionPrefersPromptDescription(t *testing.T) {
	tool := types.ToolDefinition{Description: "Short description", PromptDescription: "Detailed prompt usage", PromptDescriptionOverride: "User prompt usage"}
	if got := modelToolDescription(tool); got != "User prompt usage" {
		t.Fatalf("description = %q", got)
	}
	tool.PromptDescriptionOverride = ""
	if got := modelToolDescription(tool); got != "Detailed prompt usage" {
		t.Fatalf("prompt description = %q", got)
	}
	tool.PromptDescription = ""
	if got := modelToolDescription(tool); got != "Short description" {
		t.Fatalf("fallback description = %q", got)
	}
}

func TestCompleteOpenAISendsStructuredToolHistory(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages:   []types.PromptMessage{{Role: "assistant", Content: "checking", Parts: []types.MessagePart{{Type: "text", Text: "checking"}, {Type: "tool", CallID: "call-1", ToolName: "shell_command", Input: map[string]any{"command": "pwd"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}}}}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %#v body=%s", messages, string(network.lastRequest.Body))
	}
	assistant := messages[0].(map[string]any)
	if _, ok := assistant["tool_calls"]; !ok {
		t.Fatalf("assistant missing tool_calls: %#v", assistant)
	}
	toolMessage := messages[1].(map[string]any)
	if toolMessage["role"] != "tool" || toolMessage["tool_call_id"] != "call-1" {
		t.Fatalf("tool message = %#v", toolMessage)
	}
}

// TestCompleteOpenAICarriesToolImagesInFollowupUserMessage 钉住 OpenAI 系搬运：
// 工具产物图不出现在助手消息上，而是跟在工具结果之后的一条用户消息里，
// 每张图前带锚点文字。
func TestCompleteOpenAICarriesToolImagesInFollowupUserMessage(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)
	imageDataURL := "data:image/png;base64,iVBORw0KGgo="

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "画好了",
			Parts:   []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "ai-image", Input: map[string]any{"prompt": "猫"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "图片已生成"}}},
			ToolImages: []types.PromptToolImage{
				{CallID: "call-1", AttachmentID: "att-9", DataURL: imageDataURL},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("messages = %#v body=%s", messages, string(network.lastRequest.Body))
	}
	assistant := messages[0].(map[string]any)
	if _, ok := assistant["content"].([]any); ok {
		t.Fatalf("assistant content must not carry images: %#v", assistant)
	}
	toolMessage := messages[1].(map[string]any)
	if toolMessage["role"] != "tool" {
		t.Fatalf("second message must be the tool result: %#v", toolMessage)
	}
	followup := messages[2].(map[string]any)
	if followup["role"] != "user" {
		t.Fatalf("third message must be the followup user message: %#v", followup)
	}
	items := followup["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("followup content = %#v", items)
	}
	anchor := items[0].(map[string]any)
	if anchor["type"] != "text" || !strings.Contains(anchor["text"].(string), "ai-image") || !strings.Contains(anchor["text"].(string), "call-1") || !strings.Contains(anchor["text"].(string), "att-9") {
		t.Fatalf("anchor text = %#v", anchor)
	}
	image := items[1].(map[string]any)
	if image["type"] != "image_url" {
		t.Fatalf("image item = %#v", image)
	}
	if url := image["image_url"].(map[string]any)["url"]; url != imageDataURL {
		t.Fatalf("image url = %#v", url)
	}
}

// TestCompleteOpenAIRendersImagePlaceholderAsText 钉住占位渲染：
// 超出图片预算的图片不发图片本体，只发锚点文字与占位文字。
func TestCompleteOpenAIRendersImagePlaceholderAsText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "画好了",
			Parts:   []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "ai-image", Input: map[string]any{"prompt": "猫"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "图片已生成"}}},
			ToolImages: []types.PromptToolImage{
				{CallID: "call-1", AttachmentID: "att-9", Placeholder: "此图片超出此会话的图片预算上限，图片 ID：att-9"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	followup := messages[2].(map[string]any)
	items := followup["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("followup content = %#v", items)
	}
	placeholder := items[1].(map[string]any)
	if placeholder["type"] != "text" || !strings.Contains(placeholder["text"].(string), "att-9") {
		t.Fatalf("placeholder item = %#v", placeholder)
	}
	if strings.Contains(string(network.lastRequest.Body), "image_url") {
		t.Fatalf("placeholder image must not be sent as image: %s", string(network.lastRequest.Body))
	}
}

// TestCompleteOpenAIRendersUserImagePlaceholderAsText 钉住用户消息通道的
// 占位渲染：超出预算的用户图片同样只发占位文字。
func TestCompleteOpenAIRendersUserImagePlaceholderAsText(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "user",
			Content: "看这个",
			Images:  []types.PromptImage{{AttachmentID: "att-old", Placeholder: "此图片超出此会话的图片预算上限，图片 ID：att-old"}},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	user := messages[0].(map[string]any)
	items := user["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("user content = %#v", items)
	}
	if placeholder := items[1].(map[string]any); placeholder["type"] != "text" || !strings.Contains(placeholder["text"].(string), "att-old") {
		t.Fatalf("placeholder item = %#v", placeholder)
	}
	if strings.Contains(string(network.lastRequest.Body), "image_url") {
		t.Fatalf("placeholder image must not be sent as image: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteOpenAIUsesReasoningContentField(t *testing.T) {
	// 思考记录必须走 reasoning_content 字段（协议专用），不得混入正文 content
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{
				{Type: "reasoning", Text: "先分析上下文再组织答案", Source: "op"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages = %#v", messages)
	}
	assistant := messages[0].(map[string]any)
	if assistant["role"] != "assistant" || assistant["content"] != "正式回答" {
		t.Fatalf("assistant = %#v body=%s", assistant, string(network.lastRequest.Body))
	}
	// 思考记录必须在专用字段，不在正文
	rc, ok := assistant["reasoning_content"]
	if !ok || rc.(string) != "先分析上下文再组织答案" {
		t.Fatalf("reasoning_content missing or wrong: %#v", assistant)
	}
	// 正文不能混入思考内容
	if strings.Contains(assistant["content"].(string), "先分析上下文") {
		t.Fatalf("reasoning leaked into content: %#v", assistant)
	}
}

func TestCompletePreservesUpstreamErrorDetails(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 400, Headers: map[string][]string{"X-Request-Id": {"req-1"}}, Body: []byte(`{"error":{"message":"upstream says no","type":"invalid_request_error"}}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("error %v is not AppError", err)
	}
	if appErr.Code != "provider.service_failed" || appErr.Message != "upstream says no" {
		t.Fatalf("app error = %#v", appErr)
	}
	details, ok := appErr.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %#v", appErr.Details)
	}
	if details["statusCode"] != 400 || details["body"] != `{"error":{"message":"upstream says no","type":"invalid_request_error"}}` {
		t.Fatalf("details = %#v", details)
	}
}

func TestCompleteOpenAIRejectsToolHistoryWithoutResult(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	system := newTestProviderSystem(t, &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "assistant", Parts: []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "shell_command", Input: map[string]any{"command": "pwd"}}}}}})
	assertAppErrorCode(t, err, "provider.invalid_request")
}

func TestCompleteOpenAIHistoryIgnoresDisplayHiding(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"done"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages:   []types.PromptMessage{{Role: "assistant", Content: "checking", Parts: []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "shell_command", Input: map[string]any{"command": "pwd"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}, Display: map[string]any{"hideResult": true}}}}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if !strings.Contains(string(network.lastRequest.Body), "tool_calls") || !strings.Contains(string(network.lastRequest.Body), "tool_call_id") {
		t.Fatalf("display hiding changed tool history: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteAnthropicSeparatesSystemPrompt(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"hello"},{"type":"tool_use","id":"toolu-1","name":"search","input":{"query":"eucli"}}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{
			{Role: "system", Content: "You are helpful"},
			{Role: "user", Content: "hi"},
		},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Content != "hello" || len(response.ToolIntents) != 1 || response.ToolIntents[0].ToolName != "search" {
		t.Fatalf("response = %#v", response)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	systemBlocks, ok := body["system"].([]any)
	if !ok || len(systemBlocks) != 1 {
		t.Fatalf("system = %#v", body["system"])
	}
	systemBlock := systemBlocks[0].(map[string]any)
	if systemBlock["type"] != "text" || systemBlock["text"] != "You are helpful" {
		t.Fatalf("system block = %#v", systemBlock)
	}
	if cacheControl, ok := systemBlock["cache_control"].(map[string]any); !ok || cacheControl["type"] != "ephemeral" {
		t.Fatalf("system cache_control = %#v", systemBlock["cache_control"])
	}
	messages := body["messages"].([]any)
	if len(messages) != 1 || !strings.Contains(string(network.lastRequest.Body), `"role":"user"`) {
		t.Fatalf("messages = %#v body=%s", messages, string(network.lastRequest.Body))
	}
}

func TestCompleteAnthropicSendsStructuredToolHistory(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages:   []types.PromptMessage{{Role: "assistant", Content: "checking", Parts: []types.MessagePart{{Type: "tool", CallID: "toolu-1", ToolName: "shell_command", Input: map[string]any{"command": "pwd"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}}}}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %#v body=%s", messages, string(network.lastRequest.Body))
	}
	assistant := messages[0].(map[string]any)
	if assistant["role"] != "assistant" || !strings.Contains(string(network.lastRequest.Body), `"type":"tool_use"`) {
		t.Fatalf("assistant message = %#v body=%s", assistant, string(network.lastRequest.Body))
	}
	toolResult := messages[1].(map[string]any)
	if toolResult["role"] != "user" || !strings.Contains(string(network.lastRequest.Body), `"type":"tool_result"`) {
		t.Fatalf("tool result message = %#v body=%s", toolResult, string(network.lastRequest.Body))
	}
}

// TestCompleteAnthropicCarriesToolImagesInsideToolResult 钉住 Anthropic 系搬运：
// 工具产物图并进对应 tool_result 块，锚点文字同款；不再被静默丢弃。
func TestCompleteAnthropicCarriesToolImagesInsideToolResult(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)
	imageDataURL := "data:image/png;base64,iVBORw0KGgo="

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "画好了",
			Parts:   []types.MessagePart{{Type: "tool", CallID: "toolu-1", ToolName: "ai-image", Input: map[string]any{"prompt": "猫"}, Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "图片已生成"}}},
			ToolImages: []types.PromptToolImage{
				{CallID: "toolu-1", AttachmentID: "att-9", DataURL: imageDataURL},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %#v body=%s", messages, string(network.lastRequest.Body))
	}
	toolResult := messages[1].(map[string]any)
	blocks := toolResult["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("tool result blocks = %#v", blocks)
	}
	block := blocks[0].(map[string]any)
	if block["type"] != "tool_result" || block["tool_use_id"] != "toolu-1" {
		t.Fatalf("tool result block = %#v", block)
	}
	content := block["content"].([]any)
	if len(content) != 3 {
		t.Fatalf("tool result content = %#v", content)
	}
	anchor := content[1].(map[string]any)
	if anchor["type"] != "text" || !strings.Contains(anchor["text"].(string), "ai-image") || !strings.Contains(anchor["text"].(string), "toolu-1") || !strings.Contains(anchor["text"].(string), "att-9") {
		t.Fatalf("anchor block = %#v", anchor)
	}
	image := content[2].(map[string]any)
	if image["type"] != "image" {
		t.Fatalf("image block = %#v", image)
	}
	source := image["source"].(map[string]any)
	if source["type"] != "base64" || source["media_type"] != "image/png" || source["data"] != "iVBORw0KGgo=" {
		t.Fatalf("image source = %#v", source)
	}
}

func TestCompleteAnthropicUsesThinkingBlock(t *testing.T) {
	// 思考记录必须走 thinking content block（协议专用），不得混入正文字符串
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages: []types.PromptMessage{{
			Role:    "assistant",
			Content: "正式回答",
			Parts: []types.MessagePart{
				{Type: "reasoning", Text: "先判断范围再给方案", Source: "an"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	messages := body["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages = %#v", messages)
	}
	assistant := messages[0].(map[string]any)
	if assistant["role"] != "assistant" {
		t.Fatalf("assistant = %#v body=%s", assistant, string(network.lastRequest.Body))
	}
	content := assistant["content"]
	blocks, ok := content.([]any)
	if !ok {
		t.Fatalf("anthropic content should be []any, got %#v", content)
	}
	// 第一个块必须是 thinking 块
	hasThinking := false
	hasText := false
	for _, b := range blocks {
		bmap := b.(map[string]any)
		if bmap["type"] == "thinking" && bmap["thinking"] == "先判断范围再给方案" {
			hasThinking = true
		}
		if bmap["type"] == "text" && bmap["text"] == "正式回答" {
			hasText = true
		}
	}
	if !hasThinking {
		t.Fatalf("thinking block missing: %s", string(network.lastRequest.Body))
	}
	if !hasText {
		t.Fatalf("text block missing: %s", string(network.lastRequest.Body))
	}
}

func TestCompleteAnthropicRejectsToolHistoryWithoutResult(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	system := newTestProviderSystem(t, &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}]}`)}}, storage)

	_, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "assistant", Parts: []types.MessagePart{{Type: "tool", CallID: "toolu-1", ToolName: "shell_command", Input: map[string]any{"command": "pwd"}}}}}})
	assertAppErrorCode(t, err, "provider.invalid_request")
}

func TestCompleteStreamOpenAIEmitsDeltasAndAssemblesResponse(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"id":"chatcmpl-stream","choices":[{"delta":{"reasoning_content":"先分析问题"}}]}

data: {"id":"chatcmpl-stream","choices":[{"delta":{"content":"he"}}]}

data: {"id":"chatcmpl-stream","choices":[{"delta":{"content":"llo"}}]}

data: {"id":"chatcmpl-stream","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"file-reader","arguments":"{\"path\":"}}]}}]}

data: {"id":"chatcmpl-stream","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"README.md\"}"}}]}}]}

data: [DONE]

`)}}
	system := newTestProviderSystem(t, network, storage)

	events := []string{}
	reasoningEvents := []string{}
	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}, Tools: []types.ToolDefinition{{Name: "file-reader", Description: "Read file", InputSchema: map[string]any{"type": "object"}}}}, func(event types.ModelStreamEvent) error {
		if event.Type == types.ModelStreamEventContentDelta {
			events = append(events, event.Content)
		}
		if event.Type == types.ModelStreamEventReasoningDelta {
			reasoningEvents = append(reasoningEvents, event.Reasoning)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.ID != "chatcmpl-stream" || response.Content != "hello" || response.Reasoning != "先分析问题" {
		t.Fatalf("response = %#v", response)
	}
	if len(events) != 2 || events[0] != "he" || events[1] != "hello" {
		t.Fatalf("events = %#v", events)
	}
	if len(reasoningEvents) != 1 || reasoningEvents[0] != "先分析问题" {
		t.Fatalf("reasoning events = %#v", reasoningEvents)
	}
	if len(response.ToolIntents) != 1 || response.ToolIntents[0].ToolName != "file-reader" || response.ToolIntents[0].Arguments["path"] != "README.md" {
		t.Fatalf("tool intents = %#v", response.ToolIntents)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	if body["stream"] != true {
		t.Fatalf("stream flag = %#v body=%s", body["stream"], string(network.lastRequest.Body))
	}
}

func TestCompleteStreamOpenAIKeepsUnparseableToolArgumentsAsIntentError(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"id":"chatcmpl-stream","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"file-reader","arguments":"{not json"}}]}}]}

data: [DONE]

`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if len(response.ToolIntents) != 1 || response.ToolIntents[0].ToolName != "file-reader" {
		t.Fatalf("tool intents = %#v", response.ToolIntents)
	}
	if strings.TrimSpace(response.ToolIntents[0].ArgumentError) == "" || response.ToolIntents[0].Arguments != nil {
		t.Fatalf("tool intent = %#v", response.ToolIntents[0])
	}
}

func TestCompleteStreamAnthropicCarriesSignatureOnlyReasoningState(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"type":"message_start","message":{"id":"msg-stream"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-final"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"done"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null}}

data: {"type":"message_stop"}

`)}}
	system := newTestProviderSystem(t, network, storage)

	reasoningStates := []types.ModelStreamEvent{}
	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, func(event types.ModelStreamEvent) error {
		if event.Type == types.ModelStreamEventReasoningDelta {
			reasoningStates = append(reasoningStates, event)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.ReasoningSignature != "sig-final" {
		t.Fatalf("response reasoning signature = %q", response.ReasoningSignature)
	}
	if len(reasoningStates) == 0 {
		t.Fatalf("reasoning states = %#v", reasoningStates)
	}
	if reasoningStates[len(reasoningStates)-1].ReasoningSignature != "sig-final" {
		t.Fatalf("last reasoning state = %#v", reasoningStates[len(reasoningStates)-1])
	}
}

func TestCompleteStreamUsesConfiguredIdleTimeout(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.modelRequestConfig = types.ModelRequestConfig{ListModelsTimeoutMs: types.ModelRequestListModelsTimeoutDefaultMs, CompletionTimeoutMs: types.ModelRequestCompletionTimeoutDefaultMs, StreamIdleTimeoutMs: 90_000}
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte("data: {\"id\":\"chatcmpl-stream\",\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\ndata: [DONE]\n\n")}}
	system := newTestProviderSystem(t, network, storage)

	_, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if network.lastRequest.Timeout != 90*time.Second {
		t.Fatalf("timeout = %s", network.lastRequest.Timeout)
	}
}

func TestSaveModelRequestConfigRejectsOutOfRangeTimeout(t *testing.T) {
	system := newTestProviderSystem(t, &fakeNetwork{}, newFakeProviderStorage())
	_, err := system.SaveModelRequestConfig(context.Background(), types.ModelRequestConfig{ListModelsTimeoutMs: 1, CompletionTimeoutMs: types.ModelRequestCompletionTimeoutDefaultMs, StreamIdleTimeoutMs: types.ModelRequestStreamIdleTimeoutDefaultMs})
	assertAppErrorCode(t, err, "provider.invalid_request")
}

func TestCompleteStreamAnthropicEmitsDeltas(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"type":"message_start","message":{"id":"msg-stream"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先看上下文"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"he"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"llo"}}

`)}}
	system := newTestProviderSystem(t, network, storage)

	events := []string{}
	reasoningEvents := []string{}
	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, func(event types.ModelStreamEvent) error {
		if event.Type == types.ModelStreamEventContentDelta {
			events = append(events, event.Content)
		}
		if event.Type == types.ModelStreamEventReasoningDelta {
			reasoningEvents = append(reasoningEvents, event.Reasoning)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.ID != "msg-stream" || response.Content != "hello" || response.Reasoning != "先看上下文" {
		t.Fatalf("response = %#v", response)
	}
	if len(events) != 2 || events[0] != "he" || events[1] != "hello" {
		t.Fatalf("events = %#v", events)
	}
	if len(reasoningEvents) != 1 || reasoningEvents[0] != "先看上下文" {
		t.Fatalf("reasoning events = %#v", reasoningEvents)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	if body["stream"] != true {
		t.Fatalf("stream flag = %#v body=%s", body["stream"], string(network.lastRequest.Body))
	}
}

func newTestProviderSystem(t *testing.T, network NetworkSystem, storage StorageSystem) System {
	t.Helper()
	system, err := NewSystem(Config{RequestTimeout: time.Second}, network, storage)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	return system
}

func testOpenAIProvider() types.Provider {
	return types.Provider{
		ID:             "openai-main",
		Name:           "OpenAI",
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        "https://api.example.test/v1",
		Key:            "secret",
		Protocol:       types.ProviderProtocolOpenAI,
		Models:         []types.ModelInfo{{ID: "gpt-4.1", Name: "gpt-4.1"}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:            "gpt-4.1",
			SourceModelID: "gpt-4.1",
		}},
	}
}

func testAnthropicProvider() types.Provider {
	return types.Provider{
		ID:             "anthropic-main",
		Name:           "Anthropic",
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        "https://api.anthropic.test/v1",
		Key:            "secret",
		Protocol:       types.ProviderProtocolAnthropicLegacy,
		Models:         []types.ModelInfo{{ID: "claude-3-5-sonnet", Name: "claude-3-5-sonnet"}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:            "claude-3-5-sonnet",
			SourceModelID: "claude-3-5-sonnet",
		}},
	}
}

type fakeNetwork struct {
	lastRequest types.HTTPRequest
	response    types.HTTPResponse
	err         error
	// byHost 按请求 URL 的主机名分流响应，命中时优先于 response/err；
	// 用于让不同供应商成员各自返回不同结果。
	byHost map[string]fakeNetworkReply
	// calls 按顺序记录所有出站请求，便于断言打了几次、打到了谁。
	calls []types.HTTPRequest
}

func (f *fakeNetwork) Do(ctx context.Context, req types.HTTPRequest) (types.HTTPResponse, error) {
	reply := f.record(req)
	if reply.err != nil {
		return types.HTTPResponse{}, reply.err
	}
	return reply.response, nil
}

func (f *fakeNetwork) DoStream(ctx context.Context, req types.HTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	reply := f.record(req)
	if reply.err != nil {
		return types.HTTPResponse{}, reply.err
	}
	chunks := reply.streamChunks
	if len(chunks) == 0 && len(reply.response.Body) > 0 {
		chunks = []string{string(reply.response.Body)}
	}
	for _, chunk := range chunks {
		if onChunk == nil {
			continue
		}
		if err := onChunk(types.HTTPStreamChunk{Data: []byte(chunk)}); err != nil {
			return types.HTTPResponse{}, err
		}
	}
	if reply.streamErr != nil {
		return types.HTTPResponse{}, reply.streamErr
	}
	return reply.response, nil
}

// record 记下这次请求并给出它该拿到的响应。
func (f *fakeNetwork) record(req types.HTTPRequest) fakeNetworkReply {
	f.lastRequest = req
	f.calls = append(f.calls, req)
	if reply, ok := f.byHost[hostOfURL(req.URL)]; ok {
		return reply
	}
	return fakeNetworkReply{response: f.response, err: f.err}
}

// fakeNetworkReply 是某个主机名下的一次响应安排。
type fakeNetworkReply struct {
	response types.HTTPResponse
	err      error
	// streamChunks 是流式请求依次回放的块；为空时回放 response.Body。
	streamChunks []string
	// streamErr 在回放完所有块之后交出的错误，用来模拟"已经吐了内容再断"。
	streamErr error
}

func hostOfURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

type fakeProviderStorage struct {
	providers          map[string]types.Provider
	modelGroups        []types.ModelGroup
	modelRequestConfig types.ModelRequestConfig
}

func newFakeProviderStorage() *fakeProviderStorage {
	return &fakeProviderStorage{providers: map[string]types.Provider{}}
}

func (f *fakeProviderStorage) SaveProvider(ctx context.Context, provider types.Provider) error {
	f.providers[provider.ID] = provider
	return nil
}

func (f *fakeProviderStorage) LoadProvider(ctx context.Context, providerID string) (types.Provider, error) {
	provider, ok := f.providers[providerID]
	if !ok {
		return types.Provider{}, errors.New("provider missing")
	}
	return provider, nil
}

func (f *fakeProviderStorage) ListProviders(ctx context.Context) ([]types.ProviderSummary, error) {
	summaries := make([]types.ProviderSummary, 0, len(f.providers))
	for _, provider := range f.providers {
		provider = normalizeProvider(provider)
		enabledKeyCount := 0
		for _, key := range provider.APIKeys {
			if key.Enabled {
				enabledKeyCount++
			}
		}
		summaries = append(summaries, types.ProviderSummary{ID: provider.ID, Name: provider.Name, Protocol: provider.Protocol, APIKeyCount: len(provider.APIKeys), EnabledAPIKeyCount: enabledKeyCount, RegisteredModelCount: len(provider.RegisteredModels), UpdatedAt: provider.UpdatedAt})
	}
	return summaries, nil
}

func (f *fakeProviderStorage) DeleteProvider(ctx context.Context, providerID string) error {
	delete(f.providers, providerID)
	return nil
}

func (f *fakeProviderStorage) ReorderProviders(ctx context.Context, providerIDs []string) error {
	return nil
}

func (f *fakeProviderStorage) LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error) {
	return f.modelRequestConfig, nil
}

func (f *fakeProviderStorage) SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error) {
	f.modelRequestConfig = config
	return f.modelRequestConfig, nil
}

func (f *fakeProviderStorage) LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error) {
	return f.modelGroups, nil
}

func (f *fakeProviderStorage) SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error) {
	f.modelGroups = groups
	return f.modelGroups, nil
}

func TestCompleteOpenAIParsesUsage(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Usage == nil || response.Usage.InputTokens == nil || *response.Usage.InputTokens != 11 || response.Usage.OutputTokens == nil || *response.Usage.OutputTokens != 7 || response.Usage.TotalTokens == nil || *response.Usage.TotalTokens != 18 {
		t.Fatalf("usage = %#v", response.Usage)
	}
	if response.CacheRate != nil {
		t.Fatalf("cache rate should be absent without upstream cache data: %#v", response.CacheRate)
	}
	assertContextTokens(t, response.ContextTokens, 11)
	assertContextTotalTokens(t, response.ContextTotalTokens, 18)
}

func TestCompleteOpenAIParsesCacheRate(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"chatcmpl-cache","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":100,"completion_tokens":7,"total_tokens":107,"prompt_tokens_details":{"cached_tokens":80}}}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	assertCacheRate(t, response.CacheRate, 0.8)
	assertContextTokens(t, response.ContextTokens, 100)
	assertContextTotalTokens(t, response.ContextTotalTokens, 107)
	if response.RequestModel == nil || response.RequestModel.ProviderID != "openai-main" || response.RequestModel.ModelID != "gpt-4.1" {
		t.Fatalf("request model = %#v", response.RequestModel)
	}
}

func TestCompleteStreamOpenAIRequestsUsageAndParsesIt(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"id":"chatcmpl-stream","choices":[{"delta":{"content":"hi"}}]}

data: {"id":"chatcmpl-stream","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}

data: [DONE]

`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.Usage == nil || response.Usage.InputTokens == nil || *response.Usage.InputTokens != 11 || response.Usage.OutputTokens == nil || *response.Usage.OutputTokens != 7 || response.Usage.TotalTokens == nil || *response.Usage.TotalTokens != 18 {
		t.Fatalf("usage = %#v", response.Usage)
	}
	if response.CacheRate != nil {
		t.Fatalf("cache rate should be absent without upstream cache data: %#v", response.CacheRate)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	options, _ := body["stream_options"].(map[string]any)
	if options == nil || options["include_usage"] != true {
		t.Fatalf("stream_options = %#v body=%s", body["stream_options"], string(network.lastRequest.Body))
	}
}

func TestCompleteStreamOpenAIParsesCacheRate(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"id":"chatcmpl-stream","choices":[{"delta":{"content":"hi"}}]}

data: {"id":"chatcmpl-stream","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":7,"total_tokens":107,"prompt_tokens_details":{"cached_tokens":80}}}

data: [DONE]

`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	assertCacheRate(t, response.CacheRate, 0.8)
	assertContextTokens(t, response.ContextTokens, 100)
	assertContextTotalTokens(t, response.ContextTotalTokens, 107)
}

func TestCompleteAnthropicParsesUsage(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-1","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":21,"output_tokens":9}}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if response.Usage == nil || response.Usage.InputTokens == nil || *response.Usage.InputTokens != 21 || response.Usage.OutputTokens == nil || *response.Usage.OutputTokens != 9 || response.Usage.TotalTokens != nil {
		t.Fatalf("usage = %#v", response.Usage)
	}
	if response.CacheRate != nil {
		t.Fatalf("cache rate should be absent without upstream cache data: %#v", response.CacheRate)
	}
	assertContextTokens(t, response.ContextTokens, 21)
	assertContextTotalTokens(t, response.ContextTotalTokens, 30)
}

func TestCompleteAnthropicParsesCacheRate(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-cache","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":20,"output_tokens":9,"cache_creation_input_tokens":20,"cache_read_input_tokens":60}}`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.Complete(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	assertCacheRate(t, response.CacheRate, 0.6)
	assertContextTokens(t, response.ContextTokens, 100)
	assertContextTotalTokens(t, response.ContextTotalTokens, 109)
}

func TestCompleteStreamAnthropicParsesUsage(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"type":"message_start","message":{"id":"msg-stream","usage":{"input_tokens":21,"output_tokens":1}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}

data: {"type":"message_stop"}

`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	if response.Usage == nil || response.Usage.InputTokens == nil || *response.Usage.InputTokens != 21 || response.Usage.OutputTokens == nil || *response.Usage.OutputTokens != 9 {
		t.Fatalf("usage = %#v", response.Usage)
	}
	if response.CacheRate != nil {
		t.Fatalf("cache rate should be absent without upstream cache data: %#v", response.CacheRate)
	}
}

func TestCompleteStreamAnthropicParsesCacheRate(t *testing.T) {
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`data: {"type":"message_start","message":{"id":"msg-stream","usage":{"input_tokens":20,"output_tokens":1,"cache_creation_input_tokens":20,"cache_read_input_tokens":60}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}

data: {"type":"message_stop"}

`)}}
	system := newTestProviderSystem(t, network, storage)

	response, err := system.CompleteStream(context.Background(), types.ModelRequest{Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"}, Messages: []types.PromptMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	assertCacheRate(t, response.CacheRate, 0.6)
	assertContextTokens(t, response.ContextTokens, 100)
	assertContextTotalTokens(t, response.ContextTotalTokens, 109)
}

func assertCacheRate(t *testing.T, rate *float64, want float64) {
	t.Helper()
	if rate == nil {
		t.Fatalf("cache rate = nil, want %v", want)
	}
	if diff := *rate - want; diff < -1e-9 || diff > 1e-9 {
		t.Fatalf("cache rate = %v, want %v", *rate, want)
	}
}

func assertAppErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("error %v is not AppError", err)
	}
	if appErr.Code != code {
		t.Fatalf("code = %s, want %s", appErr.Code, code)
	}
}

func assertContextTokens(t *testing.T, tokens *int, want int) {
	t.Helper()
	if tokens == nil {
		t.Fatalf("context tokens = nil, want %v", want)
	}
	if *tokens != want {
		t.Fatalf("context tokens = %v, want %v", *tokens, want)
	}
}

func assertContextTotalTokens(t *testing.T, tokens *int, want int) {
	t.Helper()
	if tokens == nil {
		t.Fatalf("context total tokens = nil, want %v", want)
	}
	if *tokens != want {
		t.Fatalf("context total tokens = %v, want %v", *tokens, want)
	}
}
