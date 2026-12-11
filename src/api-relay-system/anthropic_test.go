package apirelay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"eucli-box/pkg/types"
)

const anthropicTestModelID = "group/Claude/claude-test"

// anthropicFakeProvider 是 Anthropic 中转测试用的模型供应系统：
// 目录固定暴露一个模型组模型，同时记录收到的请求并回放预设响应/事件。
type anthropicFakeProvider struct {
	groups    []types.ModelGroup
	summaries []types.ProviderSummary
	providers map[string]types.Provider

	completeRequest  types.ModelRequest
	completeResponse types.ModelResponse
	completeErr      error

	streamRequest  types.ModelRequest
	streamEvents   []types.ModelStreamEvent
	streamResponse types.ModelResponse
	streamErr      error
}

func (f *anthropicFakeProvider) ListProviders(context.Context) ([]types.ProviderSummary, error) {
	return f.summaries, nil
}

func (f *anthropicFakeProvider) LoadProvider(_ context.Context, providerID string) (types.Provider, error) {
	return f.providers[providerID], nil
}

func (f *anthropicFakeProvider) LoadModelGroups(context.Context) ([]types.ModelGroup, error) {
	return f.groups, nil
}

func (f *anthropicFakeProvider) Complete(_ context.Context, request types.ModelRequest) (types.ModelResponse, error) {
	f.completeRequest = request
	return f.completeResponse, f.completeErr
}

func (f *anthropicFakeProvider) CompleteStream(_ context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
	f.streamRequest = request
	for _, event := range f.streamEvents {
		if onEvent == nil {
			continue
		}
		if err := onEvent(event); err != nil {
			return types.ModelResponse{}, err
		}
	}
	return f.streamResponse, f.streamErr
}

func anthropicFakeFixture() *anthropicFakeProvider {
	return &anthropicFakeProvider{
		groups: []types.ModelGroup{{
			ID:   "group-claude",
			Name: "Claude",
			Models: []types.ModelGroupModel{{
				ID:      "claude-test",
				Members: []types.ModelGroupMember{{ProviderID: "provider-test", ModelID: "claude-test"}},
			}},
		}},
		summaries: []types.ProviderSummary{{ID: "provider-test"}},
		providers: map[string]types.Provider{
			"provider-test": {
				ID:   "provider-test",
				Name: "TestProvider",
				RegisteredModels: []types.ProviderRegisteredModel{
					{ID: "claude-test", SourceModelID: "claude-test"},
				},
			},
		},
	}
}

func postAnthropicMessages(t *testing.T, relay *system, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	relay.HandleAnthropicMessages(recorder, request)
	return recorder
}

func anthropicIntPointer(value int) *int {
	return &value
}

type anthropicTestMessageResponse struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	Role         string           `json:"role"`
	Model        string           `json:"model"`
	Content      []map[string]any `json:"content"`
	StopReason   string           `json:"stop_reason"`
	StopSequence *string          `json:"stop_sequence"`
	Usage        struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func decodeAnthropicMessageResponse(t *testing.T, recorder *httptest.ResponseRecorder) anthropicTestMessageResponse {
	t.Helper()
	var response anthropicTestMessageResponse
	decodeJSONResponse(t, recorder, &response)
	return response
}

func requireAnthropicError(t *testing.T, recorder *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, status, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
	var body map[string]any
	decodeJSONResponse(t, recorder, &body)
	if body["type"] != "error" {
		t.Fatalf("error body = %#v", body)
	}
	errorBody, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("error body = %#v", body)
	}
	if message, _ := errorBody["message"].(string); strings.TrimSpace(message) == "" {
		t.Fatalf("error message is empty: %#v", body)
	}
	return errorBody
}

func TestAnthropicHandleMessagesBasicConversation(t *testing.T) {
	t.Run("array system with tools and response assembly", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.completeResponse = types.ModelResponse{
			ID:      "msg_upstream",
			Content: "I am fine, thank you!",
			Usage:   &types.TokenUsage{InputTokens: anthropicIntPointer(12), OutputTokens: anthropicIntPointer(7)},
		}
		relay := newRelayForTest(t, providers)
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 512,
			"system": [
				{"type": "text", "text": "You are helpful.", "cache_control": {"type": "ephemeral"}},
				{"type": "text", "text": " Be brief."}
			],
			"messages": [
				{"role": "user", "content": "Hello"},
				{"role": "assistant", "content": [{"type": "text", "text": "Hi there"}]},
				{"role": "user", "content": [{"type": "text", "text": "How are you?"}]}
			],
			"tools": [{
				"name": "lookup",
				"description": "Look things up",
				"input_schema": {"type": "object", "properties": {"q": {"type": "string"}}}
			}],
			"tool_choice": {"type": "auto"},
			"temperature": 0.5,
			"top_p": 0.9,
			"stop_sequences": ["STOP"],
			"stream": false
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		request := providers.completeRequest
		wantCoordinate := types.ModelCoordinate{
			Kind:    types.ModelCoordinateKindGroup,
			GroupID: "group-claude",
			ModelID: "claude-test",
		}
		if request.Coordinate != wantCoordinate {
			t.Fatalf("Coordinate = %#v, want %#v", request.Coordinate, wantCoordinate)
		}
		if request.Stream {
			t.Fatal("Stream = true, want false")
		}
		if request.MaxTokens == nil || *request.MaxTokens != 512 {
			t.Fatalf("MaxTokens = %v, want 512", request.MaxTokens)
		}
		if len(request.Stop) != 1 || request.Stop[0] != "STOP" {
			t.Fatalf("Stop = %#v, want [STOP]", request.Stop)
		}
		if request.Temperature == nil || *request.Temperature != 0.5 {
			t.Fatalf("Temperature = %v, want 0.5", request.Temperature)
		}
		if request.TopP == nil || *request.TopP != 0.9 {
			t.Fatalf("TopP = %v, want 0.9", request.TopP)
		}
		if !request.RawTools {
			t.Fatal("RawTools = false, want true")
		}
		if len(request.Tools) != 1 || request.Tools[0].ID != "lookup" || request.Tools[0].Name != "lookup" {
			t.Fatalf("Tools = %#v", request.Tools)
		}
		if request.Tools[0].Description != "Look things up" || request.Tools[0].InputSchema == nil {
			t.Fatalf("Tool definition = %#v", request.Tools[0])
		}
		if request.ToolChoice == nil || request.ToolChoice.Mode != types.ModelToolChoiceAuto {
			t.Fatalf("ToolChoice = %#v", request.ToolChoice)
		}
		if len(request.Messages) != 4 {
			t.Fatalf("Messages length = %d, want 4: %#v", len(request.Messages), request.Messages)
		}
		assertPromptMessage(t, 0, request.Messages[0], "system", "You are helpful. Be brief.")
		assertPromptMessage(t, 1, request.Messages[1], "user", "Hello")
		assertPromptMessage(t, 2, request.Messages[2], "assistant", "Hi there")
		assertPromptMessage(t, 3, request.Messages[3], "user", "How are you?")

		response := decodeAnthropicMessageResponse(t, recorder)
		if response.ID != "msg_upstream" || response.Type != "message" || response.Role != "assistant" {
			t.Fatalf("response = %#v", response)
		}
		if response.Model != anthropicTestModelID {
			t.Fatalf("response.Model = %q, want %q", response.Model, anthropicTestModelID)
		}
		if response.StopReason != "end_turn" || response.StopSequence != nil {
			t.Fatalf("stop = %q/%v, want end_turn/null", response.StopReason, response.StopSequence)
		}
		if response.Usage.InputTokens != 12 || response.Usage.OutputTokens != 7 {
			t.Fatalf("usage = %#v", response.Usage)
		}
		if len(response.Content) != 1 || response.Content[0]["type"] != "text" || response.Content[0]["text"] != "I am fine, thank you!" {
			t.Fatalf("content = %#v", response.Content)
		}
	})

	t.Run("string system", func(t *testing.T) {
		providers := anthropicFakeFixture()
		relay := newRelayForTest(t, providers)
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 64,
			"system": "Be nice",
			"messages": [{"role": "user", "content": "hi"}]
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		messages := providers.completeRequest.Messages
		if len(messages) != 2 {
			t.Fatalf("Messages length = %d, want 2: %#v", len(messages), messages)
		}
		assertPromptMessage(t, 0, messages[0], "system", "Be nice")
	})

	t.Run("max_tokens must be positive", func(t *testing.T) {
		for _, maxTokens := range []int{0, -3} {
			providers := anthropicFakeFixture()
			relay := newRelayForTest(t, providers)
			body := fmt.Sprintf(`{
				"model": %q,
				"max_tokens": %d,
				"messages": [{"role": "user", "content": "hi"}]
			}`, anthropicTestModelID, maxTokens)
			recorder := postAnthropicMessages(t, relay, body)
			errorBody := requireAnthropicError(t, recorder, http.StatusBadRequest)
			if errorBody["message"] != "max_tokens must be greater than 0" {
				t.Fatalf("error message = %v", errorBody["message"])
			}
			if errorBody["type"] != "invalid_request_error" {
				t.Fatalf("error type = %v", errorBody["type"])
			}
			if len(providers.completeRequest.Messages) != 0 {
				t.Fatal("Complete must not be called for an invalid max_tokens")
			}
		}
	})
}

func assertPromptMessage(t *testing.T, index int, message types.PromptMessage, role string, content string) {
	t.Helper()
	if message.Role != role || message.Content != content {
		t.Fatalf("Messages[%d] = %q/%q, want %q/%q", index, message.Role, message.Content, role, content)
	}
}

func TestAnthropicHandleMessagesImageConversion(t *testing.T) {
	t.Run("base64 image", func(t *testing.T) {
		providers := anthropicFakeFixture()
		relay := newRelayForTest(t, providers)
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [{"role": "user", "content": [
				{"type": "text", "text": "What is this?"},
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "aGVsbG8="}}
			]}]
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		messages := providers.completeRequest.Messages
		if len(messages) != 1 {
			t.Fatalf("Messages length = %d, want 1", len(messages))
		}
		if messages[0].Content != "What is this?" {
			t.Fatalf("Content = %q", messages[0].Content)
		}
		if len(messages[0].Images) != 1 {
			t.Fatalf("Images = %#v", messages[0].Images)
		}
		if want := "data:image/png;base64,aGVsbG8="; messages[0].Images[0].DataURL != want {
			t.Fatalf("DataURL = %q, want %q", messages[0].Images[0].DataURL, want)
		}
	})

	t.Run("non base64 source is rejected", func(t *testing.T) {
		providers := anthropicFakeFixture()
		relay := newRelayForTest(t, providers)
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [{"role": "user", "content": [
				{"type": "image", "source": {"type": "url", "url": "https://example.com/a.png"}}
			]}]
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		requireAnthropicError(t, recorder, http.StatusBadRequest)
	})
}

func TestAnthropicHandleMessagesToolChoiceAndResponse(t *testing.T) {
	cases := []struct {
		name     string
		choice   string
		wantMode string
		wantName string
	}{
		{name: "auto", choice: `{"type": "auto"}`, wantMode: types.ModelToolChoiceAuto},
		{name: "none", choice: `{"type": "none"}`, wantMode: types.ModelToolChoiceNone},
		{name: "any", choice: `{"type": "any"}`, wantMode: types.ModelToolChoiceAny},
		{name: "tool", choice: `{"type": "tool", "name": "lookup"}`, wantMode: types.ModelToolChoiceTool, wantName: "lookup"},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			providers := anthropicFakeFixture()
			providers.completeResponse = types.ModelResponse{
				ID: "msg_tool",
				ToolIntents: []types.ToolIntent{{
					ID:        "toolu_1",
					ToolName:  "lookup",
					Arguments: map[string]any{"q": "x"},
				}},
			}
			relay := newRelayForTest(t, providers)
			body := fmt.Sprintf(`{
				"model": %q,
				"max_tokens": 128,
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{"name": "lookup", "description": "d", "input_schema": {"type": "object"}}],
				"tool_choice": %s
			}`, anthropicTestModelID, scenario.choice)
			recorder := postAnthropicMessages(t, relay, body)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
			}
			choice := providers.completeRequest.ToolChoice
			if choice == nil || choice.Mode != scenario.wantMode || choice.ToolName != scenario.wantName {
				t.Fatalf("ToolChoice = %#v, want mode %q name %q", choice, scenario.wantMode, scenario.wantName)
			}
			response := decodeAnthropicMessageResponse(t, recorder)
			if response.StopReason != "tool_use" {
				t.Fatalf("StopReason = %q, want tool_use", response.StopReason)
			}
			if len(response.Content) != 1 || response.Content[0]["type"] != "tool_use" {
				t.Fatalf("content = %#v", response.Content)
			}
			if response.Content[0]["id"] != "toolu_1" || response.Content[0]["name"] != "lookup" {
				t.Fatalf("tool_use block = %#v", response.Content[0])
			}
			input, ok := response.Content[0]["input"].(map[string]any)
			if !ok || input["q"] != "x" {
				t.Fatalf("tool_use input = %#v", response.Content[0]["input"])
			}
		})
	}
}

func TestAnthropicHandleMessagesToolResultHistory(t *testing.T) {
	providers := anthropicFakeFixture()
	providers.completeResponse = types.ModelResponse{ID: "msg_final", Content: "All done"}
	relay := newRelayForTest(t, providers)
	body := fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 256,
		"messages": [
			{"role": "user", "content": "Please look these up"},
			{"role": "assistant", "content": [
				{"type": "thinking", "thinking": "plan the calls", "signature": "sig-plan"},
				{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {"q": "a"}},
				{"type": "tool_use", "id": "toolu_2", "name": "lookup", "input": {"q": "b"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": "first result", "is_error": true},
				{"type": "tool_result", "tool_use_id": "toolu_2", "content": [
					{"type": "text", "text": "second result "},
					{"type": "image", "source": {"type": "base64", "media_type": "image/jpeg", "data": "aW1n"}}
				]},
				{"type": "text", "text": "Continue please"}
			]}
		]
	}`, anthropicTestModelID)
	recorder := postAnthropicMessages(t, relay, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	messages := providers.completeRequest.Messages
	if len(messages) != 3 {
		t.Fatalf("Messages length = %d, want 3: %#v", len(messages), messages)
	}
	assistant := messages[1]
	if assistant.Role != "assistant" || assistant.Content != "" {
		t.Fatalf("assistant message = %#v", assistant)
	}
	if len(assistant.Parts) != 3 {
		t.Fatalf("assistant Parts length = %d, want 3: %#v", len(assistant.Parts), assistant.Parts)
	}
	reasoning := assistant.Parts[0]
	if reasoning.Type != "reasoning" || reasoning.Source != "an" || reasoning.Text != "plan the calls" || reasoning.Signature != "sig-plan" {
		t.Fatalf("reasoning part = %#v", reasoning)
	}
	firstResult := assistant.Parts[1].Result
	if firstResult == nil {
		t.Fatal("first tool result is nil")
	}
	if firstResult.ActionID != "toolu_1" || firstResult.ToolName != "lookup" || firstResult.Status != types.ToolStatusFailed {
		t.Fatalf("first tool result = %#v", firstResult)
	}
	if firstResult.Content != "first result" || !firstResult.RawContent {
		t.Fatalf("first tool result content = %#v", firstResult)
	}
	secondResult := assistant.Parts[2].Result
	if secondResult == nil {
		t.Fatal("second tool result is nil")
	}
	if secondResult.ActionID != "toolu_2" || secondResult.Status != types.ToolStatusSuccess {
		t.Fatalf("second tool result = %#v", secondResult)
	}
	if secondResult.Content != "second result " || !secondResult.RawContent {
		t.Fatalf("second tool result content = %#v", secondResult)
	}
	if len(assistant.ToolImages) != 1 {
		t.Fatalf("ToolImages = %#v", assistant.ToolImages)
	}
	image := assistant.ToolImages[0]
	if image.CallID != "toolu_2" || image.AttachmentID != "img-1" || image.DataURL != "data:image/jpeg;base64,aW1n" {
		t.Fatalf("tool image = %#v", image)
	}
	assertPromptMessage(t, 2, messages[2], "user", "Continue please")
}

func TestAnthropicHandleMessagesRejectsInvalidToolFlows(t *testing.T) {
	cases := []struct {
		name            string
		messages        string
		wantMessagePart string
	}{
		{
			name: "missing tool result",
			messages: `[
				{"role": "user", "content": "hi"},
				{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {}}]},
				{"role": "user", "content": "never mind"}
			]`,
			wantMessagePart: "assistant tool_use missing corresponding tool_result",
		},
		{
			name:            "orphan tool result",
			messages:        `[{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "x"}]}]`,
			wantMessagePart: "tool_result does not match",
		},
		{
			name:     "tool use in user message",
			messages: `[{"role": "user", "content": [{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {}}]}]`,
		},
		{
			name:     "tool result in assistant message",
			messages: `[{"role": "assistant", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "x"}]}]`,
		},
		{
			name:     "unknown block type",
			messages: `[{"role": "user", "content": [{"type": "video", "source": {"type": "base64"}}]}]`,
		},
		{
			name:     "unknown role",
			messages: `[{"role": "system", "content": "x"}]`,
		},
		{
			name:     "empty messages",
			messages: `[]`,
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			relay := newRelayForTest(t, anthropicFakeFixture())
			body := fmt.Sprintf(`{"model": %q, "max_tokens": 64, "messages": %s}`, anthropicTestModelID, scenario.messages)
			recorder := postAnthropicMessages(t, relay, body)
			errorBody := requireAnthropicError(t, recorder, http.StatusBadRequest)
			if scenario.wantMessagePart == "" {
				return
			}
			message, _ := errorBody["message"].(string)
			if !strings.Contains(message, scenario.wantMessagePart) {
				t.Fatalf("error message = %q, want it to contain %q", message, scenario.wantMessagePart)
			}
		})
	}

	t.Run("non text system block", func(t *testing.T) {
		relay := newRelayForTest(t, anthropicFakeFixture())
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 64,
			"system": [{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "aA=="}}],
			"messages": [{"role": "user", "content": "hi"}]
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		requireAnthropicError(t, recorder, http.StatusBadRequest)
	})
}

func TestAnthropicHandleMessagesReasoningParameters(t *testing.T) {
	cases := []struct {
		name         string
		extra        string
		wantStatus   int
		wantEffort   types.ReasoningEffort
		wantDisabled bool
	}{
		{
			name:         "disabled",
			extra:        `"thinking": {"type": "disabled"}`,
			wantStatus:   http.StatusOK,
			wantDisabled: true,
		},
		{
			name:       "adaptive with effort",
			extra:      `"thinking": {"type": "adaptive"}, "output_config": {"effort": "high"}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortHigh,
		},
		{
			name:       "adaptive default effort",
			extra:      `"thinking": {"type": "adaptive"}`,
			wantStatus: http.StatusOK,
			wantEffort: types.DefaultReasoningEffort,
		},
		{
			name:       "enabled budget 1000",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 1000}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortLow,
		},
		{
			name:       "enabled budget 2000",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 2000}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortMedium,
		},
		{
			name:       "enabled budget 3000",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 3000}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortHigh,
		},
		{
			name:       "enabled budget 4000",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 4000}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortXHigh,
		},
		{
			name:       "enabled budget 5000",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 5000}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortMax,
		},
		{
			name:       "output config only",
			extra:      `"output_config": {"effort": "xhigh"}`,
			wantStatus: http.StatusOK,
			wantEffort: types.ReasoningEffortXHigh,
		},
		{
			name:       "enabled with zero budget",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": 0}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "enabled with negative budget",
			extra:      `"thinking": {"type": "enabled", "budget_tokens": -1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid effort",
			extra:      `"thinking": {"type": "adaptive"}, "output_config": {"effort": "extreme"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown thinking type",
			extra:      `"thinking": {"type": "mystery"}`,
			wantStatus: http.StatusBadRequest,
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			providers := anthropicFakeFixture()
			relay := newRelayForTest(t, providers)
			body := fmt.Sprintf(`{
				"model": %q,
				"max_tokens": 128,
				"messages": [{"role": "user", "content": "hi"}],
				%s
			}`, anthropicTestModelID, scenario.extra)
			recorder := postAnthropicMessages(t, relay, body)
			if scenario.wantStatus != http.StatusOK {
				requireAnthropicError(t, recorder, scenario.wantStatus)
				return
			}
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
			}
			request := providers.completeRequest
			if request.ReasoningEffort != scenario.wantEffort {
				t.Fatalf("ReasoningEffort = %q, want %q", request.ReasoningEffort, scenario.wantEffort)
			}
			if request.DisableReasoning != scenario.wantDisabled {
				t.Fatalf("DisableReasoning = %v, want %v", request.DisableReasoning, scenario.wantDisabled)
			}
		})
	}
}

func TestAnthropicHandleMessagesReasoningHistoryAndResponseBlocks(t *testing.T) {
	t.Run("history thinking parts", func(t *testing.T) {
		providers := anthropicFakeFixture()
		relay := newRelayForTest(t, providers)
		body := fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [
				{"role": "user", "content": "hi"},
				{"role": "assistant", "content": [
					{"type": "thinking", "thinking": "my thoughts", "signature": "sig-abc"},
					{"type": "redacted_thinking", "data": "encrypted-blob"},
					{"type": "text", "text": "answer"}
				]}
			]
		}`, anthropicTestModelID)
		recorder := postAnthropicMessages(t, relay, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		messages := providers.completeRequest.Messages
		if len(messages) != 2 {
			t.Fatalf("Messages length = %d, want 2", len(messages))
		}
		assistant := messages[1]
		if assistant.Content != "answer" || len(assistant.Parts) != 2 {
			t.Fatalf("assistant message = %#v", assistant)
		}
		if assistant.Parts[0].Type != "reasoning" || assistant.Parts[0].Source != "an" ||
			assistant.Parts[0].Text != "my thoughts" || assistant.Parts[0].Signature != "sig-abc" {
			t.Fatalf("thinking part = %#v", assistant.Parts[0])
		}
		if assistant.Parts[1].Type != "reasoning" || assistant.Parts[1].Source != "an" || assistant.Parts[1].Data != "encrypted-blob" {
			t.Fatalf("redacted thinking part = %#v", assistant.Parts[1])
		}
	})

	t.Run("response thinking block", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.completeResponse = types.ModelResponse{
			Reasoning:          "resp-thought",
			ReasoningSignature: "resp-sig",
			ReasoningSource:    "an",
			Content:            "final answer",
		}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [{"role": "user", "content": "hi"}]
		}`, anthropicTestModelID))
		response := decodeAnthropicMessageResponse(t, recorder)
		if len(response.Content) != 2 {
			t.Fatalf("content = %#v", response.Content)
		}
		thinking := response.Content[0]
		if thinking["type"] != "thinking" || thinking["thinking"] != "resp-thought" || thinking["signature"] != "resp-sig" {
			t.Fatalf("thinking block = %#v", thinking)
		}
		if response.Content[1]["type"] != "text" || response.Content[1]["text"] != "final answer" {
			t.Fatalf("text block = %#v", response.Content[1])
		}
	})

	t.Run("empty response falls back to an empty text block", func(t *testing.T) {
		providers := anthropicFakeFixture()
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [{"role": "user", "content": "hi"}]
		}`, anthropicTestModelID))
		response := decodeAnthropicMessageResponse(t, recorder)
		if !strings.HasPrefix(response.ID, "msg-") {
			t.Fatalf("generated id = %q, want msg- prefix", response.ID)
		}
		if len(response.Content) != 1 || response.Content[0]["type"] != "text" || response.Content[0]["text"] != "" {
			t.Fatalf("content = %#v", response.Content)
		}
		if response.StopReason != "end_turn" {
			t.Fatalf("StopReason = %q, want end_turn", response.StopReason)
		}
		if response.Usage.InputTokens != 0 || response.Usage.OutputTokens != 0 {
			t.Fatalf("usage = %#v, want zero", response.Usage)
		}
	})

	t.Run("response redacted thinking block", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.completeResponse = types.ModelResponse{
			ReasoningSource: "an",
			ReasoningData:   "opaque",
		}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 128,
			"messages": [{"role": "user", "content": "hi"}]
		}`, anthropicTestModelID))
		response := decodeAnthropicMessageResponse(t, recorder)
		if len(response.Content) != 1 {
			t.Fatalf("content = %#v, want only the redacted thinking block", response.Content)
		}
		if response.Content[0]["type"] != "redacted_thinking" || response.Content[0]["data"] != "opaque" {
			t.Fatalf("redacted block = %#v", response.Content[0])
		}
	})
}

// ----- 流式 SSE -----

type anthropicParsedSSEEvent struct {
	Event string
	Data  map[string]any
}

func parseAnthropicSSE(t *testing.T, recorder *httptest.ResponseRecorder) []anthropicParsedSSEEvent {
	t.Helper()
	chunks := strings.Split(recorder.Body.String(), "\n\n")
	events := make([]anthropicParsedSSEEvent, 0, len(chunks))
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		event := anthropicParsedSSEEvent{}
		for _, line := range strings.Split(chunk, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				event.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				raw := strings.TrimPrefix(line, "data: ")
				if err := json.Unmarshal([]byte(raw), &event.Data); err != nil {
					t.Fatalf("decode SSE data %q: %v", raw, err)
				}
			}
		}
		events = append(events, event)
	}
	return events
}

func requireSSEEventNames(t *testing.T, events []anthropicParsedSSEEvent, want []string) {
	t.Helper()
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.Event)
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("SSE events = %v, want %v", names, want)
	}
}

func TestAnthropicStreamingFullEventSequence(t *testing.T) {
	providers := anthropicFakeFixture()
	providers.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "Let me think", Reasoning: "Let me think", ReasoningSource: "an"},
		{Type: types.ModelStreamEventReasoningDelta, Reasoning: "Let me think", ReasoningSource: "an", ReasoningSignature: "sig-part-1"},
		{Type: types.ModelStreamEventReasoningDelta, Reasoning: "Let me think", ReasoningSource: "an", ReasoningSignature: "sig-part-1-and-2"},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "Hello", Content: "Hello"},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: " world", Content: "Hello world"},
		{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolCallID: "toolu_1", ToolName: "lookup", ToolArgumentsDelta: `{"q":`},
		{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolArgumentsDelta: `"Paris"}`},
	}
	providers.streamResponse = types.ModelResponse{
		Content: "Hello world",
		ToolIntents: []types.ToolIntent{{
			ID:        "toolu_1",
			ToolName:  "lookup",
			Arguments: map[string]any{"q": "Paris"},
		}},
		Usage: &types.TokenUsage{InputTokens: anthropicIntPointer(12), OutputTokens: anthropicIntPointer(7)},
	}
	relay := newRelayForTest(t, providers)
	recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 256,
		"messages": [{"role": "user", "content": "plan a trip"}],
		"stream": true
	}`, anthropicTestModelID))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", contentType)
	}
	if !providers.streamRequest.Stream {
		t.Fatal("ModelRequest.Stream = false, want true")
	}
	events := parseAnthropicSSE(t, recorder)
	requireSSEEventNames(t, events, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_delta",
		"content_block_delta",
		"content_block_stop",
		"content_block_start",
		"content_block_delta",
		"content_block_delta",
		"content_block_stop",
		"content_block_start",
		"content_block_delta",
		"content_block_delta",
		"content_block_stop",
		"message_delta",
		"message_stop",
	})

	startMessage, _ := events[0].Data["message"].(map[string]any)
	if startMessage["type"] != "message" || startMessage["role"] != "assistant" || startMessage["model"] != anthropicTestModelID {
		t.Fatalf("message_start = %#v", startMessage)
	}
	if id, _ := startMessage["id"].(string); !strings.HasPrefix(id, "msg-") {
		t.Fatalf("message_start id = %q, want msg- prefix", id)
	}
	if content, ok := startMessage["content"].([]any); !ok || len(content) != 0 {
		t.Fatalf("message_start content = %#v, want []", startMessage["content"])
	}

	assertThinkingBlockStart(t, events[1], 0)
	assertDeltaType(t, events[2], 0, "thinking_delta", "thinking", "Let me think")
	assertDeltaType(t, events[3], 0, "signature_delta", "signature", "sig-part-1")
	assertDeltaType(t, events[4], 0, "signature_delta", "signature", "-and-2")
	assertBlockIndex(t, events[5], "content_block_stop", 0)

	assertTextBlockStart(t, events[6], 1)
	assertDeltaType(t, events[7], 1, "text_delta", "text", "Hello")
	assertDeltaType(t, events[8], 1, "text_delta", "text", " world")
	assertBlockIndex(t, events[9], "content_block_stop", 1)

	assertToolBlockStart(t, events[10], 2, "toolu_1", "lookup")
	assertDeltaType(t, events[11], 2, "input_json_delta", "partial_json", `{"q":`)
	assertDeltaType(t, events[12], 2, "input_json_delta", "partial_json", `"Paris"}`)
	assertBlockIndex(t, events[13], "content_block_stop", 2)

	delta, _ := events[14].Data["delta"].(map[string]any)
	if delta["stop_reason"] != "tool_use" {
		t.Fatalf("message_delta = %#v", events[14].Data)
	}
	if stopSequence, exists := delta["stop_sequence"]; !exists || stopSequence != nil {
		t.Fatalf("stop_sequence = %#v, want null", delta["stop_sequence"])
	}
	usage, _ := events[14].Data["usage"].(map[string]any)
	if usage["input_tokens"] != float64(12) || usage["output_tokens"] != float64(7) {
		t.Fatalf("message_delta usage = %#v", usage)
	}
	if events[15].Data["type"] != "message_stop" {
		t.Fatalf("message_stop = %#v", events[15].Data)
	}
}

func assertThinkingBlockStart(t *testing.T, event anthropicParsedSSEEvent, index int) {
	t.Helper()
	if event.Event != "content_block_start" || event.Data["index"] != float64(index) {
		t.Fatalf("thinking block start = %#v", event)
	}
	block, _ := event.Data["content_block"].(map[string]any)
	if block["type"] != "thinking" || block["thinking"] != "" {
		t.Fatalf("thinking content_block = %#v", block)
	}
}

func assertTextBlockStart(t *testing.T, event anthropicParsedSSEEvent, index int) {
	t.Helper()
	if event.Event != "content_block_start" || event.Data["index"] != float64(index) {
		t.Fatalf("text block start = %#v", event)
	}
	block, _ := event.Data["content_block"].(map[string]any)
	if block["type"] != "text" || block["text"] != "" {
		t.Fatalf("text content_block = %#v", block)
	}
}

func assertToolBlockStart(t *testing.T, event anthropicParsedSSEEvent, index int, id string, name string) {
	t.Helper()
	if event.Event != "content_block_start" || event.Data["index"] != float64(index) {
		t.Fatalf("tool block start = %#v", event)
	}
	block, _ := event.Data["content_block"].(map[string]any)
	if block["type"] != "tool_use" || block["id"] != id || block["name"] != name {
		t.Fatalf("tool content_block = %#v", block)
	}
	if input, ok := block["input"].(map[string]any); !ok || len(input) != 0 {
		t.Fatalf("tool input = %#v, want {}", block["input"])
	}
}

func assertDeltaType(t *testing.T, event anthropicParsedSSEEvent, index int, deltaType string, field string, value string) {
	t.Helper()
	if event.Event != "content_block_delta" || event.Data["index"] != float64(index) {
		t.Fatalf("delta event = %#v", event)
	}
	delta, _ := event.Data["delta"].(map[string]any)
	if delta["type"] != deltaType || delta[field] != value {
		t.Fatalf("delta = %#v, want type %q field %q=%q", delta, deltaType, field, value)
	}
}

func assertBlockIndex(t *testing.T, event anthropicParsedSSEEvent, eventType string, index int) {
	t.Helper()
	if event.Event != eventType || event.Data["index"] != float64(index) {
		t.Fatalf("event = %#v, want %s at index %d", event, eventType, index)
	}
}

func TestAnthropicStreamingPreCommitErrors(t *testing.T) {
	t.Run("unknown model", func(t *testing.T) {
		relay := newRelayForTest(t, anthropicFakeFixture())
		recorder := postAnthropicMessages(t, relay, `{
			"model": "group/Claude/unknown",
			"max_tokens": 64,
			"messages": [{"role": "user", "content": "hi"}],
			"stream": true
		}`)
		errorBody := requireAnthropicError(t, recorder, http.StatusNotFound)
		if errorBody["type"] != "not_found_error" {
			t.Fatalf("error type = %v, want not_found_error", errorBody["type"])
		}
	})

	t.Run("provider failure before first event", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.streamErr = upstreamServiceFailure(http.StatusInternalServerError)
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 64,
			"messages": [{"role": "user", "content": "hi"}],
			"stream": true
		}`, anthropicTestModelID))
		errorBody := requireAnthropicError(t, recorder, http.StatusBadGateway)
		if errorBody["type"] != "api_error" {
			t.Fatalf("error type = %v, want api_error", errorBody["type"])
		}
	})
}

func TestAnthropicStreamingMidStreamError(t *testing.T) {
	providers := anthropicFakeFixture()
	providers.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "partial"},
	}
	providers.streamErr = upstreamServiceFailure(http.StatusInternalServerError)
	relay := newRelayForTest(t, providers)
	recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 64,
		"messages": [{"role": "user", "content": "hi"}],
		"stream": true
	}`, anthropicTestModelID))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", contentType)
	}
	events := parseAnthropicSSE(t, recorder)
	requireSSEEventNames(t, events, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"error",
	})
	errorBody, _ := events[3].Data["error"].(map[string]any)
	if errorBody["type"] != "api_error" {
		t.Fatalf("stream error body = %#v", errorBody)
	}
	if message, _ := errorBody["message"].(string); strings.TrimSpace(message) == "" {
		t.Fatalf("stream error message is empty: %#v", events[3].Data)
	}
}

func TestAnthropicStreamingFallbackCompletion(t *testing.T) {
	t.Run("content without deltas", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.streamResponse = types.ModelResponse{
			Content: "full answer",
			Usage:   &types.TokenUsage{InputTokens: anthropicIntPointer(3), OutputTokens: anthropicIntPointer(2)},
		}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 64,
			"messages": [{"role": "user", "content": "hi"}],
			"stream": true
		}`, anthropicTestModelID))
		events := parseAnthropicSSE(t, recorder)
		requireSSEEventNames(t, events, []string{
			"message_start",
			"content_block_start",
			"content_block_delta",
			"content_block_stop",
			"message_delta",
			"message_stop",
		})
		assertTextBlockStart(t, events[1], 0)
		assertDeltaType(t, events[2], 0, "text_delta", "text", "full answer")
		delta, _ := events[4].Data["delta"].(map[string]any)
		if delta["stop_reason"] != "end_turn" {
			t.Fatalf("message_delta = %#v", events[4].Data)
		}
	})

	t.Run("tool intents without deltas", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.streamResponse = types.ModelResponse{
			ToolIntents: []types.ToolIntent{{
				ID:        "toolu_1",
				ToolName:  "lookup",
				Arguments: map[string]any{"q": "x"},
			}},
			Usage: &types.TokenUsage{InputTokens: anthropicIntPointer(4), OutputTokens: anthropicIntPointer(1)},
		}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
			"model": %q,
			"max_tokens": 64,
			"messages": [{"role": "user", "content": "hi"}],
			"stream": true
		}`, anthropicTestModelID))
		events := parseAnthropicSSE(t, recorder)
		requireSSEEventNames(t, events, []string{
			"message_start",
			"content_block_start",
			"content_block_delta",
			"content_block_stop",
			"message_delta",
			"message_stop",
		})
		assertToolBlockStart(t, events[1], 0, "toolu_1", "lookup")
		assertDeltaType(t, events[2], 0, "input_json_delta", "partial_json", `{"q":"x"}`)
		delta, _ := events[4].Data["delta"].(map[string]any)
		if delta["stop_reason"] != "tool_use" {
			t.Fatalf("message_delta = %#v", events[4].Data)
		}
	})
}

func TestAnthropicStreamingRedactedThinking(t *testing.T) {
	providers := anthropicFakeFixture()
	providers.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventReasoningDelta, ReasoningSource: "an", ReasoningData: "opaque"},
	}
	relay := newRelayForTest(t, providers)
	recorder := postAnthropicMessages(t, relay, fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 64,
		"messages": [{"role": "user", "content": "hi"}],
		"stream": true
	}`, anthropicTestModelID))
	events := parseAnthropicSSE(t, recorder)
	requireSSEEventNames(t, events, []string{
		"message_start",
		"content_block_start",
		"content_block_stop",
		"message_delta",
		"message_stop",
	})
	if events[1].Data["index"] != float64(0) {
		t.Fatalf("redacted block start = %#v", events[1])
	}
	block, _ := events[1].Data["content_block"].(map[string]any)
	if block["type"] != "redacted_thinking" || block["data"] != "opaque" {
		t.Fatalf("redacted content_block = %#v", block)
	}
	assertBlockIndex(t, events[2], "content_block_stop", 0)
}

// TestAnthropicReasoningBlocksCoexist 守卫加密思考块与可见思考块共存：
// 非流式与流式都必须同时下发 redacted_thinking 与 thinking，互不吞并、不重复。
func TestAnthropicReasoningBlocksCoexist(t *testing.T) {
	const (
		cipher    = "opaque-combined"
		reasoning = "visible combined thoughts"
		signature = "sig-combined"
		content   = "combined final answer"
	)
	postBody := fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 128,
		"messages": [{"role": "user", "content": "hi"}]
	}`, anthropicTestModelID)
	streamBody := fmt.Sprintf(`{
		"model": %q,
		"max_tokens": 128,
		"messages": [{"role": "user", "content": "hi"}],
		"stream": true
	}`, anthropicTestModelID)

	t.Run("non stream", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.completeResponse = types.ModelResponse{
			Reasoning:          reasoning,
			ReasoningSignature: signature,
			ReasoningData:      cipher,
			ReasoningSource:    "an",
			Content:            content,
		}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, postBody)
		response := decodeAnthropicMessageResponse(t, recorder)
		if blockTypes := anthropicResponseBlockTypes(response.Content); strings.Join(blockTypes, ",") != "redacted_thinking,thinking,text" {
			t.Fatalf("content block types = %v, want redacted_thinking,thinking,text", blockTypes)
		}
		if response.Content[0]["data"] != cipher {
			t.Fatalf("redacted block = %#v", response.Content[0])
		}
		thinking := response.Content[1]
		if thinking["thinking"] != reasoning || thinking["signature"] != signature {
			t.Fatalf("thinking block = %#v", thinking)
		}
		if response.Content[2]["text"] != content {
			t.Fatalf("text block = %#v", response.Content[2])
		}
	})

	t.Run("stream redacted before thinking", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.streamEvents = []types.ModelStreamEvent{
			{Type: types.ModelStreamEventReasoningDelta, ReasoningSource: "an", ReasoningData: cipher},
			{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: reasoning, Reasoning: reasoning, ReasoningSource: "an", ReasoningData: cipher},
			{Type: types.ModelStreamEventReasoningDelta, Reasoning: reasoning, ReasoningSource: "an", ReasoningData: cipher, ReasoningSignature: signature},
			{Type: types.ModelStreamEventContentDelta, ContentDelta: content, Content: content},
		}
		providers.streamResponse = types.ModelResponse{Content: content}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, streamBody)
		requireAnthropicCoexistingReasoningBlocks(t, parseAnthropicSSE(t, recorder), cipher, reasoning, signature)
	})

	t.Run("stream redacted carries new signature", func(t *testing.T) {
		providers := anthropicFakeFixture()
		providers.streamEvents = []types.ModelStreamEvent{
			{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: reasoning, Reasoning: reasoning, ReasoningSource: "an", ReasoningData: cipher, ReasoningSignature: signature},
			{Type: types.ModelStreamEventContentDelta, ContentDelta: content, Content: content},
		}
		providers.streamResponse = types.ModelResponse{Content: content}
		relay := newRelayForTest(t, providers)
		recorder := postAnthropicMessages(t, relay, streamBody)
		requireAnthropicCoexistingReasoningBlocks(t, parseAnthropicSSE(t, recorder), cipher, reasoning, signature)
	})
}

// anthropicResponseBlockTypes 返回非流式响应内容块的类型序列。
func anthropicResponseBlockTypes(content []map[string]any) []string {
	types := make([]string, 0, len(content))
	for _, block := range content {
		blockType, _ := block["type"].(string)
		types = append(types, blockType)
	}
	return types
}

// requireAnthropicCoexistingReasoningBlocks 核验流式事件中 redacted_thinking 与 thinking
// 各出现一次，且加密载体、明文与签名完整。
func requireAnthropicCoexistingReasoningBlocks(t *testing.T, events []anthropicParsedSSEEvent, cipher string, reasoning string, signature string) {
	t.Helper()
	blockTypes := make([]string, 0)
	redactedCount := 0
	var thinkingText strings.Builder
	thinkingSignature := ""
	for _, event := range events {
		switch event.Event {
		case "content_block_start":
			block, _ := event.Data["content_block"].(map[string]any)
			blockType, _ := block["type"].(string)
			blockTypes = append(blockTypes, blockType)
			if blockType != "redacted_thinking" {
				continue
			}
			redactedCount++
			if block["data"] != cipher {
				t.Fatalf("redacted data = %#v, want %q", block["data"], cipher)
			}
		case "content_block_delta":
			delta, _ := event.Data["delta"].(map[string]any)
			switch delta["type"] {
			case "thinking_delta":
				text, _ := delta["thinking"].(string)
				thinkingText.WriteString(text)
			case "signature_delta":
				thinkingSignature, _ = delta["signature"].(string)
			}
		}
	}
	if redactedCount != 1 {
		t.Fatalf("redacted_thinking block count = %d, want 1", redactedCount)
	}
	if joined := strings.Join(blockTypes, ","); joined != "redacted_thinking,thinking,text" {
		t.Fatalf("content block types = %v, want redacted_thinking,thinking,text", blockTypes)
	}
	if thinkingText.String() != reasoning || thinkingSignature != signature {
		t.Fatalf("thinking = %q signature = %q", thinkingText.String(), thinkingSignature)
	}
}
