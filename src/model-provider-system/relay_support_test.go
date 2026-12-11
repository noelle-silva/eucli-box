package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

// 本文件守卫 API 中转统一转换所需的最小能力集：
// 原始工具 Schema/结果保真、标准生成参数透传、显式关闭推理、
// 流式工具调用增量事件，以及 Anthropic redacted_thinking 的完整往返。

const relayOpenAIResponseBody = `{"id":"chatcmpl-relay","choices":[{"message":{"content":"ok"}}]}`

const relayAnthropicResponseBody = `{"id":"msg-relay","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`

func relayIsAnthropic(provider types.Provider) bool {
	return provider.Protocol == types.ProviderProtocolAnthropicLatest || provider.Protocol == types.ProviderProtocolAnthropicLegacy
}

func relayIntPtr(value int) *int {
	return &value
}

func relayCompleteBody(t *testing.T, provider types.Provider, request types.ModelRequest) map[string]any {
	t.Helper()
	storage := newFakeProviderStorage()
	storage.providers[provider.ID] = provider
	responseBody := relayOpenAIResponseBody
	if relayIsAnthropic(provider) {
		responseBody = relayAnthropicResponseBody
	}
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(responseBody)}}
	system := newTestProviderSystem(t, network, storage)
	request.Coordinate = types.ModelCoordinate{ProviderID: provider.ID, ModelID: provider.Models[0].ID}
	if _, err := system.Complete(context.Background(), request); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(network.lastRequest.Body, &body); err != nil {
		t.Fatalf("request body is invalid json: %v", err)
	}
	return body
}

func relayStreamResponse(t *testing.T, provider types.Provider, request types.ModelRequest, streamBody string, handler types.ModelStreamHandler) types.ModelResponse {
	t.Helper()
	storage := newFakeProviderStorage()
	storage.providers[provider.ID] = provider
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(streamBody)}}
	system := newTestProviderSystem(t, network, storage)
	request.Coordinate = types.ModelCoordinate{ProviderID: provider.ID, ModelID: provider.Models[0].ID}
	response, err := system.CompleteStream(context.Background(), request, handler)
	if err != nil {
		t.Fatalf("CompleteStream() error = %v", err)
	}
	return response
}

func relayToolSchema(t *testing.T, body map[string]any, index int) map[string]any {
	t.Helper()
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) <= index {
		t.Fatalf("tools = %#v", body["tools"])
	}
	tool := tools[index].(map[string]any)
	return tool
}

func relayOpenAIToolFunction(t *testing.T, body map[string]any, index int) map[string]any {
	t.Helper()
	function, ok := relayToolSchema(t, body, index)["function"].(map[string]any)
	if !ok {
		t.Fatalf("tool function missing: %#v", relayToolSchema(t, body, index))
	}
	return function
}

func requireNoInvocationModeProperty(t *testing.T, schema map[string]any) {
	t.Helper()
	properties, _ := schema["properties"].(map[string]any)
	if _, ok := properties["eucliInvocationMode"]; ok {
		t.Fatalf("eucliInvocationMode must not be injected: %#v", schema)
	}
}

func requireInvocationModeProperty(t *testing.T, schema map[string]any) {
	t.Helper()
	properties, _ := schema["properties"].(map[string]any)
	if _, ok := properties["eucliInvocationMode"]; !ok {
		t.Fatalf("eucliInvocationMode missing: %#v", schema)
	}
}

// TestRelayRawToolsPreservesSchemaAndDescription 守卫外部中转请求的工具保真：
// RawTools 为 true 时原样透传描述与 Schema，不注入本系统的调用模式；
// RawTools 为 false 时沿用既有注入与描述附加行为。
func TestRelayRawToolsPreservesSchemaAndDescription(t *testing.T) {
	tool := types.ToolDefinition{
		Name:                  "relay_lookup",
		Description:           "Look up relay records",
		DefaultInvocationMode: types.ToolInvocationModeAsync,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"query": map[string]any{"type": "string"}},
		},
	}
	request := types.ModelRequest{
		Messages: []types.PromptMessage{{Role: "user", Content: "hi"}},
		Tools:    []types.ToolDefinition{tool},
	}

	t.Run("openai/raw", func(t *testing.T) {
		request.RawTools = true
		body := relayCompleteBody(t, testOpenAIProvider(), request)
		function := relayOpenAIToolFunction(t, body, 0)
		if function["description"] != tool.Description {
			t.Fatalf("description = %#v", function["description"])
		}
		requireNoInvocationModeProperty(t, function["parameters"].(map[string]any))
	})
	t.Run("openai/wrapped", func(t *testing.T) {
		request.RawTools = false
		body := relayCompleteBody(t, testOpenAIProvider(), request)
		function := relayOpenAIToolFunction(t, body, 0)
		if function["description"] != tool.Description+"\nDefault invocation mode: async." {
			t.Fatalf("description = %#v", function["description"])
		}
		requireInvocationModeProperty(t, function["parameters"].(map[string]any))
	})
	t.Run("anthropic/raw", func(t *testing.T) {
		request.RawTools = true
		body := relayCompleteBody(t, testAnthropicProvider(), request)
		converted := relayToolSchema(t, body, 0)
		if converted["description"] != tool.Description {
			t.Fatalf("description = %#v", converted["description"])
		}
		requireNoInvocationModeProperty(t, converted["input_schema"].(map[string]any))
	})
	t.Run("anthropic/wrapped", func(t *testing.T) {
		request.RawTools = false
		body := relayCompleteBody(t, testAnthropicProvider(), request)
		converted := relayToolSchema(t, body, 0)
		if converted["description"] != tool.Description+"\nDefault invocation mode: async." {
			t.Fatalf("description = %#v", converted["description"])
		}
		requireInvocationModeProperty(t, converted["input_schema"].(map[string]any))
	})
}

// TestRelayRawContentPreservesToolResultText 守卫原始工具结果保真：
// RawContent 为 true 时协议层直接发送原文，不包裹 {"status":...} 外壳。
func TestRelayRawContentPreservesToolResultText(t *testing.T) {
	const rawText = `{"raw":"tool output"}`
	request := func(raw bool) types.ModelRequest {
		return types.ModelRequest{
			Messages: []types.PromptMessage{{
				Role:    "assistant",
				Content: "checking",
				Parts: []types.MessagePart{{
					Type:     "tool",
					CallID:   "call-relay-1",
					ToolName: "relay_tool",
					Input:    map[string]any{"query": "x"},
					Result: &types.ToolPartResult{
						Status:     types.ToolStatusSuccess,
						Content:    rawText,
						RawContent: raw,
					},
				}},
			}},
		}
	}

	t.Run("openai/raw", func(t *testing.T) {
		body := relayCompleteBody(t, testOpenAIProvider(), request(true))
		messages := body["messages"].([]any)
		toolMessage := messages[1].(map[string]any)
		if toolMessage["role"] != "tool" || toolMessage["content"] != rawText {
			t.Fatalf("tool message = %#v", toolMessage)
		}
	})
	t.Run("openai/wrapped", func(t *testing.T) {
		body := relayCompleteBody(t, testOpenAIProvider(), request(false))
		messages := body["messages"].([]any)
		toolMessage := messages[1].(map[string]any)
		content, _ := toolMessage["content"].(string)
		if strings.Contains(content, `"raw"`) || !strings.Contains(content, `"status":"success"`) {
			t.Fatalf("wrapped tool content = %q", content)
		}
	})
	t.Run("anthropic/raw", func(t *testing.T) {
		body := relayCompleteBody(t, testAnthropicProvider(), request(true))
		messages := body["messages"].([]any)
		resultBlocks := messages[1].(map[string]any)["content"].([]any)
		result := resultBlocks[0].(map[string]any)
		textBlock := result["content"].([]any)[0].(map[string]any)
		if textBlock["text"] != rawText {
			t.Fatalf("tool result text = %#v", textBlock["text"])
		}
	})
	t.Run("anthropic/wrapped", func(t *testing.T) {
		body := relayCompleteBody(t, testAnthropicProvider(), request(false))
		messages := body["messages"].([]any)
		resultBlocks := messages[1].(map[string]any)["content"].([]any)
		result := resultBlocks[0].(map[string]any)
		textBlock := result["content"].([]any)[0].(map[string]any)
		text, _ := textBlock["text"].(string)
		if !strings.Contains(text, `"status":"success"`) || !strings.Contains(text, `"content":`) || !strings.Contains(text, `raw`) {
			t.Fatalf("wrapped tool result text = %q", text)
		}
	})
}

// TestRelayGenerationOptionsOpenAI 守卫 OpenAI 侧标准生成参数与工具选择映射。
func TestRelayGenerationOptionsOpenAI(t *testing.T) {
	baseRequest := types.ModelRequest{
		Messages:  []types.PromptMessage{{Role: "user", Content: "hi"}},
		MaxTokens: relayIntPtr(321),
		TopP:      float64Ptr(0.4),
		Stop:      []string{"STOP", "END"},
		Tools:     []types.ToolDefinition{{Name: "left"}, {Name: "right"}},
	}

	body := relayCompleteBody(t, testOpenAIProvider(), baseRequest)
	if body["max_tokens"] != float64(321) {
		t.Fatalf("max_tokens = %#v", body["max_tokens"])
	}
	if body["top_p"] != 0.4 {
		t.Fatalf("top_p = %#v", body["top_p"])
	}
	stop, ok := body["stop"].([]any)
	if !ok || len(stop) != 2 || stop[0] != "STOP" || stop[1] != "END" {
		t.Fatalf("stop = %#v", body["stop"])
	}

	cases := []struct {
		choice types.ModelToolChoice
		want   any
	}{
		{types.ModelToolChoice{Mode: types.ModelToolChoiceAuto}, "auto"},
		{types.ModelToolChoice{Mode: types.ModelToolChoiceNone}, "none"},
		{types.ModelToolChoice{Mode: types.ModelToolChoiceAny}, "required"},
	}
	for _, tc := range cases {
		request := baseRequest
		request.ToolChoice = &tc.choice
		body := relayCompleteBody(t, testOpenAIProvider(), request)
		if body["tool_choice"] != tc.want {
			t.Fatalf("tool_choice(%s) = %#v", tc.choice.Mode, body["tool_choice"])
		}
	}

	request := baseRequest
	request.ToolChoice = &types.ModelToolChoice{Mode: types.ModelToolChoiceTool, ToolName: "left"}
	body = relayCompleteBody(t, testOpenAIProvider(), request)
	choice, ok := body["tool_choice"].(map[string]any)
	if !ok || choice["type"] != "function" {
		t.Fatalf("tool_choice = %#v", body["tool_choice"])
	}
	function := choice["function"].(map[string]any)
	if function["name"] != "left" {
		t.Fatalf("tool_choice function = %#v", function)
	}
}

// TestRelayGenerationOptionsAnthropic 守卫 Anthropic 侧标准生成参数与工具选择映射。
func TestRelayGenerationOptionsAnthropic(t *testing.T) {
	baseRequest := types.ModelRequest{
		Messages:  []types.PromptMessage{{Role: "user", Content: "hi"}},
		MaxTokens: relayIntPtr(321),
		TopP:      float64Ptr(0.4),
		Stop:      []string{"STOP", "END"},
		Tools:     []types.ToolDefinition{{Name: "left"}, {Name: "right"}},
	}

	body := relayCompleteBody(t, testAnthropicProvider(), baseRequest)
	if body["max_tokens"] != float64(321) {
		t.Fatalf("max_tokens = %#v", body["max_tokens"])
	}
	if body["top_p"] != 0.4 {
		t.Fatalf("top_p = %#v", body["top_p"])
	}
	stop, ok := body["stop_sequences"].([]any)
	if !ok || len(stop) != 2 || stop[0] != "STOP" || stop[1] != "END" {
		t.Fatalf("stop_sequences = %#v", body["stop_sequences"])
	}

	cases := []struct {
		choice types.ModelToolChoice
		want   map[string]any
	}{
		{types.ModelToolChoice{Mode: types.ModelToolChoiceAuto}, map[string]any{"type": "auto"}},
		{types.ModelToolChoice{Mode: types.ModelToolChoiceNone}, map[string]any{"type": "none"}},
		{types.ModelToolChoice{Mode: types.ModelToolChoiceAny}, map[string]any{"type": "any"}},
	}
	for _, tc := range cases {
		request := baseRequest
		request.ToolChoice = &tc.choice
		body := relayCompleteBody(t, testAnthropicProvider(), request)
		choice, ok := body["tool_choice"].(map[string]any)
		if !ok || choice["type"] != tc.want["type"] {
			t.Fatalf("tool_choice(%s) = %#v", tc.choice.Mode, body["tool_choice"])
		}
	}

	request := baseRequest
	request.ToolChoice = &types.ModelToolChoice{Mode: types.ModelToolChoiceTool, ToolName: "left"}
	body = relayCompleteBody(t, testAnthropicProvider(), request)
	choice, ok := body["tool_choice"].(map[string]any)
	if !ok || choice["type"] != "tool" || choice["name"] != "left" {
		t.Fatalf("tool_choice = %#v", body["tool_choice"])
	}
}

// TestRelayAnthropicLegacyBudgetRaisesMaxTokens 守卫 legacy 预算轨道：
// 请求上限不大于 budget_tokens 时自动抬升到预算之上，满足上游约束。
func TestRelayAnthropicLegacyBudgetRaisesMaxTokens(t *testing.T) {
	provider := testAnthropicProvider()
	provider.RegisteredModels[0].SupportsReasoning = true
	provider.RegisteredModels[0].DefaultReasoningEffort = types.ReasoningEffortHigh

	body := relayCompleteBody(t, provider, types.ModelRequest{
		Messages:        []types.PromptMessage{{Role: "user", Content: "hi"}},
		ReasoningEffort: types.ReasoningEffortHigh,
		MaxTokens:       relayIntPtr(1000),
	})
	thinking, ok := body["thinking"].(map[string]any)
	if !ok || thinking["budget_tokens"] != float64(3072) {
		t.Fatalf("thinking = %#v", body["thinking"])
	}
	if body["max_tokens"] != float64(3073) {
		t.Fatalf("max_tokens = %#v, want 3073", body["max_tokens"])
	}

	body = relayCompleteBody(t, provider, types.ModelRequest{
		Messages:        []types.PromptMessage{{Role: "user", Content: "hi"}},
		ReasoningEffort: types.ReasoningEffortHigh,
		MaxTokens:       relayIntPtr(5000),
	})
	if body["max_tokens"] != float64(5000) {
		t.Fatalf("max_tokens = %#v, want 5000", body["max_tokens"])
	}
}

// TestRelayRejectsInvalidToolChoice 守卫非法工具选择的快速失败。
func TestRelayRejectsInvalidToolChoice(t *testing.T) {
	cases := []struct {
		name   string
		choice types.ModelToolChoice
	}{
		{"unknown mode", types.ModelToolChoice{Mode: "required"}},
		{"tool without name", types.ModelToolChoice{Mode: types.ModelToolChoiceTool}},
	}
	providers := []types.Provider{testOpenAIProvider(), testAnthropicProvider()}
	for _, provider := range providers {
		for _, tc := range cases {
			storage := newFakeProviderStorage()
			storage.providers[provider.ID] = provider
			system := newTestProviderSystem(t, &fakeNetwork{}, storage)
			choice := tc.choice
			_, err := system.Complete(context.Background(), types.ModelRequest{
				Coordinate: types.ModelCoordinate{ProviderID: provider.ID, ModelID: provider.Models[0].ID},
				Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
				Tools:      []types.ToolDefinition{{Name: "left"}},
				ToolChoice: &choice,
			})
			if err == nil {
				t.Fatalf("%s/%s: expected error", provider.Protocol, tc.name)
			}
			assertAppErrorCode(t, err, "provider.invalid_request")
		}
	}
}

// TestRelayDisableReasoningOmitsProviderReasoningFields 守卫显式关闭推理：
// 即使模型声明支持推理并有默认档位，也不向任何上游发送思考参数。
func TestRelayDisableReasoningOmitsProviderReasoningFields(t *testing.T) {
	openAIProvider := testOpenAIProvider()
	openAIProvider.RegisteredModels[0].SupportsReasoning = true
	openAIProvider.RegisteredModels[0].DefaultReasoningEffort = types.ReasoningEffortHigh

	body := relayCompleteBody(t, openAIProvider, types.ModelRequest{
		Messages:         []types.PromptMessage{{Role: "user", Content: "hi"}},
		DisableReasoning: true,
		Temperature:      float64Ptr(0.5),
	})
	if _, ok := body["reasoning_effort"]; ok {
		t.Fatalf("reasoning_effort must be absent: %#v", body)
	}
	if body["temperature"] != 0.5 {
		t.Fatalf("temperature = %#v", body["temperature"])
	}

	anthropicProvider := testAnthropicProvider()
	anthropicProvider.RegisteredModels[0].SupportsReasoning = true
	anthropicProvider.RegisteredModels[0].DefaultReasoningEffort = types.ReasoningEffortHigh

	body = relayCompleteBody(t, anthropicProvider, types.ModelRequest{
		Messages:         []types.PromptMessage{{Role: "user", Content: "hi"}},
		DisableReasoning: true,
		Temperature:      float64Ptr(0.5),
	})
	if _, ok := body["thinking"]; ok {
		t.Fatalf("thinking must be absent: %#v", body)
	}
	if _, ok := body["output_config"]; ok {
		t.Fatalf("output_config must be absent: %#v", body)
	}
	if body["temperature"] != 0.5 {
		t.Fatalf("temperature = %#v", body["temperature"])
	}
}

// TestRelayOpenAIStreamEmitsToolCallDeltas 守卫 OpenAI 流式工具调用增量实时下发，
// 且最终 ToolIntents 仍然完整准确。
func TestRelayOpenAIStreamEmitsToolCallDeltas(t *testing.T) {
	streamBody := `data: {"id":"chatcmpl-relay-stream","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-a","function":{"name":"search","arguments":"{\"q\":"}}]}}]}

data: {"id":"chatcmpl-relay-stream","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"relay\"}"}}]}}]}

data: {"id":"chatcmpl-relay-stream","choices":[{"delta":{"tool_calls":[{"index":1,"id":"call-b","function":{"name":"fetch","arguments":"{\"url\":\"https://relay.test\"}"}}]}}]}

data: [DONE]

`
	toolEvents := []types.ModelStreamEvent{}
	response := relayStreamResponse(t, testOpenAIProvider(), types.ModelRequest{
		Messages: []types.PromptMessage{{Role: "user", Content: "hi"}},
	}, streamBody, func(event types.ModelStreamEvent) error {
		if event.Type == types.ModelStreamEventToolCallDelta {
			toolEvents = append(toolEvents, event)
		}
		return nil
	})

	if len(toolEvents) != 3 {
		t.Fatalf("tool call delta events = %#v", toolEvents)
	}
	if toolEvents[0].ToolCallIndex != 0 || toolEvents[0].ToolCallID != "call-a" || toolEvents[0].ToolName != "search" || toolEvents[0].ToolArgumentsDelta != `{"q":` {
		t.Fatalf("first event = %#v", toolEvents[0])
	}
	if toolEvents[1].ToolCallIndex != 0 || toolEvents[1].ToolArgumentsDelta != `"relay"}` {
		t.Fatalf("second event = %#v", toolEvents[1])
	}
	if toolEvents[2].ToolCallIndex != 1 || toolEvents[2].ToolCallID != "call-b" || toolEvents[2].ToolName != "fetch" {
		t.Fatalf("third event = %#v", toolEvents[2])
	}

	if len(response.ToolIntents) != 2 {
		t.Fatalf("tool intents = %#v", response.ToolIntents)
	}
	if response.ToolIntents[0].ID != "call-a" || response.ToolIntents[0].ToolName != "search" || response.ToolIntents[0].Arguments["q"] != "relay" {
		t.Fatalf("first tool intent = %#v", response.ToolIntents[0])
	}
	if response.ToolIntents[1].ID != "call-b" || response.ToolIntents[1].ToolName != "fetch" || response.ToolIntents[1].Arguments["url"] != "https://relay.test" {
		t.Fatalf("second tool intent = %#v", response.ToolIntents[1])
	}
}

// TestRelayAnthropicStreamNormalizesToolOrdinals 守卫 Anthropic 内容块下标
// 被归一为连续 0-based 工具序号，且最终 ToolIntents 完全准确。
func TestRelayAnthropicStreamNormalizesToolOrdinals(t *testing.T) {
	streamBody := `data: {"type":"message_start","message":{"id":"msg-relay-stream"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"working"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu-a","name":"search","input":{}}}

data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"relay\"}"}}

data: {"type":"content_block_stop","index":2}

data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu-b","name":"fetch","input":{"url":"https://relay.test"}}}

data: {"type":"content_block_stop","index":3}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`
	toolEvents := []types.ModelStreamEvent{}
	response := relayStreamResponse(t, testAnthropicProvider(), types.ModelRequest{
		Messages: []types.PromptMessage{{Role: "user", Content: "hi"}},
	}, streamBody, func(event types.ModelStreamEvent) error {
		if event.Type == types.ModelStreamEventToolCallDelta {
			toolEvents = append(toolEvents, event)
		}
		return nil
	})

	if len(toolEvents) != 3 {
		t.Fatalf("tool call delta events = %#v", toolEvents)
	}
	if toolEvents[0].ToolCallIndex != 0 || toolEvents[0].ToolCallID != "toolu-a" || toolEvents[0].ToolName != "search" || toolEvents[0].ToolArgumentsDelta != "" {
		t.Fatalf("first event = %#v", toolEvents[0])
	}
	if toolEvents[1].ToolCallIndex != 0 || toolEvents[1].ToolArgumentsDelta != `{"q":"relay"}` {
		t.Fatalf("second event = %#v", toolEvents[1])
	}
	if toolEvents[2].ToolCallIndex != 1 || toolEvents[2].ToolCallID != "toolu-b" || toolEvents[2].ToolName != "fetch" || toolEvents[2].ToolArgumentsDelta != `{"url":"https://relay.test"}` {
		t.Fatalf("third event = %#v", toolEvents[2])
	}

	if len(response.ToolIntents) != 2 {
		t.Fatalf("tool intents = %#v", response.ToolIntents)
	}
	if response.ToolIntents[0].ID != "toolu-a" || response.ToolIntents[0].ToolName != "search" || response.ToolIntents[0].Arguments["q"] != "relay" {
		t.Fatalf("first tool intent = %#v", response.ToolIntents[0])
	}
	if response.ToolIntents[1].ID != "toolu-b" || response.ToolIntents[1].ToolName != "fetch" || response.ToolIntents[1].Arguments["url"] != "https://relay.test" {
		t.Fatalf("second tool intent = %#v", response.ToolIntents[1])
	}
}

// TestRelayAnthropicRedactedThinking 守卫 redacted_thinking 的完整往返：
// 非流式解析、流式解析与历史消息回传都保持原始加密载体。
func TestRelayAnthropicRedactedThinking(t *testing.T) {
	const cipher = "cipher-redacted"

	t.Run("parse response", func(t *testing.T) {
		storage := newFakeProviderStorage()
		storage.providers["anthropic-main"] = testAnthropicProvider()
		network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(`{"id":"msg-redacted","content":[{"type":"redacted_thinking","data":"` + cipher + `"},{"type":"text","text":"done"}],"stop_reason":"end_turn"}`)}}
		system := newTestProviderSystem(t, network, storage)

		response, err := system.Complete(context.Background(), types.ModelRequest{
			Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
			Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
		})
		if err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
		if response.Reasoning != "" {
			t.Fatalf("reasoning = %q", response.Reasoning)
		}
		if response.ReasoningData != cipher {
			t.Fatalf("reasoningData = %q", response.ReasoningData)
		}
		if response.ReasoningSource != "an" {
			t.Fatalf("reasoningSource = %q", response.ReasoningSource)
		}
	})

	t.Run("stream response", func(t *testing.T) {
		streamBody := `data: {"type":"message_start","message":{"id":"msg-redacted-stream"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"` + cipher + `"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"done"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`
		reasoningEvents := []types.ModelStreamEvent{}
		response := relayStreamResponse(t, testAnthropicProvider(), types.ModelRequest{
			Messages: []types.PromptMessage{{Role: "user", Content: "hi"}},
		}, streamBody, func(event types.ModelStreamEvent) error {
			if event.Type == types.ModelStreamEventReasoningDelta {
				reasoningEvents = append(reasoningEvents, event)
			}
			return nil
		})
		if len(reasoningEvents) != 1 || reasoningEvents[0].ReasoningData != cipher || reasoningEvents[0].ReasoningSource != "an" {
			t.Fatalf("reasoning events = %#v", reasoningEvents)
		}
		if response.ReasoningData != cipher || response.ReasoningSource != "an" {
			t.Fatalf("response = %#v", response)
		}
	})

	t.Run("history message", func(t *testing.T) {
		body := relayCompleteBody(t, testAnthropicProvider(), types.ModelRequest{
			Messages: []types.PromptMessage{{
				Role:    "assistant",
				Content: "",
				Parts: []types.MessagePart{{
					Type:   "reasoning",
					Source: "an",
					Data:   cipher,
				}},
			}},
		})
		messages := body["messages"].([]any)
		blocks := messages[0].(map[string]any)["content"].([]any)
		if len(blocks) != 1 {
			t.Fatalf("assistant blocks = %#v", blocks)
		}
		block := blocks[0].(map[string]any)
		if block["type"] != "redacted_thinking" || block["data"] != cipher {
			t.Fatalf("redacted block = %#v", block)
		}
		if _, ok := block["thinking"]; ok {
			t.Fatalf("redacted block must not carry thinking text: %#v", block)
		}
	})
}

// TestRelayAnthropicRedactedThinkingWithVisibleThinking 守卫加密思考块与可见思考块共存：
// 非流式与流式解析都必须完整保留加密载体、明文、签名与正文，互不覆盖。
func TestRelayAnthropicRedactedThinkingWithVisibleThinking(t *testing.T) {
	const (
		cipher    = "cipher-combined"
		reasoning = "visible-combined-reasoning"
		signature = "sig-combined"
		content   = "combined-answer"
	)
	requireCombined := func(t *testing.T, response types.ModelResponse) {
		t.Helper()
		if response.ReasoningData != cipher || response.Reasoning != reasoning ||
			response.ReasoningSignature != signature || response.Content != content {
			t.Fatalf("response = %#v", response)
		}
		if response.ReasoningSource != "an" {
			t.Fatalf("ReasoningSource = %q, want an", response.ReasoningSource)
		}
	}

	t.Run("parse response", func(t *testing.T) {
		storage := newFakeProviderStorage()
		storage.providers["anthropic-main"] = testAnthropicProvider()
		body := `{"id":"msg-combined","content":[` +
			`{"type":"redacted_thinking","data":"` + cipher + `"},` +
			`{"type":"thinking","thinking":"` + reasoning + `","signature":"` + signature + `"},` +
			`{"type":"text","text":"` + content + `"}],"stop_reason":"end_turn"}`
		network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(body)}}
		system := newTestProviderSystem(t, network, storage)
		response, err := system.Complete(context.Background(), types.ModelRequest{
			Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
			Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
		})
		if err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
		requireCombined(t, response)
	})

	t.Run("stream response", func(t *testing.T) {
		streamBody := `data: {"type":"message_start","message":{"id":"msg-combined-stream"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"` + cipher + `"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":""}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"` + reasoning + `"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"` + signature + `"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"` + content + `"}}

data: {"type":"content_block_stop","index":2}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`
		response := relayStreamResponse(t, testAnthropicProvider(), types.ModelRequest{
			Messages: []types.PromptMessage{{Role: "user", Content: "hi"}},
		}, streamBody, nil)
		requireCombined(t, response)
	})
}

// requireProviderStreamFailure 核验错误是带指定消息的 provider.service_failed，
// 并返回其诊断细节。
func requireProviderStreamFailure(t *testing.T, err error, wantMessage string) map[string]any {
	t.Helper()
	if err == nil {
		t.Fatal("expected provider stream failure, got nil")
	}
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("error %v is not AppError", err)
	}
	if appErr.Code != "provider.service_failed" {
		t.Fatalf("code = %s, want provider.service_failed", appErr.Code)
	}
	if appErr.Message != wantMessage {
		t.Fatalf("message = %q, want %q", appErr.Message, wantMessage)
	}
	details, ok := appErr.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %#v", appErr.Details)
	}
	return details
}

// TestRelayOpenAIStreamErrorEventFails 守卫 OpenAI 上游流内错误事件立刻失败：
// 解析必须返回 provider.service_failed 并保留可读消息，而不是当成正常结束。
func TestRelayOpenAIStreamErrorEventFails(t *testing.T) {
	const errorFrame = `{"error":{"message":"mock upstream stream failure","type":"api_error"}}`
	streamBody := `data: {"id":"chatcmpl-error","choices":[{"delta":{"content":"partial"}}]}

data: ` + errorFrame + `

`
	storage := newFakeProviderStorage()
	storage.providers["openai-main"] = testOpenAIProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(streamBody)}}
	system := newTestProviderSystem(t, network, storage)
	_, err := system.CompleteStream(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
	}, nil)
	details := requireProviderStreamFailure(t, err, "mock upstream stream failure")
	if details["type"] != "api_error" || details["body"] != errorFrame {
		t.Fatalf("details = %#v", details)
	}
	if decoded, ok := details["json"].(map[string]any); !ok || decoded["error"] == nil {
		t.Fatalf("details[json] = %#v", details["json"])
	}
}

// TestRelayAnthropicStreamErrorEventFails 守卫 Anthropic 上游流内错误事件立刻失败：
// 解析必须返回 provider.service_failed 并保留可读消息，而不是伪造正常收尾。
func TestRelayAnthropicStreamErrorEventFails(t *testing.T) {
	const errorData = `{"type":"error","error":{"type":"api_error","message":"mock anthropic stream failure"}}`
	streamBody := `data: {"type":"message_start","message":{"id":"msg-error"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}

event: error
data: ` + errorData + `

`
	storage := newFakeProviderStorage()
	storage.providers["anthropic-main"] = testAnthropicProvider()
	network := &fakeNetwork{response: types.HTTPResponse{StatusCode: 200, Body: []byte(streamBody)}}
	system := newTestProviderSystem(t, network, storage)
	_, err := system.CompleteStream(context.Background(), types.ModelRequest{
		Coordinate: types.ModelCoordinate{ProviderID: "anthropic-main", ModelID: "claude-3-5-sonnet"},
		Messages:   []types.PromptMessage{{Role: "user", Content: "hi"}},
	}, nil)
	details := requireProviderStreamFailure(t, err, "mock anthropic stream failure")
	if details["type"] != "api_error" || details["body"] != errorData {
		t.Fatalf("details = %#v", details)
	}
	if decoded, ok := details["json"].(map[string]any); !ok || decoded["type"] != "error" {
		t.Fatalf("details[json] = %#v", details["json"])
	}
}
