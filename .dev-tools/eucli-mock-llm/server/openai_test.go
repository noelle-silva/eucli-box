package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"devtools/eucli-mock-llm/engine"
)

const (
	openaiTestChatPath = "/openai/v1/chat/completions"
	openaiTestModelID  = "mock-gpt"
	openaiTestOtherID  = "plain-openai"
)

// openaiTestAuthHeaders 返回 OpenAI 协议鉴权与内容类型请求头。
func openaiTestAuthHeaders() map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + baseTestOpenAIKey,
		"Content-Type":  "application/json",
	}
}

// openaiTestAssertModel 校验模型列表中的单个模型条目。
func openaiTestAssertModel(t *testing.T, model openAIModelEntry, wantID, wantName string) {
	t.Helper()
	if model.ID != wantID {
		t.Fatalf("模型 ID = %q，期望 %q", model.ID, wantID)
	}
	if model.Name != wantName {
		t.Fatalf("模型 %q 的 name = %q，期望 %q", wantID, model.Name, wantName)
	}
	if model.Object != openAIObjectModel {
		t.Fatalf("模型 %q 的 object = %q，期望 %q", wantID, model.Object, openAIObjectModel)
	}
	if model.Created != openAIMockCreatedAt {
		t.Fatalf("模型 %q 的 created = %d，期望 %d", wantID, model.Created, openAIMockCreatedAt)
	}
	if model.OwnedBy != openAIMockOwner {
		t.Fatalf("模型 %q 的 owned_by = %q，期望 %q", wantID, model.OwnedBy, openAIMockOwner)
	}
}

// openaiTestAssertErrorResponse 校验 OpenAI 原生错误响应。
func openaiTestAssertErrorResponse(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	wantStatus int,
	wantType string,
	wantCode string,
	wantMessage string,
) {
	t.Helper()
	if recorder.Code != wantStatus {
		t.Fatalf("状态码 = %d，期望 %d，响应：%s", recorder.Code, wantStatus, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q，期望 application/json; charset=utf-8", contentType)
	}
	var payload openAIErrorResponse
	baseTestDecodeJSON(t, recorder.Body.Bytes(), &payload)
	if payload.Error.Type != wantType {
		t.Fatalf("错误类型 = %q，期望 %q", payload.Error.Type, wantType)
	}
	if wantCode == "" {
		if payload.Error.Code != nil {
			t.Fatalf("错误码应输出 null，实际 %q", *payload.Error.Code)
		}
	} else if payload.Error.Code == nil || *payload.Error.Code != wantCode {
		t.Fatalf("错误码不符合预期：%+v，期望 %q", payload.Error.Code, wantCode)
	}
	if wantMessage != "" && payload.Error.Message != wantMessage {
		t.Fatalf("错误信息 = %q，期望 %q", payload.Error.Message, wantMessage)
	}
}

// openaiTestSSEDataFrames 把 SSE 响应体拆成 data 字段列表。
func openaiTestSSEDataFrames(t *testing.T, body string) []string {
	t.Helper()
	frames := make([]string, 0, strings.Count(body, "data: "))
	for _, section := range strings.Split(body, "\n\n") {
		if section == "" {
			continue
		}
		data, found := strings.CutPrefix(section, "data: ")
		if !found {
			t.Fatalf("SSE 帧缺少 data: 前缀：%q", section)
		}
		frames = append(frames, data)
	}
	return frames
}

// openaiTestDecodeStreamChunk 解析单条 SSE 分片。
func openaiTestDecodeStreamChunk(t *testing.T, data string) openAIStreamChunk {
	t.Helper()
	if data == openAIStreamDone {
		t.Fatalf("期望普通分片，实际收到结束标记")
	}
	var chunk openAIStreamChunk
	baseTestDecodeJSON(t, []byte(data), &chunk)
	return chunk
}

func TestOpenAIListModels(t *testing.T) {
	eng := baseTestEngine(t, []engine.ModelSpec{
		{ID: openaiTestModelID, DisplayName: "Mock GPT", Protocols: []string{engine.ProtocolOpenAI}},
		{ID: openaiTestOtherID},
		{ID: "mock-claude", DisplayName: "Mock Claude", Protocols: []string{engine.ProtocolAnthropic}},
	}, nil)
	srv := baseTestServer(t, Config{Engine: eng})

	for _, target := range []string{"/openai/v1/models", "/v1/models"} {
		recorder := baseTestServe(t, srv.Handler(), http.MethodGet, target, nil, "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s 状态码 = %d，期望 200，响应：%s", target, recorder.Code, recorder.Body.String())
		}
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
			t.Fatalf("%s Content-Type = %q", target, contentType)
		}
		var payload openAIModelList
		baseTestDecodeJSON(t, recorder.Body.Bytes(), &payload)
		if payload.Object != openAIObjectList {
			t.Fatalf("%s object = %q，期望 %q", target, payload.Object, openAIObjectList)
		}
		if len(payload.Data) != 2 {
			t.Fatalf("%s 模型数 = %d，期望仅包含 2 个 OpenAI 模型：%+v", target, len(payload.Data), payload.Data)
		}
		openaiTestAssertModel(t, payload.Data[0], openaiTestModelID, "Mock GPT")
		openaiTestAssertModel(t, payload.Data[1], openaiTestOtherID, openaiTestOtherID)
	}
}

func TestOpenAIAuth(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		baseTestScenario("hello", "hello"),
	})
	srv := baseTestServer(t, Config{Engine: eng, OpenAIKey: baseTestOpenAIKey})
	handler := srv.Handler()
	body := `{"model":"mock-gpt","messages":[{"role":"user","content":"hello"}]}`

	modelsRecorder := baseTestServe(t, handler, http.MethodGet, "/openai/v1/models", nil, "")
	openaiTestAssertErrorResponse(t, modelsRecorder, http.StatusUnauthorized,
		"authentication_error", "invalid_api_key", openAIAuthErrorMessage)

	unsetsRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, body)
	openaiTestAssertErrorResponse(t, unsetsRecorder, http.StatusUnauthorized,
		"authentication_error", "invalid_api_key", openAIAuthErrorMessage)

	wrongKeyRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, map[string]string{
		"Authorization": "Bearer wrong-key",
		"Content-Type":  "application/json",
	}, body)
	openaiTestAssertErrorResponse(t, wrongKeyRecorder, http.StatusUnauthorized,
		"authentication_error", "invalid_api_key", openAIAuthErrorMessage)

	entries := srv.Observer().Recent(0)
	if len(entries) != 2 {
		t.Fatalf("鉴权失败观测记录数 = %d，期望 2", len(entries))
	}
	for index, entry := range entries {
		if entry.StatusCode != http.StatusUnauthorized || entry.Cancelled {
			t.Fatalf("第 %d 条鉴权失败观测不符合预期：%+v", index, entry)
		}
		if entry.Protocol != engine.ProtocolOpenAI || entry.Path != openaiTestChatPath {
			t.Fatalf("第 %d 条鉴权失败观测元数据不符合预期：%+v", index, entry)
		}
	}

	authorizedRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath,
		openaiTestAuthHeaders(), body)
	if authorizedRecorder.Code != http.StatusOK {
		t.Fatalf("鉴权通过后状态码 = %d，期望 200，响应：%s",
			authorizedRecorder.Code, authorizedRecorder.Body.String())
	}
	entries = srv.Observer().Recent(1)
	if len(entries) != 1 || entries[0].StatusCode != http.StatusOK || entries[0].Cancelled {
		t.Fatalf("鉴权通过后的观测记录不符合预期：%+v", entries)
	}
}

func TestOpenAIChatCompletion(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		{
			ID:    "plain-reply",
			Name:  "Plain Reply",
			Match: engine.MatchRule{Triggers: []string{"hello"}},
			Reply: &engine.TurnPlan{
				Reasoning: "think first",
				Content:   "hello from mock",
				Usage:     &engine.UsagePlan{InputTokens: 12, OutputTokens: 8, CachedTokens: 5},
			},
		},
		{
			ID:    "tool-reply",
			Name:  "Tool Reply",
			Match: engine.MatchRule{Triggers: []string{"call tools"}},
			Reply: &engine.TurnPlan{
				ToolCalls: []engine.ToolCallPlan{
					{ID: "call_alpha", Name: "$first_tool", Arguments: json.RawMessage(`{"city":"Paris"}`)},
					{ID: "call_beta", Name: "lookup", Arguments: json.RawMessage(`{"q":"x"}`)},
				},
			},
		},
	})
	srv := baseTestServer(t, Config{Engine: eng})
	handler := srv.Handler()

	plainBody := `{
		"model": "mock-gpt",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "content": "hello"}
		],
		"temperature": 0.2,
		"max_tokens": 64,
		"reasoning_effort": "low"
	}`
	plainRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, plainBody)
	if plainRecorder.Code != http.StatusOK {
		t.Fatalf("非流式响应状态码 = %d，期望 200，响应：%s",
			plainRecorder.Code, plainRecorder.Body.String())
	}
	var completion openAICompletion
	baseTestDecodeJSON(t, plainRecorder.Body.Bytes(), &completion)
	if !strings.HasPrefix(completion.ID, "chatcmpl-mock-") {
		t.Fatalf("响应 ID = %q，期望 chatcmpl-mock- 前缀", completion.ID)
	}
	if completion.Object != openAIObjectChatCompletion || completion.Created != openAIMockCreatedAt ||
		completion.Model != openaiTestModelID {
		t.Fatalf("非流式响应元数据不符合预期：%+v", completion)
	}
	if len(completion.Choices) != 1 {
		t.Fatalf("choices 数量 = %d，期望 1", len(completion.Choices))
	}
	choice := completion.Choices[0]
	if choice.Index != 0 || choice.FinishReason != "stop" {
		t.Fatalf("choice 不符合预期：%+v", choice)
	}
	message := choice.Message
	if message.Role != "assistant" || message.Content != "hello from mock" ||
		message.ReasoningContent != "think first" {
		t.Fatalf("助手消息不符合预期：%+v", message)
	}
	if len(message.ToolCalls) != 0 {
		t.Fatalf("纯文本响应不应携带 tool_calls：%+v", message.ToolCalls)
	}
	if completion.Usage.PromptTokens != 12 || completion.Usage.CompletionTokens != 8 ||
		completion.Usage.TotalTokens != 20 {
		t.Fatalf("usage 不符合预期：%+v", completion.Usage)
	}
	if completion.Usage.PromptTokensDetails == nil ||
		completion.Usage.PromptTokensDetails.CachedTokens != 5 {
		t.Fatalf("prompt_tokens_details.cached_tokens 不符合预期：%+v", completion.Usage.PromptTokensDetails)
	}

	entries := srv.Observer().Recent(0)
	if len(entries) != 1 {
		t.Fatalf("非流式请求观测记录数 = %d，期望 1", len(entries))
	}
	entry := entries[0]
	if entry.Protocol != engine.ProtocolOpenAI || entry.Path != openaiTestChatPath ||
		entry.Model != openaiTestModelID || entry.Stream || entry.StatusCode != http.StatusOK ||
		entry.Cancelled || entry.MatchedScenarioID != "plain-reply" {
		t.Fatalf("非流式请求观测不符合预期：%+v", entry)
	}
	if !strings.Contains(entry.RawBody, `"hello"`) {
		t.Fatalf("观测记录未保存原始请求体：%q", entry.RawBody)
	}

	toolsBody := `{
		"model": "mock-gpt",
		"messages": [{"role": "user", "content": "call tools"}],
		"tools": [
			{"type": "function", "function": {"name": "read_file", "description": "Read a file"}},
			{"type": "function", "function": {"name": "lookup", "description": "Lookup records"}}
		]
	}`
	toolsRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, toolsBody)
	if toolsRecorder.Code != http.StatusOK {
		t.Fatalf("工具调用响应状态码 = %d，期望 200，响应：%s",
			toolsRecorder.Code, toolsRecorder.Body.String())
	}
	var toolsCompletion openAICompletion
	baseTestDecodeJSON(t, toolsRecorder.Body.Bytes(), &toolsCompletion)
	if len(toolsCompletion.Choices) != 1 {
		t.Fatalf("工具调用 choices 数量 = %d，期望 1", len(toolsCompletion.Choices))
	}
	toolsChoice := toolsCompletion.Choices[0]
	if toolsChoice.Message.Content != "" {
		t.Fatalf("仅工具调用时正文应为空串，实际 %q", toolsChoice.Message.Content)
	}
	if toolsChoice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q，期望 tool_calls", toolsChoice.FinishReason)
	}
	calls := toolsChoice.Message.ToolCalls
	if len(calls) != 2 {
		t.Fatalf("tool_calls 数量 = %d，期望 2：%+v", len(calls), calls)
	}
	if calls[0].ID != "call_alpha" || calls[0].Type != "function" ||
		calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("第一个工具调用不符合预期：%+v", calls[0])
	}
	if calls[1].ID != "call_beta" || calls[1].Function.Name != "lookup" ||
		calls[1].Function.Arguments != `{"q":"x"}` {
		t.Fatalf("第二个工具调用不符合预期：%+v", calls[1])
	}

	entries = srv.Observer().Recent(1)
	if len(entries) != 1 || entries[0].MatchedScenarioID != "tool-reply" {
		t.Fatalf("工具调用请求观测不符合预期：%+v", entries)
	}
}

func TestOpenAIChatStream(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		{
			ID:    "stream-reply",
			Name:  "Stream Reply",
			Match: engine.MatchRule{Triggers: []string{"stream"}},
			Reply: &engine.TurnPlan{
				Reasoning: "reasoning blocks",
				Content:   "streamed content",
				ToolCalls: []engine.ToolCallPlan{
					{ID: "call_stream_1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a.txt"}`)},
					{ID: "call_stream_2", Name: "lookup", Arguments: json.RawMessage(`{"query":"zz"}`)},
				},
				Stream: engine.StreamProfile{ChunkSize: 4, ToolArgChunkSize: 5},
				Usage:  &engine.UsagePlan{InputTokens: 9, OutputTokens: 6, CachedTokens: 2},
			},
		},
	})
	srv := baseTestServer(t, Config{Engine: eng})
	body := `{
		"model": "mock-gpt",
		"stream": true,
		"stream_options": {"include_usage": true},
		"messages": [{"role": "user", "content": "stream"}],
		"tools": [
			{"type": "function", "function": {"name": "read_file", "description": "Read a file"}},
			{"type": "function", "function": {"name": "lookup", "description": "Lookup records"}}
		]
	}`
	recorder := baseTestServe(t, srv.Handler(), http.MethodPost, openaiTestChatPath, nil, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("流式响应状态码 = %d，期望 200，响应：%s", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "text/event-stream; charset=utf-8" {
		t.Fatalf("流式 Content-Type = %q", contentType)
	}

	frames := openaiTestSSEDataFrames(t, recorder.Body.String())
	if len(frames) == 0 {
		t.Fatalf("流式响应为空")
	}
	if frames[len(frames)-1] != openAIStreamDone {
		t.Fatalf("流式响应未以 [DONE] 结束：%q", frames[len(frames)-1])
	}

	var (
		streamID       string
		roleChunks     int
		reasoning      strings.Builder
		content        strings.Builder
		reasoningCount int
		contentCount   int
		finishReasons  []string
		usageChunks    []openAIUsage
		toolDeltas     = map[int][]openAIToolCallDelta{}
	)
	for frameIndex, data := range frames[:len(frames)-1] {
		chunk := openaiTestDecodeStreamChunk(t, data)
		if streamID == "" {
			streamID = chunk.ID
		}
		if chunk.ID != streamID || chunk.Object != openAIObjectChatCompletionChunk ||
			chunk.Created != openAIMockCreatedAt || chunk.Model != openaiTestModelID {
			t.Fatalf("第 %d 条分片元数据不符合预期：%+v", frameIndex, chunk)
		}
		if len(chunk.Choices) == 0 {
			if chunk.Usage == nil {
				t.Fatalf("第 %d 条无 choices 的分片必须携带 usage", frameIndex)
			}
			usageChunks = append(usageChunks, *chunk.Usage)
			continue
		}
		choice := chunk.Choices[0]
		if choice.Index != 0 {
			t.Fatalf("第 %d 条分片 choice.index = %d，期望 0", frameIndex, choice.Index)
		}
		if choice.FinishReason != nil {
			finishReasons = append(finishReasons, *choice.FinishReason)
		}
		delta := choice.Delta
		if delta.Role != "" {
			roleChunks++
			if delta.Role != "assistant" || frameIndex != 0 {
				t.Fatalf("role 只应出现在整个流的第一条分片，实际第 %d 条为 %q", frameIndex, delta.Role)
			}
		}
		if delta.ReasoningContent != "" {
			reasoningCount++
			reasoning.WriteString(delta.ReasoningContent)
		}
		if delta.Content != "" {
			contentCount++
			content.WriteString(delta.Content)
		}
		for _, toolDelta := range delta.ToolCalls {
			toolDeltas[toolDelta.Index] = append(toolDeltas[toolDelta.Index], toolDelta)
		}
	}

	if roleChunks != 1 {
		t.Fatalf("role 分片数 = %d，期望 1", roleChunks)
	}
	if reasoning.String() != "reasoning blocks" || reasoningCount <= 1 {
		t.Fatalf("reasoning_content 增量不符合预期：%q，分片数 %d", reasoning.String(), reasoningCount)
	}
	if content.String() != "streamed content" || contentCount <= 1 {
		t.Fatalf("content 增量不符合预期：%q，分片数 %d", content.String(), contentCount)
	}
	if len(finishReasons) != 1 || finishReasons[0] != "tool_calls" {
		t.Fatalf("finish_reason 分片不符合预期：%+v", finishReasons)
	}
	if len(usageChunks) != 1 {
		t.Fatalf("usage 分片数 = %d，期望 1", len(usageChunks))
	}
	usage := usageChunks[0]
	if usage.PromptTokens != 9 || usage.CompletionTokens != 6 || usage.TotalTokens != 15 ||
		usage.PromptTokensDetails == nil || usage.PromptTokensDetails.CachedTokens != 2 {
		t.Fatalf("流式 usage 不符合预期：%+v", usage)
	}

	wantToolCalls := map[int]struct{ id, name, arguments string }{
		0: {id: "call_stream_1", name: "read_file", arguments: `{"path":"a.txt"}`},
		1: {id: "call_stream_2", name: "lookup", arguments: `{"query":"zz"}`},
	}
	if len(toolDeltas) != len(wantToolCalls) {
		t.Fatalf("工具调用索引数 = %d，期望 %d", len(toolDeltas), len(wantToolCalls))
	}
	for index, want := range wantToolCalls {
		openaiTestAssertToolCallDeltas(t, index, toolDeltas[index], want.id, want.name, want.arguments)
	}

	entries := srv.Observer().Recent(1)
	if len(entries) != 1 {
		t.Fatalf("流式请求观测记录数 = %d，期望 1", len(entries))
	}
	entry := entries[0]
	if !entry.Stream || entry.StatusCode != http.StatusOK || entry.Cancelled ||
		entry.MatchedScenarioID != "stream-reply" {
		t.Fatalf("流式请求观测不符合预期：%+v", entry)
	}
}

// openaiTestAssertToolCallDeltas 校验单个工具调用的分片序列与拼接后的参数。
func openaiTestAssertToolCallDeltas(
	t *testing.T,
	index int,
	deltas []openAIToolCallDelta,
	wantID string,
	wantName string,
	wantArguments string,
) {
	t.Helper()
	if len(deltas) <= 1 {
		t.Fatalf("工具调用 %d 分片数 = %d，期望参数被拆分", index, len(deltas))
	}
	start := deltas[0]
	if start.ID != wantID || start.Type != "function" {
		t.Fatalf("工具调用 %d 首片标识不符合预期：%+v", index, start)
	}
	if start.Function == nil || start.Function.Name != wantName ||
		start.Function.Arguments == nil || *start.Function.Arguments != "" {
		t.Fatalf("工具调用 %d 首片函数声明不符合预期：%+v", index, start.Function)
	}
	var arguments strings.Builder
	for deltaIndex, delta := range deltas[1:] {
		if delta.ID != "" || delta.Type != "" {
			t.Fatalf("工具调用 %d 第 %d 个参数分片不应重复声明元数据：%+v", index, deltaIndex+1, delta)
		}
		if delta.Function == nil || delta.Function.Name != "" ||
			delta.Function.Arguments == nil || *delta.Function.Arguments == "" {
			t.Fatalf("工具调用 %d 第 %d 个参数分片不符合预期：%+v", index, deltaIndex+1, delta.Function)
		}
		arguments.WriteString(*delta.Function.Arguments)
	}
	if arguments.String() != wantArguments {
		t.Fatalf("工具调用 %d 参数拼接 = %q，期望 %q", index, arguments.String(), wantArguments)
	}
}

func TestOpenAIMultimodalAndToolRound(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		{
			ID:    "multi-round",
			Name:  "Multi Round",
			Match: engine.MatchRule{Triggers: []string{"multi"}},
			Steps: []engine.TurnPlan{
				{
					Content: "need file",
					ToolCalls: []engine.ToolCallPlan{
						{Name: "$first_tool", Arguments: json.RawMessage(`{"path":"notes.txt"}`)},
					},
				},
				{Content: "count={{tool_result_count}} images={{image_count}} last={{last_tool_result}}"},
			},
		},
	})
	srv := baseTestServer(t, Config{Engine: eng})
	handler := srv.Handler()

	firstBody := `{
		"model": "mock-gpt",
		"messages": [{"role": "user", "content": [
			{"type": "text", "text": "multi "},
			{"type": "image_url", "image_url": {"url": "data:image/png;base64,AAAA"}},
			{"type": "text", "text": "please"}
		]}],
		"tools": [{"type": "function", "function": {"name": "read_file", "description": "Read a file"}}]
	}`
	firstRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, firstBody)
	if firstRecorder.Code != http.StatusOK {
		t.Fatalf("多模态首轮状态码 = %d，期望 200，响应：%s",
			firstRecorder.Code, firstRecorder.Body.String())
	}
	var firstCompletion openAICompletion
	baseTestDecodeJSON(t, firstRecorder.Body.Bytes(), &firstCompletion)
	if len(firstCompletion.Choices) != 1 || len(firstCompletion.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("首轮应返回 1 个工具调用：%+v", firstCompletion.Choices)
	}
	toolCall := firstCompletion.Choices[0].Message.ToolCalls[0]
	if toolCall.ID == "" || toolCall.Function.Name != "read_file" ||
		toolCall.Function.Arguments != `{"path":"notes.txt"}` {
		t.Fatalf("首轮工具调用不符合预期：%+v", toolCall)
	}

	secondPayload := map[string]any{
		"model": "mock-gpt",
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{
				{"type": "text", "text": "multi "},
				{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
				{"type": "text", "text": "please"},
			}},
			{"role": "assistant", "content": "need file", "tool_calls": []map[string]any{
				{
					"id":   toolCall.ID,
					"type": "function",
					"function": map[string]any{
						"name":      toolCall.Function.Name,
						"arguments": toolCall.Function.Arguments,
					},
				},
			}},
			{"role": "tool", "tool_call_id": toolCall.ID, "content": "file body"},
		},
	}
	secondBody, err := json.Marshal(secondPayload)
	if err != nil {
		t.Fatalf("编码第二轮请求失败：%v", err)
	}
	secondRecorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, string(secondBody))
	if secondRecorder.Code != http.StatusOK {
		t.Fatalf("多模态第二轮状态码 = %d，期望 200，响应：%s",
			secondRecorder.Code, secondRecorder.Body.String())
	}
	var secondCompletion openAICompletion
	baseTestDecodeJSON(t, secondRecorder.Body.Bytes(), &secondCompletion)
	if len(secondCompletion.Choices) != 1 {
		t.Fatalf("第二轮 choices 数量 = %d，期望 1", len(secondCompletion.Choices))
	}
	wantContent := "count=1 images=1 last=file body"
	if got := secondCompletion.Choices[0].Message.Content; got != wantContent {
		t.Fatalf("第二轮正文 = %q，期望 %q", got, wantContent)
	}

	entries := srv.Observer().Recent(0)
	if len(entries) != 2 {
		t.Fatalf("多轮请求观测记录数 = %d，期望 2", len(entries))
	}
	if entries[0].ToolRound != 0 || entries[0].MatchedScenarioID != "multi-round" {
		t.Fatalf("首轮观测不符合预期：%+v", entries[0])
	}
	if entries[1].ToolRound != 1 || entries[1].MatchedScenarioID != "multi-round" {
		t.Fatalf("第二轮观测未推进工具回合：%+v", entries[1])
	}
}

func TestOpenAIFault(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		{
			ID:    "fault-http",
			Name:  "Fault HTTP",
			Match: engine.MatchRule{Triggers: []string{"fault http"}},
			Reply: &engine.TurnPlan{
				Content: "never sent",
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultHTTPError,
					StatusCode:   http.StatusServiceUnavailable,
					ErrorType:    "overloaded_error",
					ErrorMessage: "mock overloaded",
				},
			},
		},
		{
			ID:    "fault-mid",
			Name:  "Fault Mid Stream",
			Match: engine.MatchRule{Triggers: []string{"fault mid"}},
			Reply: &engine.TurnPlan{
				Content: "abcdefghij",
				Stream:  engine.StreamProfile{ChunkSize: 2},
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultMidStreamError,
					AfterChunks:  2,
					ErrorType:    "server_error",
					ErrorMessage: "mid stream boom",
				},
			},
		},
		{
			ID:    "fault-hang",
			Name:  "Fault Hang",
			Match: engine.MatchRule{Triggers: []string{"fault hang"}},
			Reply: &engine.TurnPlan{
				Content: "abcdefghij",
				Stream:  engine.StreamProfile{ChunkSize: 2, HangAfterChunks: 2},
			},
		},
	})
	srv := baseTestServer(t, Config{Engine: eng})
	handler := srv.Handler()

	t.Run("http_error_stream", func(t *testing.T) {
		body := `{"model":"mock-gpt","stream":true,"messages":[{"role":"user","content":"fault http"}]}`
		recorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, body)
		openaiTestAssertErrorResponse(t, recorder, http.StatusServiceUnavailable,
			"overloaded_error", "", "mock overloaded")
		openaiTestAssertLastObservation(t, srv, "fault-http", http.StatusServiceUnavailable, false)
	})

	t.Run("http_error_non_stream", func(t *testing.T) {
		body := `{"model":"mock-gpt","messages":[{"role":"user","content":"fault http"}]}`
		recorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, body)
		openaiTestAssertErrorResponse(t, recorder, http.StatusServiceUnavailable,
			"overloaded_error", "", "mock overloaded")
	})

	t.Run("mid_stream_error", func(t *testing.T) {
		body := `{"model":"mock-gpt","stream":true,"messages":[{"role":"user","content":"fault mid"}]}`
		recorder := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("流内错误响应状态码 = %d，期望 200", recorder.Code)
		}
		frames := openaiTestSSEDataFrames(t, recorder.Body.String())
		if len(frames) != 3 {
			t.Fatalf("流内错误帧数 = %d，期望 2 条正文 + 1 条错误：%+v", len(frames), frames)
		}
		var content strings.Builder
		for _, data := range frames[:2] {
			chunk := openaiTestDecodeStreamChunk(t, data)
			if len(chunk.Choices) != 1 || chunk.Choices[0].Delta.Content == "" {
				t.Fatalf("期望正文分片，实际：%+v", chunk)
			}
			content.WriteString(chunk.Choices[0].Delta.Content)
		}
		if content.String() != "abcd" {
			t.Fatalf("流内错误前正文 = %q，期望 abcd", content.String())
		}
		var errorPayload openAIErrorResponse
		baseTestDecodeJSON(t, []byte(frames[2]), &errorPayload)
		if errorPayload.Error.Type != "server_error" || errorPayload.Error.Message != "mid stream boom" ||
			errorPayload.Error.Code != nil {
			t.Fatalf("流内错误负载不符合预期：%+v", errorPayload.Error)
		}
		for _, data := range frames {
			if data == openAIStreamDone {
				t.Fatalf("流内错误后不得发送 [DONE]")
			}
		}
		openaiTestAssertLastObservation(t, srv, "fault-mid", http.StatusOK, false)
	})

	t.Run("hang_after_chunks_cancelled", func(t *testing.T) {
		httpServer := httptest.NewServer(handler)
		defer httpServer.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		body := `{"model":"mock-gpt","stream":true,"messages":[{"role":"user","content":"fault hang"}]}`
		request, err := http.NewRequestWithContext(ctx, http.MethodPost,
			httpServer.URL+"/v1/chat/completions", strings.NewReader(body))
		if err != nil {
			t.Fatalf("构造流式请求失败：%v", err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("发起流式请求失败：%v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("挂起场景状态码 = %d，期望 200", response.StatusCode)
		}

		reader := bufio.NewReader(response.Body)
		contentChunks := 0
		for contentChunks < 2 {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("读取挂起前的流式分片失败：%v", err)
			}
			if strings.Contains(line, `"content":`) {
				contentChunks++
			}
		}
		cancel()

		waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer waitCancel()
		entry, err := srv.Observer().WaitCancelled(waitCtx, "fault-hang")
		if err != nil {
			t.Fatalf("等待取消观测失败：%v", err)
		}
		if !entry.Cancelled || entry.MatchedScenarioID != "fault-hang" {
			t.Fatalf("取消观测不符合预期：%+v", entry)
		}
	})
}

// openaiTestAssertLastObservation 校验最近一条观测记录的场景、状态码与取消标记。
func openaiTestAssertLastObservation(
	t *testing.T,
	srv *Server,
	wantScenarioID string,
	wantStatus int,
	wantCancelled bool,
) {
	t.Helper()
	entries := srv.Observer().Recent(1)
	if len(entries) != 1 {
		t.Fatalf("观测记录数 = %d，期望 1", len(entries))
	}
	entry := entries[0]
	if entry.MatchedScenarioID != wantScenarioID || entry.StatusCode != wantStatus ||
		entry.Cancelled != wantCancelled {
		t.Fatalf("观测记录不符合预期：%+v", entry)
	}
}

func TestOpenAIBadRequests(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels(openaiTestModelID), []engine.Scenario{
		baseTestScenario("hello", "hello"),
	})
	srv := baseTestServer(t, Config{Engine: eng})
	handler := srv.Handler()

	malformed := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil, "{")
	openaiTestAssertErrorResponse(t, malformed, http.StatusBadRequest,
		"invalid_request_error", "invalid_request", "")
	if !strings.Contains(malformed.Body.String(), "解析 OpenAI Chat Completions 请求体失败") {
		t.Fatalf("非法 JSON 未返回清晰错误：%s", malformed.Body.String())
	}

	invalidContent := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil,
		`{"model":"mock-gpt","messages":[{"role":"user","content":123}]}`)
	openaiTestAssertErrorResponse(t, invalidContent, http.StatusBadRequest,
		"invalid_request_error", "invalid_request", "")
	if !strings.Contains(invalidContent.Body.String(), "content") {
		t.Fatalf("非法 content 未返回清晰错误：%s", invalidContent.Body.String())
	}

	unmatched := baseTestServe(t, handler, http.MethodPost, openaiTestChatPath, nil,
		`{"model":"mock-gpt","messages":[{"role":"user","content":"no scenario here"}]}`)
	openaiTestAssertErrorResponse(t, unmatched, http.StatusBadRequest,
		"invalid_request_error", "scenario_not_matched", "")
	if !strings.Contains(unmatched.Body.String(), "没有匹配的场景") {
		t.Fatalf("未命中场景未返回清晰错误：%s", unmatched.Body.String())
	}

	entries := srv.Observer().Recent(0)
	if len(entries) != 3 {
		t.Fatalf("非法请求观测记录数 = %d，期望 3", len(entries))
	}
	for index, entry := range entries {
		if entry.StatusCode != http.StatusBadRequest || entry.Cancelled {
			t.Fatalf("第 %d 条非法请求观测不符合预期：%+v", index, entry)
		}
	}
}
