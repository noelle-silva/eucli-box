package apirelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

const (
	openAITestModel = "provider/OpenAI/gpt-test"
	openAITestPNG   = "data:image/png;base64,AAAA"
	openAITestJPEG  = "data:image/jpeg;base64,BBBB"
)

// openAIRelayProviderStub 是中转处理器测试用的供应能力面：
// 暴露一家供应商的单个登记模型，并记录 Complete / CompleteStream 的入参。
type openAIRelayProviderStub struct {
	provider         types.Provider
	groups           []types.ModelGroup
	complete         func(types.ModelRequest) (types.ModelResponse, error)
	completeStream   func(types.ModelRequest, types.ModelStreamHandler) (types.ModelResponse, error)
	completeRequests []types.ModelRequest
	streamRequests   []types.ModelRequest
}

func (stub *openAIRelayProviderStub) ListProviders(context.Context) ([]types.ProviderSummary, error) {
	return []types.ProviderSummary{{ID: stub.provider.ID}}, nil
}

func (stub *openAIRelayProviderStub) LoadProvider(_ context.Context, providerID string) (types.Provider, error) {
	if providerID != stub.provider.ID {
		return types.Provider{}, fmt.Errorf("provider %q does not exist", providerID)
	}
	return stub.provider, nil
}

func (stub *openAIRelayProviderStub) LoadModelGroups(context.Context) ([]types.ModelGroup, error) {
	return stub.groups, nil
}

func (stub *openAIRelayProviderStub) Complete(_ context.Context, request types.ModelRequest) (types.ModelResponse, error) {
	stub.completeRequests = append(stub.completeRequests, request)
	if stub.complete == nil {
		return types.ModelResponse{}, errors.New("Complete must not be called")
	}
	return stub.complete(request)
}

func (stub *openAIRelayProviderStub) CompleteStream(_ context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
	stub.streamRequests = append(stub.streamRequests, request)
	if stub.completeStream == nil {
		return types.ModelResponse{}, errors.New("CompleteStream must not be called")
	}
	return stub.completeStream(request, onEvent)
}

func newOpenAIRelayForTest(t *testing.T) (*system, *openAIRelayProviderStub) {
	t.Helper()
	stub := &openAIRelayProviderStub{
		provider: types.Provider{
			ID:   "provider-openai",
			Name: "OpenAI",
			RegisteredModels: []types.ProviderRegisteredModel{
				{ID: "gpt-test", SourceModelID: "gpt-test-source"},
			},
		},
	}
	return newRelayForTest(t, stub), stub
}

func openAIExposedCoordinate() types.ModelCoordinate {
	return types.ModelCoordinate{
		Kind:         types.ModelCoordinateKindProvider,
		ProviderID:   "provider-openai",
		ProviderName: "OpenAI",
		ModelID:      "gpt-test",
	}
}

func performOpenAIChatCompletions(t *testing.T, relay *system, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	relay.HandleOpenAIChatCompletions(recorder, request)
	return recorder
}

func relayIntPtr(value int) *int {
	return &value
}

func requireRelayStatus(t *testing.T, recorder *httptest.ResponseRecorder, want int) {
	t.Helper()
	if recorder.Code != want {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, want, recorder.Body.String())
	}
}

func decodeOpenAICompletionResponse(t *testing.T, recorder *httptest.ResponseRecorder) openAIChatCompletionResponse {
	t.Helper()
	var response openAIChatCompletionResponse
	decodeJSONResponse(t, recorder, &response)
	return response
}

func decodeOpenAIErrorEnvelope(t *testing.T, recorder *httptest.ResponseRecorder) openAIErrorResponse {
	t.Helper()
	var envelope openAIErrorResponse
	decodeJSONResponse(t, recorder, &envelope)
	return envelope
}

func requireOpenAIErrorType(t *testing.T, envelope openAIErrorResponse, wantType string, wantCode string) {
	t.Helper()
	if envelope.Error.Type != wantType {
		t.Fatalf("error.type = %q, want %q", envelope.Error.Type, wantType)
	}
	if wantCode == "" {
		if envelope.Error.Code != nil {
			t.Fatalf("error.code = %q, want null", *envelope.Error.Code)
		}
		return
	}
	if envelope.Error.Code == nil || *envelope.Error.Code != wantCode {
		t.Fatalf("error.code = %v, want %q", envelope.Error.Code, wantCode)
	}
}

func openAISSEPayloads(t *testing.T, body string) []string {
	t.Helper()
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	payloads := make([]string, 0)
	for _, segment := range strings.Split(normalized, "\n\n") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		if !strings.HasPrefix(segment, "data: ") {
			t.Fatalf("SSE segment %q does not start with data: ", segment)
		}
		payloads = append(payloads, strings.TrimPrefix(segment, "data: "))
	}
	if len(payloads) == 0 {
		t.Fatalf("response body contains no SSE events: %q", body)
	}
	return payloads
}

func decodeOpenAIStreamChunks(t *testing.T, payloads []string) []openAIStreamChunk {
	t.Helper()
	chunks := make([]openAIStreamChunk, 0, len(payloads))
	for _, payload := range payloads {
		if payload == "[DONE]" {
			continue
		}
		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("decode stream chunk %q: %v", payload, err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

func requireStreamChunkShape(t *testing.T, chunk openAIStreamChunk) {
	t.Helper()
	if chunk.Object != "chat.completion.chunk" {
		t.Fatalf("object = %q, want chat.completion.chunk", chunk.Object)
	}
	if !strings.HasPrefix(chunk.ID, "chatcmpl-") {
		t.Fatalf("id = %q, want chatcmpl- prefix", chunk.ID)
	}
	if chunk.Created != testNow.Unix() {
		t.Fatalf("created = %d, want %d", chunk.Created, testNow.Unix())
	}
	if chunk.Model != openAITestModel {
		t.Fatalf("model = %q, want %q", chunk.Model, openAITestModel)
	}
}

func TestOpenAIChatCompletionsNonStreamingConversation(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{
			ID:        "chatcmpl-upstream",
			Content:   "hello back",
			Reasoning: "a short thought",
			Usage:     &types.TokenUsage{InputTokens: relayIntPtr(10), OutputTokens: relayIntPtr(5)},
			CreatedAt: testNow,
		}, nil
	}

	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [
			{"role": "system", "content": "be concise"},
			{"role": "developer", "content": "follow the tool contract"},
			{"role": "user", "content": [{"type": "text", "text": "hello "}, {"type": "text", "text": "world"}]},
			{"role": "assistant", "content": "hi there"}
		],
		"temperature": 0.3,
		"top_p": 0.9,
		"max_completion_tokens": 256,
		"stop": ["END"],
		"stream": false,
		"user": "someone",
		"presence_penalty": 0.5,
		"frequency_penalty": 0.2,
		"parallel_tool_calls": false,
		"n": 1,
		"store": false
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}

	if len(providers.completeRequests) != 1 {
		t.Fatalf("Complete calls = %d, want 1", len(providers.completeRequests))
	}
	request := providers.completeRequests[0]
	if request.Coordinate != openAIExposedCoordinate() {
		t.Fatalf("coordinate = %#v, want %#v", request.Coordinate, openAIExposedCoordinate())
	}
	if request.Stream {
		t.Fatal("request.Stream = true, want false")
	}
	if !request.RawTools {
		t.Fatal("request.RawTools = false, want true")
	}
	if request.Temperature == nil || *request.Temperature != 0.3 {
		t.Fatalf("temperature = %v, want 0.3", request.Temperature)
	}
	if request.TopP == nil || *request.TopP != 0.9 {
		t.Fatalf("top_p = %v, want 0.9", request.TopP)
	}
	if request.MaxTokens == nil || *request.MaxTokens != 256 {
		t.Fatalf("max_tokens = %v, want 256", request.MaxTokens)
	}
	if len(request.Stop) != 1 || request.Stop[0] != "END" {
		t.Fatalf("stop = %#v, want [END]", request.Stop)
	}
	wantRoles := []string{"system", "system", "user", "assistant"}
	if len(request.Messages) != len(wantRoles) {
		t.Fatalf("messages = %#v, want %d entries", request.Messages, len(wantRoles))
	}
	for index, role := range wantRoles {
		if request.Messages[index].Role != role {
			t.Fatalf("messages[%d].Role = %q, want %q", index, request.Messages[index].Role, role)
		}
	}
	if request.Messages[2].Content != "hello world" {
		t.Fatalf("user content = %q, want %q", request.Messages[2].Content, "hello world")
	}
	if request.Messages[3].Content != "hi there" {
		t.Fatalf("assistant content = %q, want %q", request.Messages[3].Content, "hi there")
	}

	response := decodeOpenAICompletionResponse(t, recorder)
	if response.ID != "chatcmpl-upstream" || response.Object != "chat.completion" {
		t.Fatalf("response = %#v", response)
	}
	if response.Created != testNow.Unix() || response.Model != openAITestModel {
		t.Fatalf("created/model = %d/%q", response.Created, response.Model)
	}
	if len(response.Choices) != 1 || response.Choices[0].Index != 0 {
		t.Fatalf("choices = %#v", response.Choices)
	}
	choice := response.Choices[0]
	if choice.FinishReason != "stop" {
		t.Fatalf("finish_reason = %q, want stop", choice.FinishReason)
	}
	if choice.Message.Role != "assistant" || choice.Message.Content == nil || *choice.Message.Content != "hello back" {
		t.Fatalf("message = %#v", choice.Message)
	}
	if choice.Message.ReasoningContent != "a short thought" {
		t.Fatalf("reasoning_content = %q", choice.Message.ReasoningContent)
	}
	if len(choice.Message.ToolCalls) != 0 {
		t.Fatalf("tool_calls = %#v, want none", choice.Message.ToolCalls)
	}
	if response.Usage == nil || response.Usage.PromptTokens != 10 || response.Usage.CompletionTokens != 5 || response.Usage.TotalTokens != 15 {
		t.Fatalf("usage = %#v, want 10/5/15", response.Usage)
	}
}

func TestOpenAIChatCompletionsFallbackCompletionMetadata(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{Content: ""}, nil
	}

	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "hi"}]
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	response := decodeOpenAICompletionResponse(t, recorder)
	if !strings.HasPrefix(response.ID, "chatcmpl-") {
		t.Fatalf("id = %q, want chatcmpl- prefix", response.ID)
	}
	if response.Created != testNow.Unix() {
		t.Fatalf("created = %d, want %d", response.Created, testNow.Unix())
	}
	if response.Usage != nil {
		t.Fatalf("usage = %#v, want omitted", response.Usage)
	}
	choice := response.Choices[0]
	if choice.Message.Content == nil || *choice.Message.Content != "" {
		t.Fatalf("content = %v, want empty string", choice.Message.Content)
	}
}

func TestOpenAIChatCompletionsMultimodalImages(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{Content: "ok", CreatedAt: testNow}, nil
	}

	body := fmt.Sprintf(`{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{
			"role": "user",
			"content": [
				{"type": "text", "text": "describe this"},
				{"type": "image_url", "image_url": {"url": %q}},
				{"type": "image_url", "image_url": %q}
			]
		}]
	}`, openAITestPNG, openAITestJPEG)
	recorder := performOpenAIChatCompletions(t, relay, body)
	requireRelayStatus(t, recorder, http.StatusOK)
	if len(providers.completeRequests) != 1 {
		t.Fatalf("Complete calls = %d, want 1", len(providers.completeRequests))
	}
	message := providers.completeRequests[0].Messages[0]
	if message.Content != "describe this" {
		t.Fatalf("content = %q, want %q", message.Content, "describe this")
	}
	if len(message.Images) != 2 {
		t.Fatalf("images = %#v, want 2", message.Images)
	}
	if message.Images[0].DataURL != openAITestPNG || message.Images[1].DataURL != openAITestJPEG {
		t.Fatalf("image data URLs = %#v", message.Images)
	}

	t.Run("rejects remote image URLs", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
			return types.ModelResponse{}, errors.New("Complete must not be called")
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": [
				{"type": "image_url", "image_url": {"url": "https://example.com/cat.png"}}
			]}]
		}`)
		requireRelayStatus(t, recorder, http.StatusBadRequest)
		envelope := decodeOpenAIErrorEnvelope(t, recorder)
		if envelope.Error.Message != openAIImageURLUnsupportedMessage {
			t.Fatalf("message = %q, want %q", envelope.Error.Message, openAIImageURLUnsupportedMessage)
		}
		requireOpenAIErrorType(t, envelope, "invalid_request_error", "")
	})
}

func TestOpenAIChatCompletionsToolChoiceConversion(t *testing.T) {
	cases := []struct {
		name         string
		fragment     string
		wantMode     string
		wantToolName string
	}{
		{name: "omitted", fragment: "", wantMode: ""},
		{name: "auto", fragment: `, "tool_choice": "auto"`, wantMode: types.ModelToolChoiceAuto},
		{name: "none", fragment: `, "tool_choice": "none"`, wantMode: types.ModelToolChoiceNone},
		{name: "required", fragment: `, "tool_choice": "required"`, wantMode: types.ModelToolChoiceAny},
		{
			name:         "specific function",
			fragment:     `, "tool_choice": {"type": "function", "function": {"name": "lookup"}}`,
			wantMode:     types.ModelToolChoiceTool,
			wantToolName: "lookup",
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			relay, providers := newOpenAIRelayForTest(t)
			providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
				return types.ModelResponse{Content: "ok", CreatedAt: testNow}, nil
			}
			body := `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "lookup",
						"description": "Look things up",
						"parameters": {"type": "object", "properties": {"q": {"type": "string"}}}
					}
				}]` + scenario.fragment + `
			}`
			recorder := performOpenAIChatCompletions(t, relay, body)
			requireRelayStatus(t, recorder, http.StatusOK)

			request := providers.completeRequests[0]
			if !request.RawTools {
				t.Fatal("RawTools = false, want true")
			}
			if len(request.Tools) != 1 {
				t.Fatalf("tools = %#v, want 1", request.Tools)
			}
			tool := request.Tools[0]
			if tool.ID != "lookup" || tool.Name != "lookup" || tool.Description != "Look things up" {
				t.Fatalf("tool = %#v", tool)
			}
			if tool.InputSchema["type"] != "object" {
				t.Fatalf("input schema = %#v", tool.InputSchema)
			}
			if scenario.wantMode == "" {
				if request.ToolChoice != nil {
					t.Fatalf("tool_choice = %#v, want nil", request.ToolChoice)
				}
				return
			}
			if request.ToolChoice == nil || request.ToolChoice.Mode != scenario.wantMode {
				t.Fatalf("tool_choice = %#v, want mode %q", request.ToolChoice, scenario.wantMode)
			}
			if request.ToolChoice.ToolName != scenario.wantToolName {
				t.Fatalf("tool_choice tool = %q, want %q", request.ToolChoice.ToolName, scenario.wantToolName)
			}
		})
	}
}

func TestOpenAIChatCompletionsParallelToolCallHistory(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{Content: "done", CreatedAt: testNow}, nil
	}
	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [
			{"role": "user", "content": "do both"},
			{"role": "assistant", "content": "", "tool_calls": [
				{"id": "call-1", "type": "function", "function": {"name": "first", "arguments": "{\"a\":1}"}},
				{"id": "call-2", "type": "function", "function": {"name": "second", "arguments": "{\"b\":2}"}}
			]},
			{"role": "tool", "tool_call_id": "call-1", "content": "first result"},
			{"role": "tool", "tool_call_id": "call-2", "content": "second result"}
		]
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	if len(providers.completeRequests) != 1 {
		t.Fatalf("Complete calls = %d, want 1", len(providers.completeRequests))
	}
	messages := providers.completeRequests[0].Messages
	if len(messages) != 2 {
		t.Fatalf("converted messages = %#v, want 2", messages)
	}
	assistant := messages[1]
	if assistant.Role != "assistant" || len(assistant.Parts) != 2 {
		t.Fatalf("assistant message = %#v", assistant)
	}
	want := []struct {
		callID   string
		toolName string
		argument any
		result   string
	}{
		{callID: "call-1", toolName: "first", argument: float64(1), result: "first result"},
		{callID: "call-2", toolName: "second", argument: float64(2), result: "second result"},
	}
	for index, expectation := range want {
		part := assistant.Parts[index]
		if part.Type != "tool" || part.CallID != expectation.callID || part.ToolName != expectation.toolName {
			t.Fatalf("parts[%d] = %#v", index, part)
		}
		if part.Result == nil {
			t.Fatalf("parts[%d].Result = nil", index)
		}
		result := part.Result
		if result.ActionID != expectation.callID || result.ToolName != expectation.toolName {
			t.Fatalf("parts[%d].Result = %#v", index, result)
		}
		if result.Status != types.ToolStatusSuccess || !result.RawContent || result.Content != expectation.result {
			t.Fatalf("parts[%d].Result = %#v", index, result)
		}
		if index == 0 {
			if part.Input["a"] != expectation.argument || part.Raw != `{"a":1}` {
				t.Fatalf("parts[%d] input/raw = %#v / %q", index, part.Input, part.Raw)
			}
		}
	}
}

func TestOpenAIChatCompletionsToolCallResponse(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{
			CreatedAt: testNow,
			ToolIntents: []types.ToolIntent{
				{ID: "call-9", ToolName: "lookup", Arguments: map[string]any{"q": "x"}},
				{ID: "call-10", ToolName: "fetch", Arguments: map[string]any{"z": 1}, Raw: `{"z":1}`},
			},
		}, nil
	}
	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "use tools"}]
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)

	var rawBody map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &rawBody); err != nil {
		t.Fatalf("decode response body: %v", err)
	}
	var rawChoices []map[string]json.RawMessage
	if err := json.Unmarshal(rawBody["choices"], &rawChoices); err != nil {
		t.Fatalf("decode choices: %v", err)
	}
	var rawMessage map[string]json.RawMessage
	if err := json.Unmarshal(rawChoices[0]["message"], &rawMessage); err != nil {
		t.Fatalf("decode message: %v", err)
	}
	if string(rawMessage["content"]) != "null" {
		t.Fatalf("content = %s, want null", rawMessage["content"])
	}

	response := decodeOpenAICompletionResponse(t, recorder)
	choice := response.Choices[0]
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if choice.Message.Content != nil {
		t.Fatalf("content = %q, want null", *choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 2 {
		t.Fatalf("tool_calls = %#v, want 2", choice.Message.ToolCalls)
	}
	first := choice.Message.ToolCalls[0]
	if first.ID != "call-9" || first.Type != "function" || first.Function.Name != "lookup" || first.Function.Arguments != `{"q":"x"}` {
		t.Fatalf("first tool call = %#v", first)
	}
	second := choice.Message.ToolCalls[1]
	if second.ID != "call-10" || second.Function.Name != "fetch" || second.Function.Arguments != `{"z":1}` {
		t.Fatalf("second tool call = %#v", second)
	}
}

func TestOpenAIChatCompletionsToolHistoryValidation(t *testing.T) {
	cases := []struct {
		name            string
		body            string
		wantMessagePart string
	}{
		{
			name: "orphan tool message",
			body: `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [
					{"role": "user", "content": "hi"},
					{"role": "tool", "tool_call_id": "call-1", "content": "x"}
				]
			}`,
			wantMessagePart: "tool message does not match any preceding assistant tool_call",
		},
		{
			name: "missing tool result message",
			body: `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [
					{"role": "user", "content": "hi"},
					{"role": "assistant", "content": "", "tool_calls": [
						{"id": "call-1", "type": "function", "function": {"name": "first", "arguments": "{}"}}
					]}
				]
			}`,
			wantMessagePart: "assistant tool_calls missing corresponding tool result message",
		},
		{
			name: "tool message without id",
			body: `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [
					{"role": "assistant", "content": "", "tool_calls": [
						{"id": "call-1", "type": "function", "function": {"name": "first", "arguments": "{}"}}
					]},
					{"role": "tool", "content": "x"}
				]
			}`,
			wantMessagePart: "tool message requires tool_call_id",
		},
		{
			name: "invalid tool arguments",
			body: `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [
					{"role": "assistant", "content": "", "tool_calls": [
						{"id": "call-1", "type": "function", "function": {"name": "first", "arguments": "{not json"}}
					]}
				]
			}`,
			wantMessagePart: "tool_calls function.arguments must be a JSON object",
		},
		{
			name: "tool call without function name",
			body: `{
				"model": "provider/OpenAI/gpt-test",
				"messages": [
					{"role": "assistant", "content": "", "tool_calls": [
						{"id": "call-1", "type": "function", "function": {"name": "", "arguments": "{}"}}
					]}
				]
			}`,
			wantMessagePart: "tool_calls require id and function.name",
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			relay, _ := newOpenAIRelayForTest(t)
			recorder := performOpenAIChatCompletions(t, relay, scenario.body)
			requireRelayStatus(t, recorder, http.StatusBadRequest)
			envelope := decodeOpenAIErrorEnvelope(t, recorder)
			if !strings.Contains(envelope.Error.Message, scenario.wantMessagePart) {
				t.Fatalf("message = %q, want it to contain %q", envelope.Error.Message, scenario.wantMessagePart)
			}
			requireOpenAIErrorType(t, envelope, "invalid_request_error", "")
		})
	}
}

func TestOpenAIChatCompletionsReasoning(t *testing.T) {
	t.Run("effort passes through", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
			return types.ModelResponse{Content: "ok", CreatedAt: testNow}, nil
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": "think"}],
			"reasoning_effort": "high"
		}`)
		requireRelayStatus(t, recorder, http.StatusOK)
		request := providers.completeRequests[0]
		if request.ReasoningEffort != types.ReasoningEffortHigh || request.DisableReasoning {
			t.Fatalf("reasoning = %q / disable=%v", request.ReasoningEffort, request.DisableReasoning)
		}
	})

	t.Run("none disables reasoning", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
			return types.ModelResponse{Content: "ok", CreatedAt: testNow}, nil
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": "think"}],
			"reasoning_effort": "none"
		}`)
		requireRelayStatus(t, recorder, http.StatusOK)
		request := providers.completeRequests[0]
		if request.ReasoningEffort != "" || !request.DisableReasoning {
			t.Fatalf("reasoning = %q / disable=%v", request.ReasoningEffort, request.DisableReasoning)
		}
	})

	t.Run("invalid effort is rejected", func(t *testing.T) {
		relay, _ := newOpenAIRelayForTest(t)
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": "think"}],
			"reasoning_effort": "ultra"
		}`)
		requireRelayStatus(t, recorder, http.StatusBadRequest)
		envelope := decodeOpenAIErrorEnvelope(t, recorder)
		if !strings.Contains(envelope.Error.Message, "unsupported reasoning_effort") {
			t.Fatalf("message = %q", envelope.Error.Message)
		}
	})

	t.Run("history reasoning is isolated under op source", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
			return types.ModelResponse{Content: "ok", CreatedAt: testNow}, nil
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [
				{"role": "user", "content": "explain"},
				{"role": "assistant", "content": "answer", "reasoning_content": "previous plan", "reasoning": {"encrypted_content": "cipher"}},
				{"role": "assistant", "content": "", "reasoning": "plain thought"}
			]
		}`)
		requireRelayStatus(t, recorder, http.StatusOK)
		messages := providers.completeRequests[0].Messages
		first := messages[1]
		if len(first.Parts) != 1 {
			t.Fatalf("parts = %#v, want 1", first.Parts)
		}
		part := first.Parts[0]
		if part.Type != "reasoning" || part.Source != "op" || part.Text != "previous plan" || part.Data != "cipher" {
			t.Fatalf("reasoning part = %#v", part)
		}
		second := messages[2]
		if len(second.Parts) != 1 || second.Parts[0].Text != "plain thought" || second.Parts[0].Data != "" {
			t.Fatalf("string reasoning part = %#v", second.Parts)
		}
	})

	t.Run("response carries reasoning_content", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
			return types.ModelResponse{Content: "answer", Reasoning: "visible thoughts", CreatedAt: testNow}, nil
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": "think"}]
		}`)
		requireRelayStatus(t, recorder, http.StatusOK)
		response := decodeOpenAICompletionResponse(t, recorder)
		if response.Choices[0].Message.ReasoningContent != "visible thoughts" {
			t.Fatalf("reasoning_content = %q", response.Choices[0].Message.ReasoningContent)
		}
	})
}

func TestOpenAIChatCompletionsStreamingSSE(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.completeStream = func(_ types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
		events := []types.ModelStreamEvent{
			{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "think"},
			{Type: types.ModelStreamEventContentDelta, ContentDelta: "Hel"},
			{Type: types.ModelStreamEventContentDelta, ContentDelta: "lo"},
			{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolCallID: "call-1", ToolName: "lookup", ToolArgumentsDelta: `{"q":`},
			{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolArgumentsDelta: `"x"}`},
		}
		for _, event := range events {
			if err := onEvent(event); err != nil {
				return types.ModelResponse{}, err
			}
		}
		return types.ModelResponse{
			Content:     "Hello",
			ToolIntents: []types.ToolIntent{{ID: "call-1", ToolName: "lookup", Arguments: map[string]any{"q": "x"}}},
			Usage:       &types.TokenUsage{InputTokens: relayIntPtr(3), OutputTokens: relayIntPtr(4)},
			CreatedAt:   testNow,
		}, nil
	}

	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "stream"}],
		"stream": true,
		"stream_options": {"include_usage": true}
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	header := recorder.Header()
	if contentType := header.Get("Content-Type"); contentType != "text/event-stream" {
		t.Fatalf("Content-Type = %q", contentType)
	}
	if header.Get("Cache-Control") != "no-cache" || header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("SSE headers = %#v", header)
	}

	if len(providers.streamRequests) != 1 {
		t.Fatalf("CompleteStream calls = %d, want 1", len(providers.streamRequests))
	}
	request := providers.streamRequests[0]
	if !request.Stream || request.Coordinate != openAIExposedCoordinate() {
		t.Fatalf("stream request = %#v", request)
	}

	payloads := openAISSEPayloads(t, recorder.Body.String())
	if payloads[len(payloads)-1] != "[DONE]" {
		t.Fatalf("last payload = %q, want [DONE]", payloads[len(payloads)-1])
	}
	chunks := decodeOpenAIStreamChunks(t, payloads)
	if len(chunks) != 7 {
		t.Fatalf("stream chunks = %d, want 7: %#v", len(chunks), payloads)
	}
	for _, chunk := range chunks {
		requireStreamChunkShape(t, chunk)
		if chunks[0].ID != chunk.ID {
			t.Fatalf("chunk ids diverge: %q vs %q", chunks[0].ID, chunk.ID)
		}
	}

	first := chunks[0].Choices[0].Delta
	if first.Role != "assistant" || first.ReasoningContent == nil || *first.ReasoningContent != "think" {
		t.Fatalf("first delta = %#v", first)
	}
	second := chunks[1].Choices[0].Delta
	if second.Role != "" || second.Content == nil || *second.Content != "Hel" {
		t.Fatalf("second delta = %#v", second)
	}
	if third := chunks[2].Choices[0].Delta; third.Content == nil || *third.Content != "lo" {
		t.Fatalf("third delta = %#v", third)
	}
	toolStart := chunks[3].Choices[0].Delta.ToolCalls
	if len(toolStart) != 1 || toolStart[0].Index == nil || *toolStart[0].Index != 0 {
		t.Fatalf("tool start delta = %#v", toolStart)
	}
	if toolStart[0].ID != "call-1" || toolStart[0].Type != "function" || toolStart[0].Function == nil {
		t.Fatalf("tool start call = %#v", toolStart[0])
	}
	if toolStart[0].Function.Name != "lookup" || toolStart[0].Function.Arguments != `{"q":` {
		t.Fatalf("tool start function = %#v", toolStart[0].Function)
	}
	toolRest := chunks[4].Choices[0].Delta.ToolCalls
	if len(toolRest) != 1 || toolRest[0].ID != "" || toolRest[0].Function == nil || toolRest[0].Function.Arguments != `"x"}` {
		t.Fatalf("tool rest call = %#v", toolRest)
	}
	finish := chunks[5].Choices[0]
	if finish.FinishReason == nil || *finish.FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %v", finish.FinishReason)
	}
	usageChunk := chunks[6]
	if len(usageChunk.Choices) != 0 || usageChunk.Usage == nil {
		t.Fatalf("usage chunk = %#v", usageChunk)
	}
	if usageChunk.Usage.PromptTokens != 3 || usageChunk.Usage.CompletionTokens != 4 || usageChunk.Usage.TotalTokens != 7 {
		t.Fatalf("usage = %#v", usageChunk.Usage)
	}
}

func TestOpenAIChatCompletionsStreamingFallbackToolDeltas(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.completeStream = func(_ types.ModelRequest, _ types.ModelStreamHandler) (types.ModelResponse, error) {
		return types.ModelResponse{
			Content: "late content",
			ToolIntents: []types.ToolIntent{
				{ID: "call-a", ToolName: "first", Arguments: map[string]any{"a": 1}},
				{ID: "call-b", ToolName: "second", Raw: `{"b":2}`},
			},
		}, nil
	}

	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "stream"}],
		"stream": true
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	payloads := openAISSEPayloads(t, recorder.Body.String())
	if payloads[len(payloads)-1] != "[DONE]" {
		t.Fatalf("last payload = %q, want [DONE]", payloads[len(payloads)-1])
	}
	chunks := decodeOpenAIStreamChunks(t, payloads)
	if len(chunks) != 5 {
		t.Fatalf("stream chunks = %d, want 5: %#v", len(chunks), payloads)
	}
	roleDelta := chunks[0].Choices[0].Delta
	if roleDelta.Role != "assistant" {
		t.Fatalf("role delta = %#v", roleDelta)
	}
	contentDelta := chunks[1].Choices[0].Delta
	if contentDelta.Content == nil || *contentDelta.Content != "late content" {
		t.Fatalf("content delta = %#v", contentDelta)
	}
	for index, expectation := range []struct {
		id        string
		name      string
		arguments string
	}{
		{id: "call-a", name: "first", arguments: `{"a":1}`},
		{id: "call-b", name: "second", arguments: `{"b":2}`},
	} {
		calls := chunks[2+index].Choices[0].Delta.ToolCalls
		if len(calls) != 1 || calls[0].Index == nil || *calls[0].Index != index {
			t.Fatalf("tool delta[%d] = %#v", index, calls)
		}
		if calls[0].ID != expectation.id || calls[0].Type != "function" || calls[0].Function == nil {
			t.Fatalf("tool delta[%d] call = %#v", index, calls[0])
		}
		if calls[0].Function.Name != expectation.name || calls[0].Function.Arguments != expectation.arguments {
			t.Fatalf("tool delta[%d] function = %#v", index, calls[0].Function)
		}
	}
	finish := chunks[4].Choices[0]
	if finish.FinishReason == nil || *finish.FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %v", finish.FinishReason)
	}
}

func TestOpenAIChatCompletionsStreamingFailsBeforeCommit(t *testing.T) {
	t.Run("unknown model stays http 404", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.completeStream = func(types.ModelRequest, types.ModelStreamHandler) (types.ModelResponse, error) {
			return types.ModelResponse{}, errors.New("CompleteStream must not be called")
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/missing",
			"messages": [{"role": "user", "content": "stream"}],
			"stream": true
		}`)
		requireRelayStatus(t, recorder, http.StatusNotFound)
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		envelope := decodeOpenAIErrorEnvelope(t, recorder)
		requireOpenAIErrorType(t, envelope, "not_found_error", "model_not_found")
		if strings.Contains(recorder.Body.String(), "data: ") {
			t.Fatalf("body must not contain SSE events: %q", recorder.Body.String())
		}
	})

	t.Run("upstream connect failure stays http 502", func(t *testing.T) {
		relay, providers := newOpenAIRelayForTest(t)
		providers.completeStream = func(types.ModelRequest, types.ModelStreamHandler) (types.ModelResponse, error) {
			return types.ModelResponse{}, apperrors.New("model-provider-system", codeProviderNetworkFailed, "dial failed")
		}
		recorder := performOpenAIChatCompletions(t, relay, `{
			"model": "provider/OpenAI/gpt-test",
			"messages": [{"role": "user", "content": "stream"}],
			"stream": true
		}`)
		requireRelayStatus(t, recorder, http.StatusBadGateway)
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		envelope := decodeOpenAIErrorEnvelope(t, recorder)
		requireOpenAIErrorType(t, envelope, "api_error", "upstream_error")
		if envelope.Error.Message != "dial failed" {
			t.Fatalf("message = %q", envelope.Error.Message)
		}
		if strings.Contains(recorder.Body.String(), "data: ") {
			t.Fatalf("body must not contain SSE events: %q", recorder.Body.String())
		}
	})
}

func TestOpenAIChatCompletionsStreamingFailsMidStream(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.completeStream = func(_ types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
		if err := onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventContentDelta, ContentDelta: "partial"}); err != nil {
			return types.ModelResponse{}, err
		}
		return types.ModelResponse{}, apperrors.New("model-provider-system", codeProviderNetworkFailed, "stream broke")
	}

	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "stream"}],
		"stream": true
	}`)
	requireRelayStatus(t, recorder, http.StatusOK)
	if contentType := recorder.Header().Get("Content-Type"); contentType != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", contentType)
	}
	payloads := openAISSEPayloads(t, recorder.Body.String())
	if len(payloads) != 2 {
		t.Fatalf("SSE payloads = %#v, want 2", payloads)
	}
	var delta openAIStreamChunk
	if err := json.Unmarshal([]byte(payloads[0]), &delta); err != nil {
		t.Fatalf("decode content chunk: %v", err)
	}
	if delta.Choices[0].Delta.Content == nil || *delta.Choices[0].Delta.Content != "partial" {
		t.Fatalf("content chunk = %#v", delta)
	}
	var errorEvent openAIErrorResponse
	if err := json.Unmarshal([]byte(payloads[1]), &errorEvent); err != nil {
		t.Fatalf("decode error event: %v", err)
	}
	if errorEvent.Error.Message != "stream broke" || errorEvent.Error.Type != "api_error" {
		t.Fatalf("error event = %#v", errorEvent.Error)
	}
	requireOpenAIErrorType(t, errorEvent, "api_error", "upstream_error")
	if strings.Contains(recorder.Body.String(), "[DONE]") {
		t.Fatalf("mid-stream failure must not emit [DONE]: %q", recorder.Body.String())
	}
}

func TestOpenAIChatCompletionsNonStreamingUpstreamError(t *testing.T) {
	relay, providers := newOpenAIRelayForTest(t)
	providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
		return types.ModelResponse{}, apperrors.New("model-provider-system", codeProviderNetworkFailed, "dial failed")
	}
	recorder := performOpenAIChatCompletions(t, relay, `{
		"model": "provider/OpenAI/gpt-test",
		"messages": [{"role": "user", "content": "hi"}]
	}`)
	requireRelayStatus(t, recorder, http.StatusBadGateway)
	envelope := decodeOpenAIErrorEnvelope(t, recorder)
	requireOpenAIErrorType(t, envelope, "api_error", "upstream_error")
}

func TestOpenAIChatCompletionsRejectsInvalidRequests(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantStatus  int
		wantType    string
		wantCode    string
		wantMessage string
	}{
		{
			name:        "invalid json",
			body:        `{"model":`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "invalid JSON request body",
		},
		{
			name:        "empty model",
			body:        `{"model": "", "messages": [{"role": "user", "content": "hi"}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantCode:    "missing_model",
			wantMessage: "model is required",
		},
		{
			name:        "unknown model",
			body:        `{"model": "provider/OpenAI/missing", "messages": [{"role": "user", "content": "hi"}]}`,
			wantStatus:  http.StatusNotFound,
			wantType:    "not_found_error",
			wantCode:    "model_not_found",
			wantMessage: "model not found",
		},
		{
			name:        "empty messages",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": []}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "messages are required",
		},
		{
			name:        "unknown role",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "robot", "content": "hi"}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "unsupported message role",
		},
		{
			name:        "unknown content block",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": [{"type": "audio", "text": "hi"}]}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "unsupported message content block type",
		},
		{
			name:        "empty image url",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": [{"type": "image_url", "image_url": {"url": ""}}]}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: openAIImageURLUnsupportedMessage,
		},
		{
			name:        "unsupported image media type",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": [{"type": "image_url", "image_url": "data:image/svg+xml;base64,AAAA"}]}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: openAIImageURLUnsupportedMessage,
		},
		{
			name:        "non positive max tokens",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "max_tokens": 0}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "max_tokens must be greater than zero",
		},
		{
			name:        "invalid stop type",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "stop": 42}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "stop must be a string or an array of strings",
		},
		{
			name:        "unknown tool_choice string",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "tool_choice": "sometimes"}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "unsupported tool_choice",
		},
		{
			name:        "tool_choice function without name",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "tool_choice": {"type": "function", "function": {"name": ""}}}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "tool_choice function.name is required",
		},
		{
			name:        "tool without name",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "tools": [{"type": "function", "function": {"name": ""}}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "tools require function.name",
		},
		{
			name:        "unsupported tool type",
			body:        `{"model": "provider/OpenAI/gpt-test", "messages": [{"role": "user", "content": "hi"}], "tools": [{"type": "web_search", "function": {"name": "search"}}]}`,
			wantStatus:  http.StatusBadRequest,
			wantType:    "invalid_request_error",
			wantMessage: "unsupported tool type",
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			relay, providers := newOpenAIRelayForTest(t)
			providers.complete = func(types.ModelRequest) (types.ModelResponse, error) {
				return types.ModelResponse{}, errors.New("Complete must not be called")
			}
			recorder := performOpenAIChatCompletions(t, relay, scenario.body)
			requireRelayStatus(t, recorder, scenario.wantStatus)
			envelope := decodeOpenAIErrorEnvelope(t, recorder)
			requireOpenAIErrorType(t, envelope, scenario.wantType, scenario.wantCode)
			if !strings.Contains(envelope.Error.Message, scenario.wantMessage) {
				t.Fatalf("message = %q, want it to contain %q", envelope.Error.Message, scenario.wantMessage)
			}
		})
	}
}
