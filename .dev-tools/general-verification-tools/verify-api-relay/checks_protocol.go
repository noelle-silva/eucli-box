package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ----- 双协议响应与流式事件解码 -----

// openAICompletion 是 OpenAI Chat Completions 非流式响应。
type openAICompletion struct {
	ID      string           `json:"id"`
	Object  string           `json:"object"`
	Model   string           `json:"model"`
	Choices []openAIChoice   `json:"choices"`
	Usage   *openAIUsageInfo `json:"usage"`
}

// openAIChoice 是 OpenAI 响应中的单条选择。
type openAIChoice struct {
	Index        int           `json:"index"`
	Message      openAIMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

// openAIMessage 是 OpenAI 助手消息。
type openAIMessage struct {
	Role             string           `json:"role"`
	Content          *string          `json:"content"`
	ReasoningContent string           `json:"reasoning_content"`
	ToolCalls        []openAIToolCall `json:"tool_calls"`
}

// openAIToolCall 是 OpenAI 工具调用。
type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

// openAIToolFunction 是 OpenAI 工具调用的函数名与参数文本。
type openAIToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// openAIUsageInfo 是 OpenAI 用量字段。
type openAIUsageInfo struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// anthropicMessage 是 Anthropic Messages 非流式响应。
type anthropicMessage struct {
	ID         string           `json:"id"`
	Type       string           `json:"type"`
	Role       string           `json:"role"`
	Model      string           `json:"model"`
	Content    []map[string]any `json:"content"`
	StopReason string           `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// anthropicToolUse 是从响应中提取的工具调用。
type anthropicToolUse struct {
	ID    string
	Name  string
	Input map[string]any
}

// openAIToolCallState 是流式响应中累积出的工具调用。
type openAIToolCallState struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

// openAIStreamResult 是 OpenAI SSE 流的解码结果。
type openAIStreamResult struct {
	Content             string
	Reasoning           string
	FinishReason        string
	Done                bool
	ContentChunks       int
	ContentEventIndexes []int
	ToolCalls           []openAIToolCallState
	Usage               *openAIUsageInfo
	ErrorPayloads       []json.RawMessage
	ErrorIndexes        []int
}

// anthropicStreamResult 是 Anthropic SSE 流的解码结果。
type anthropicStreamResult struct {
	EventNames       []string
	Started          bool
	Stopped          bool
	StopReason       string
	Thinking         string
	Text             string
	ThinkingDeltas   int
	TextDeltas       int
	TextEventIndexes []int
	ToolUses         []anthropicToolUse
	Errors           []json.RawMessage
	ErrorIndexes     []int
}

// decodeOpenAICompletion 解码一次 OpenAI 非流式响应。
func decodeOpenAICompletion(result httpResult) (openAICompletion, error) {
	var completion openAICompletion
	if err := json.Unmarshal(result.Body, &completion); err != nil {
		return completion, fmt.Errorf("解析 OpenAI 响应失败：%w（%s）", err, result.excerpt())
	}
	return completion, nil
}

// decodeAnthropicMessage 解码一次 Anthropic 非流式响应。
func decodeAnthropicMessage(result httpResult) (anthropicMessage, error) {
	var message anthropicMessage
	if err := json.Unmarshal(result.Body, &message); err != nil {
		return message, fmt.Errorf("解析 Anthropic 响应失败：%w（%s）", err, result.excerpt())
	}
	return message, nil
}

// decodeOpenAIStream 解码 OpenAI SSE 事件列表。
func decodeOpenAIStream(events []sseEvent) (openAIStreamResult, error) {
	result := openAIStreamResult{}
	toolCalls := map[int]*openAIToolCallState{}
	for index, event := range events {
		if event.Data == "" {
			continue
		}
		if event.Data == "[DONE]" {
			result.Done = true
			continue
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(event.Data), &raw); err != nil {
			return result, fmt.Errorf("解析 OpenAI SSE 数据帧失败：%w（%s）", err, event.Data)
		}
		if errorRaw, ok := raw["error"]; ok {
			result.ErrorPayloads = append(result.ErrorPayloads, errorRaw)
			result.ErrorIndexes = append(result.ErrorIndexes, index)
			continue
		}
		if err := decodeOpenAIStreamChunk(event.Data, index, &result, toolCalls); err != nil {
			return result, err
		}
	}
	for _, index := range sortedToolIndexes(toolCalls) {
		result.ToolCalls = append(result.ToolCalls, *toolCalls[index])
	}
	return result, nil
}

// decodeOpenAIStreamChunk 解析一条普通 OpenAI 增量数据帧。
func decodeOpenAIStreamChunk(data string, eventIndex int, result *openAIStreamResult, toolCalls map[int]*openAIToolCallState) error {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content          *string `json:"content"`
				ReasoningContent *string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Function *struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *openAIUsageInfo `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return fmt.Errorf("解析 OpenAI SSE 增量失败：%w（%s）", err, data)
	}
	if chunk.Usage != nil {
		result.Usage = chunk.Usage
	}
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != nil && *choice.Delta.Content != "" {
			result.Content += *choice.Delta.Content
			result.ContentChunks++
			result.ContentEventIndexes = append(result.ContentEventIndexes, eventIndex)
		}
		if choice.Delta.ReasoningContent != nil {
			result.Reasoning += *choice.Delta.ReasoningContent
		}
		for _, call := range choice.Delta.ToolCalls {
			if call.Index == nil {
				continue
			}
			state := toolCalls[*call.Index]
			if state == nil {
				state = &openAIToolCallState{Index: *call.Index}
				toolCalls[*call.Index] = state
			}
			if call.ID != "" {
				state.ID = call.ID
			}
			if call.Function != nil {
				if call.Function.Name != "" {
					state.Name = call.Function.Name
				}
				state.Arguments += call.Function.Arguments
			}
		}
		if choice.FinishReason != nil {
			result.FinishReason = *choice.FinishReason
		}
	}
	return nil
}

// decodeAnthropicStream 解码 Anthropic SSE 事件列表。
func decodeAnthropicStream(events []sseEvent) (anthropicStreamResult, error) {
	result := anthropicStreamResult{}
	blockTypes := map[int]string{}
	toolBuilders := map[int]*anthropicToolUse{}
	toolRaw := map[int]*strings.Builder{}
	for index, event := range events {
		result.EventNames = append(result.EventNames, event.Name)
		if event.Data == "" {
			continue
		}
		if event.Name == "error" {
			result.Errors = append(result.Errors, json.RawMessage(event.Data))
			result.ErrorIndexes = append(result.ErrorIndexes, index)
			continue
		}
		if err := decodeAnthropicStreamEvent(event, index, &result, blockTypes, toolBuilders, toolRaw); err != nil {
			return result, err
		}
	}
	for _, blockIndex := range sortedToolIndexes(toolBuilders) {
		use := toolBuilders[blockIndex]
		if builder := toolRaw[blockIndex]; builder != nil && builder.Len() > 0 {
			input := map[string]any{}
			if err := json.Unmarshal([]byte(builder.String()), &input); err != nil {
				return result, fmt.Errorf("解析 Anthropic 流式工具参数失败：%w（%s）", err, builder.String())
			}
			use.Input = input
		}
		if use.Input == nil {
			use.Input = map[string]any{}
		}
		result.ToolUses = append(result.ToolUses, *use)
	}
	return result, nil
}

// decodeAnthropicStreamEvent 解析一条具名 Anthropic SSE 事件。
func decodeAnthropicStreamEvent(
	event sseEvent,
	eventIndex int,
	result *anthropicStreamResult,
	blockTypes map[int]string,
	toolBuilders map[int]*anthropicToolUse,
	toolRaw map[int]*strings.Builder,
) error {
	var payload struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Content struct {
			Type      string         `json:"type"`
			Text      string         `json:"text"`
			Thinking  string         `json:"thinking"`
			Signature string         `json:"signature"`
			Data      string         `json:"data"`
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Input     map[string]any `json:"input"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			Signature   string `json:"signature"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
	}
	if err := json.Unmarshal([]byte(event.Data), &payload); err != nil {
		return fmt.Errorf("解析 Anthropic SSE 事件失败：%w（%s）", err, event.Data)
	}
	switch event.Name {
	case "message_start":
		result.Started = true
	case "content_block_start":
		result.startContentBlock(payload.Index, payload.Content.Type, payload.Content.ID, payload.Content.Name, payload.Content.Input, blockTypes, toolBuilders, toolRaw)
	case "content_block_delta":
		result.applyContentDelta(eventIndex, payload.Index, payload.Delta.Type, payload.Delta.Text, payload.Delta.Thinking, payload.Delta.PartialJSON, blockTypes, toolRaw)
	case "message_delta":
		result.StopReason = payload.Delta.StopReason
	case "message_stop":
		result.Stopped = true
	case "error":
		result.Errors = append(result.Errors, json.RawMessage(event.Data))
		result.ErrorIndexes = append(result.ErrorIndexes, eventIndex)
	}
	return nil
}

// startContentBlock 登记一个流式内容块。
func (r *anthropicStreamResult) startContentBlock(
	index int,
	kind string,
	id string,
	name string,
	input map[string]any,
	blockTypes map[int]string,
	toolBuilders map[int]*anthropicToolUse,
	toolRaw map[int]*strings.Builder,
) {
	blockTypes[index] = kind
	if kind == "tool_use" {
		toolBuilders[index] = &anthropicToolUse{ID: id, Name: name, Input: input}
		toolRaw[index] = &strings.Builder{}
	}
}

// applyContentDelta 应用一个流式内容块增量。
func (r *anthropicStreamResult) applyContentDelta(
	eventIndex int,
	index int,
	kind string,
	text string,
	thinking string,
	partialJSON string,
	blockTypes map[int]string,
	toolRaw map[int]*strings.Builder,
) {
	switch kind {
	case "text_delta":
		r.Text += text
		r.TextDeltas++
		r.TextEventIndexes = append(r.TextEventIndexes, eventIndex)
	case "thinking_delta":
		r.Thinking += thinking
		r.ThinkingDeltas++
	case "input_json_delta":
		if blockTypes[index] == "tool_use" {
			if builder := toolRaw[index]; builder != nil {
				builder.WriteString(partialJSON)
			}
		}
	}
}

// sortedToolIndexes 返回有序的工具索引。
func sortedToolIndexes[T any](values map[int]T) []int {
	indexes := make([]int, 0, len(values))
	for index := range values {
		indexes = append(indexes, index)
	}
	for i := 1; i < len(indexes); i++ {
		for j := i - 1; j >= 0 && indexes[j] > indexes[j+1]; j-- {
			indexes[j], indexes[j+1] = indexes[j+1], indexes[j]
		}
	}
	return indexes
}

// ----- 同协议转发验收 -----

// checkOpenAIBasic 核验 OpenAI→OpenAI 非流式基础响应。
func (v *verifier) checkOpenAIBasic() (string, error) {
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions",
		credentialBearer, false, openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:basic"))
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("OpenAI→OpenAI 基础请求", result)
	}
	completion, err := decodeOpenAICompletion(result)
	if err != nil {
		return "", err
	}
	message, err := completionMessage(completion)
	if err != nil {
		return "", err
	}
	if !strings.Contains(openAIMessageText(message), "基础仿真响应正常") {
		return "", fmt.Errorf("基础响应正文 = %q", openAIMessageText(message))
	}
	if completion.Usage == nil {
		return "", errors.New("基础响应缺少 usage")
	}
	return "正文与 usage 均符合预期", nil
}

// completionMessage 取出非流式响应的唯一助手消息。
func completionMessage(completion openAICompletion) (openAIMessage, error) {
	if len(completion.Choices) != 1 {
		return openAIMessage{}, fmt.Errorf("choices 数量 = %d，期望 1", len(completion.Choices))
	}
	message := completion.Choices[0].Message
	if message.Content == nil {
		return openAIMessage{}, errors.New("助手消息缺少 content")
	}
	return message, nil
}

// openAIMessageText 安全读取助手消息正文。
func openAIMessageText(message openAIMessage) string {
	if message.Content == nil {
		return ""
	}
	return *message.Content
}

// checkOpenAIStreamFast 核验 OpenAI→OpenAI 高频流式增量与 [DONE] 收尾。
func (v *verifier) checkOpenAIStreamFast() (string, error) {
	body := openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:stream-fast")
	body["stream"] = true
	body["stream_options"] = map[string]any{"include_usage": true}
	stream, err := v.readRelayStream(v.longTerm, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeOpenAIStream(stream.Events)
	if err != nil {
		return "", err
	}
	if !decoded.Done {
		return "", errors.New("流式响应缺少 [DONE] 收尾")
	}
	if decoded.ContentChunks < 50 {
		return "", fmt.Errorf("正文增量帧数 = %d，期望大量连续增量", decoded.ContentChunks)
	}
	if !strings.Contains(decoded.Content, "高频流式性能测试") || !strings.Contains(decoded.Content, "流式数据段落") {
		return "", fmt.Errorf("拼接正文不完整（%d 字符）", len(decoded.Content))
	}
	if decoded.Usage == nil {
		return "", errors.New("流式响应缺少 usage 分片")
	}
	return fmt.Sprintf("收到 %d 个正文增量并以 [DONE] 收尾", decoded.ContentChunks), nil
}

// streamBody 把事件列表还原为可读的错误片段。
func streamBody(stream streamResult) []byte {
	parts := make([]string, 0, len(stream.Events))
	for _, event := range stream.Events {
		parts = append(parts, event.Name+event.Data)
	}
	return []byte(strings.Join(parts, "\n"))
}

// checkOpenAIReasoning 核验 OpenAI→OpenAI 推理内容的非流式与流式输出。
func (v *verifier) checkOpenAIReasoning() (string, error) {
	nonStream, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions",
		credentialBearer, false, openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:reasoning"))
	if err != nil {
		return "", err
	}
	if nonStream.Status != http.StatusOK {
		return "", statusError("OpenAI→OpenAI 推理非流式", nonStream)
	}
	completion, err := decodeOpenAICompletion(nonStream)
	if err != nil {
		return "", err
	}
	message, err := completionMessage(completion)
	if err != nil {
		return "", err
	}
	if !strings.Contains(message.ReasoningContent, "第一步") || !strings.Contains(openAIMessageText(message), "完整推理过程") {
		return "", fmt.Errorf("非流式推理输出 reasoning=%q content=%q", message.ReasoningContent, openAIMessageText(message))
	}
	body := openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:reasoning")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("推理流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeOpenAIStream(stream.Events)
	if err != nil {
		return "", err
	}
	if !strings.Contains(decoded.Reasoning, "第一步") || !strings.Contains(decoded.Content, "完整推理过程") {
		return "", fmt.Errorf("流式推理输出 reasoning=%q content=%q", decoded.Reasoning, decoded.Content)
	}
	if !decoded.Done {
		return "", errors.New("流式推理缺少 [DONE]")
	}
	return "非流式与流式均带出 reasoning_content 与 content", nil
}

// checkAnthropicBasic 核验 Anthropic→Anthropic 非流式基础响应。
func (v *verifier) checkAnthropicBasic() (string, error) {
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/messages", credentialAPIKey, true,
		anthropicMessagesRequest("provider/mock-anthropic/"+mockAnthropicModel, "@mock:basic"))
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("Anthropic→Anthropic 基础请求", result)
	}
	message, err := decodeAnthropicMessage(result)
	if err != nil {
		return "", err
	}
	if message.Type != "message" {
		return "", fmt.Errorf("响应 type = %q，期望 message", message.Type)
	}
	if !strings.Contains(anthropicText(message), "基础仿真响应正常") {
		return "", fmt.Errorf("text 块内容 = %q", anthropicText(message))
	}
	return "type=message 且 text 块内容正确", nil
}

// anthropicText 拼接响应中的全部 text 块。
func anthropicText(message anthropicMessage) string {
	var builder strings.Builder
	for _, block := range message.Content {
		if blockType(block) == "text" {
			builder.WriteString(blockText(block))
		}
	}
	return builder.String()
}

// anthropicBlockTypes 返回响应内容块类型列表。
func anthropicBlockTypes(message anthropicMessage) []string {
	types := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		types = append(types, blockType(block))
	}
	return types
}

// blockType 读取内容块的 type 字段。
func blockType(block map[string]any) string {
	value, _ := block["type"].(string)
	return value
}

// blockText 读取内容块的 text 字段。
func blockText(block map[string]any) string {
	value, _ := block["text"].(string)
	return value
}

// anthropicToolUses 从非流式响应中提取工具调用。
func anthropicToolUses(message anthropicMessage) []anthropicToolUse {
	uses := make([]anthropicToolUse, 0)
	for _, block := range message.Content {
		if blockType(block) != "tool_use" {
			continue
		}
		use := anthropicToolUse{}
		use.ID, _ = block["id"].(string)
		use.Name, _ = block["name"].(string)
		use.Input, _ = block["input"].(map[string]any)
		uses = append(uses, use)
	}
	return uses
}

// checkAnthropicStreamFast 核验 Anthropic→Anthropic 完整流式事件序列。
func (v *verifier) checkAnthropicStreamFast() (string, error) {
	body := anthropicMessagesRequest("provider/mock-anthropic/"+mockAnthropicModel, "@mock:stream-fast")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeAnthropicStream(stream.Events)
	if err != nil {
		return "", err
	}
	if err := requireAnthropicStreamLifecycle(decoded); err != nil {
		return "", err
	}
	if !strings.Contains(decoded.Text, "高频流式性能测试") {
		return "", fmt.Errorf("流式正文 = %q", decoded.Text)
	}
	return "message_start→content_block_*→message_delta→message_stop 完整", nil
}

// requireAnthropicStreamLifecycle 核验 Anthropic 流式事件顺序与终止。
func requireAnthropicStreamLifecycle(decoded anthropicStreamResult) error {
	if !decoded.Started || !decoded.Stopped {
		return fmt.Errorf("流式生命周期 started=%v stopped=%v", decoded.Started, decoded.Stopped)
	}
	startIndex := eventNameIndex(decoded.EventNames, "message_start")
	blockIndex := eventNameIndex(decoded.EventNames, "content_block_start")
	deltaIndex := eventNameIndex(decoded.EventNames, "message_delta")
	stopIndex := eventNameIndex(decoded.EventNames, "message_stop")
	if startIndex < 0 || blockIndex < 0 || deltaIndex < 0 || stopIndex < 0 {
		return fmt.Errorf("流式事件顺序不完整：%v", decoded.EventNames)
	}
	if startIndex >= blockIndex || blockIndex >= deltaIndex || deltaIndex >= stopIndex {
		return fmt.Errorf("流式事件顺序不完整：%v", decoded.EventNames)
	}
	return nil
}

// eventNameIndex 返回事件名首次出现的下标。
func eventNameIndex(names []string, target string) int {
	for index, name := range names {
		if name == target {
			return index
		}
	}
	return -1
}

// checkAnthropicRedactedThinking 核验加密思考块、可见思考块与正文块同时返回。
func (v *verifier) checkAnthropicRedactedThinking() (string, error) {
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/messages", credentialAPIKey, true,
		anthropicMessagesRequest("provider/mock-anthropic/"+mockAnthropicModel, "@mock:redacted-thinking"))
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("Anthropic→Anthropic 加密思考块", result)
	}
	message, err := decodeAnthropicMessage(result)
	if err != nil {
		return "", err
	}
	types := anthropicBlockTypes(message)
	if !containsString(types, "redacted_thinking") || !containsString(types, "thinking") || !containsString(types, "text") {
		return "", fmt.Errorf("内容块类型 = %v，期望同时包含 redacted_thinking、thinking 与 text", types)
	}
	return "redacted_thinking、thinking 与 text 块齐全", nil
}

// containsString 判断字符串切片是否包含目标值。
func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ----- 跨协议双向转换验收 -----

// checkOpenAIToAnthropicMultimodal 核验 OpenAI 客户端向 Anthropic 上游传递图片。
func (v *verifier) checkOpenAIToAnthropicMultimodal() (string, error) {
	body := map[string]any{
		"model": "group/" + routingGroupName + "/" + routingModelName,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": "@mock:multimodal 请识别图片"},
				{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + mockImageBase64}},
			},
		}},
	}
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("OpenAI→Anthropic 多模态", result)
	}
	completion, err := decodeOpenAICompletion(result)
	if err != nil {
		return "", err
	}
	message, err := completionMessage(completion)
	if err != nil {
		return "", err
	}
	if !strings.Contains(openAIMessageText(message), "1 张图片") {
		return "", fmt.Errorf("多模态响应正文 = %q", openAIMessageText(message))
	}
	return "Anthropic 上游正确识别 1 张图片", nil
}

// checkOpenAIToAnthropicReasoning 核验 OpenAI 客户端接收 Anthropic 上游推理增量。
func (v *verifier) checkOpenAIToAnthropicReasoning() (string, error) {
	body := openAIChatRequest("group/"+routingGroupName+"/"+routingModelName, "@mock:reasoning")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("推理流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeOpenAIStream(stream.Events)
	if err != nil {
		return "", err
	}
	if decoded.Reasoning == "" || decoded.Content == "" {
		return "", fmt.Errorf("推理流式输出 reasoning=%q content=%q", decoded.Reasoning, decoded.Content)
	}
	if !decoded.Done {
		return "", errors.New("推理流式响应缺少 [DONE]")
	}
	return "收到 reasoning_content 与正文增量并以 [DONE] 收尾", nil
}

// toolCallMessage 把工具调用还原为 OpenAI 历史助手消息。
func toolCallMessage(call openAIToolCallState) map[string]any {
	return map[string]any{
		"role":    "assistant",
		"content": nil,
		"tool_calls": []map[string]any{{
			"id":   call.ID,
			"type": "function",
			"function": map[string]any{
				"name":      call.Name,
				"arguments": call.Arguments,
			},
		}},
	}
}

// toolResultMessage 构造 OpenAI 工具结果消息。
func toolResultMessage(callID string, content string) map[string]any {
	return map[string]any{"role": "tool", "tool_call_id": callID, "content": content}
}

// inspectTools 是 OpenAI 客户端多轮工具闭环使用的工具定义。
func inspectTools() []map[string]any {
	return []map[string]any{{
		"type": "function",
		"function": map[string]any{
			"name":        "inspect_env",
			"description": "检查运行环境",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"stage": map[string]any{"type": "integer"}},
			},
		},
	}}
}

// checkOpenAIToAnthropicToolChain 核验 OpenAI 客户端经 Anthropic 上游完成 3 轮工具闭环。
func (v *verifier) checkOpenAIToAnthropicToolChain() (string, error) {
	model := "group/" + routingGroupName + "/" + routingModelName
	messages := []map[string]any{{"role": "user", "content": "@mock:tool-chain 开始检查"}}
	firstCall, err := v.runOpenAIToolRound(model, messages)
	if err != nil {
		return "", fmt.Errorf("第 1 轮：%w", err)
	}
	if len(firstCall) != 1 || firstCall[0].Name != "inspect_env" || firstCall[0].ID == "" {
		return "", fmt.Errorf("第 1 轮工具调用 = %#v", firstCall)
	}
	messages = append(messages, toolCallMessage(firstCall[0]), toolResultMessage(firstCall[0].ID, "stage1-ok"))
	secondCall, err := v.runOpenAIToolRound(model, messages)
	if err != nil {
		return "", fmt.Errorf("第 2 轮：%w", err)
	}
	if len(secondCall) != 1 || secondCall[0].Name != "inspect_env" || secondCall[0].ID == "" {
		return "", fmt.Errorf("第 2 轮工具调用 = %#v", secondCall)
	}
	messages = append(messages, toolCallMessage(secondCall[0]), toolResultMessage(secondCall[0].ID, "stage2-ok"))
	final, err := v.runOpenAIToolFinalRound(model, messages)
	if err != nil {
		return "", fmt.Errorf("第 3 轮：%w", err)
	}
	if !strings.Contains(final.Content, "stage1-ok") || !strings.Contains(final.Content, "stage2-ok") {
		return "", fmt.Errorf("最终正文未包含两轮工具结果：%q", final.Content)
	}
	return "3 轮工具闭环完整，最终正文包含两轮结果", nil
}

// runOpenAIToolRound 执行一轮要求工具调用的流式请求。
func (v *verifier) runOpenAIToolRound(model string, messages []map[string]any) ([]openAIToolCallState, error) {
	body := map[string]any{
		"model":    model,
		"stream":   true,
		"messages": messages,
		"tools":    inspectTools(),
	}
	decoded, err := v.readOpenAIStreamBody(body)
	if err != nil {
		return nil, err
	}
	if decoded.FinishReason != "tool_calls" {
		return nil, fmt.Errorf("finish_reason = %q，期望 tool_calls", decoded.FinishReason)
	}
	if len(decoded.ToolCalls) != 1 {
		return nil, fmt.Errorf("工具调用数量 = %d，期望 1", len(decoded.ToolCalls))
	}
	return decoded.ToolCalls, nil
}

// runOpenAIToolFinalRound 执行工具闭环最后一轮并返回最终文本。
func (v *verifier) runOpenAIToolFinalRound(model string, messages []map[string]any) (openAIStreamResult, error) {
	body := map[string]any{
		"model":    model,
		"stream":   true,
		"messages": messages,
		"tools":    inspectTools(),
	}
	decoded, err := v.readOpenAIStreamBody(body)
	if err != nil {
		return decoded, err
	}
	if decoded.FinishReason != "stop" || !decoded.Done {
		return decoded, fmt.Errorf("最终轮 finish_reason=%q done=%v", decoded.FinishReason, decoded.Done)
	}
	return decoded, nil
}

// readOpenAIStreamBody 发起 OpenAI 流式请求并解码。
func (v *verifier) readOpenAIStreamBody(body map[string]any) (openAIStreamResult, error) {
	stream, err := v.readRelayStream(v.longTerm, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return openAIStreamResult{}, err
	}
	if stream.Status != http.StatusOK {
		return openAIStreamResult{}, fmt.Errorf("流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	return decodeOpenAIStream(stream.Events)
}

// checkAnthropicToOpenAIMultimodal 核验 Anthropic 客户端向 OpenAI 上游传递图片。
func (v *verifier) checkAnthropicToOpenAIMultimodal() (string, error) {
	body := map[string]any{
		"model":      "provider/mock-openai/" + mockOpenAIModel,
		"max_tokens": 256,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": "@mock:multimodal 请识别图片"},
				{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": mockImageBase64}},
			},
		}},
	}
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("Anthropic→OpenAI 多模态", result)
	}
	message, err := decodeAnthropicMessage(result)
	if err != nil {
		return "", err
	}
	if !strings.Contains(anthropicText(message), "1 张图片") {
		return "", fmt.Errorf("多模态响应正文 = %q", anthropicText(message))
	}
	return "OpenAI 上游正确识别 1 张图片", nil
}

// checkAnthropicToOpenAIReasoning 核验 Anthropic 客户端接收 OpenAI 上游推理增量。
func (v *verifier) checkAnthropicToOpenAIReasoning() (string, error) {
	body := anthropicMessagesRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:reasoning")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("推理流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeAnthropicStream(stream.Events)
	if err != nil {
		return "", err
	}
	if decoded.ThinkingDeltas == 0 || decoded.TextDeltas == 0 || !decoded.Stopped {
		return "", fmt.Errorf("thinking_delta=%d text_delta=%d stopped=%v", decoded.ThinkingDeltas, decoded.TextDeltas, decoded.Stopped)
	}
	if !strings.Contains(decoded.Thinking, "第一步") || !strings.Contains(decoded.Text, "完整推理过程") {
		return "", fmt.Errorf("流式推理输出 thinking=%q text=%q", decoded.Thinking, decoded.Text)
	}
	return "收到 thinking_delta、text_delta 与 message_stop", nil
}

// parallelTools 是 Anthropic 客户端并行工具调用使用的工具定义。
func parallelTools() []map[string]any {
	return []map[string]any{
		{
			"name":         "get_weather",
			"description":  "查询天气",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
		},
		{
			"name":         "get_clock",
			"description":  "查询时间",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"timezone": map[string]any{"type": "string"}}},
		},
	}
}

// anthropicAssistantToolMessage 把工具调用还原为 Anthropic 历史助手消息。
func anthropicAssistantToolMessage(uses []anthropicToolUse) map[string]any {
	blocks := make([]map[string]any, 0, len(uses))
	for _, use := range uses {
		input := use.Input
		if input == nil {
			input = map[string]any{}
		}
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": use.ID, "name": use.Name, "input": input})
	}
	return map[string]any{"role": "assistant", "content": blocks}
}

// anthropicToolResultMessage 构造 Anthropic 工具结果用户消息。
func anthropicToolResultMessage(uses []anthropicToolUse, results []string) map[string]any {
	blocks := make([]map[string]any, 0, len(uses))
	for index, use := range uses {
		content := ""
		if index < len(results) {
			content = results[index]
		}
		blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": use.ID, "content": content})
	}
	return map[string]any{"role": "user", "content": blocks}
}

// checkAnthropicToOpenAIToolParallel 核验非流式 2 轮并行工具闭环。
func (v *verifier) checkAnthropicToOpenAIToolParallel() (string, error) {
	model := "provider/mock-openai/" + mockOpenAIModel
	messages := []map[string]any{{"role": "user", "content": "@mock:tool-parallel 开始并行调用"}}
	result, err := v.callAnthropicTools(model, messages, false)
	if err != nil {
		return "", fmt.Errorf("第 1 轮：%w", err)
	}
	if result.stopReason != "tool_use" {
		return "", fmt.Errorf("首轮 stop_reason = %q，期望 tool_use", result.stopReason)
	}
	if err := requireParallelToolUses(result.uses); err != nil {
		return "", err
	}
	messages = append(messages,
		anthropicAssistantToolMessage(result.uses),
		anthropicToolResultMessage(result.uses, []string{"sunny-25c", "12:30"}))
	final, err := v.callAnthropicTools(model, messages, false)
	if err != nil {
		return "", fmt.Errorf("第 2 轮：%w", err)
	}
	if err := requireParallelToolFinal(final); err != nil {
		return "", err
	}
	return "2 轮并行工具闭环完整，最终正文包含两个工具结果", nil
}

// anthropicToolRound 是一轮 Anthropic 工具请求的结果。
type anthropicToolRound struct {
	stopReason string
	text       string
	uses       []anthropicToolUse
}

// callAnthropicTools 发起一次带并行工具定义的 Anthropic 请求。
func (v *verifier) callAnthropicTools(model string, messages []map[string]any, stream bool) (anthropicToolRound, error) {
	body := map[string]any{
		"model":      model,
		"max_tokens": 256,
		"messages":   messages,
		"tools":      parallelTools(),
	}
	if stream {
		body["stream"] = true
		decoded, err := v.readAnthropicStreamBody(body)
		if err != nil {
			return anthropicToolRound{}, err
		}
		return anthropicToolRound{stopReason: decoded.StopReason, text: decoded.Text, uses: decoded.ToolUses}, nil
	}
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return anthropicToolRound{}, err
	}
	if result.Status != http.StatusOK {
		return anthropicToolRound{}, statusError("Anthropic→OpenAI 并行工具", result)
	}
	message, err := decodeAnthropicMessage(result)
	if err != nil {
		return anthropicToolRound{}, err
	}
	return anthropicToolRound{stopReason: message.StopReason, text: anthropicText(message), uses: anthropicToolUses(message)}, nil
}

// readAnthropicStreamBody 发起 Anthropic 流式请求并解码。
func (v *verifier) readAnthropicStreamBody(body map[string]any) (anthropicStreamResult, error) {
	stream, err := v.readRelayStream(v.longTerm, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return anthropicStreamResult{}, err
	}
	if stream.Status != http.StatusOK {
		return anthropicStreamResult{}, fmt.Errorf("流式请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	return decodeAnthropicStream(stream.Events)
}

// requireParallelToolUses 核验首轮返回 2 个匹配入参工具的 tool_use 块。
func requireParallelToolUses(uses []anthropicToolUse) error {
	if len(uses) != 2 {
		return fmt.Errorf("tool_use 数量 = %d，期望 2", len(uses))
	}
	if uses[0].Name != "get_weather" || uses[1].Name != "get_clock" {
		return fmt.Errorf("tool_use 名称 = [%s %s]，期望 [get_weather get_clock]", uses[0].Name, uses[1].Name)
	}
	if uses[0].ID == "" || uses[1].ID == "" {
		return errors.New("tool_use 缺少 id")
	}
	return nil
}

// requireParallelToolFinal 核验第二轮最终文本同时包含两个工具结果。
func requireParallelToolFinal(round anthropicToolRound) error {
	if round.stopReason != "end_turn" {
		return fmt.Errorf("stop_reason = %q，期望 end_turn", round.stopReason)
	}
	if !strings.Contains(round.text, "sunny-25c") || !strings.Contains(round.text, "12:30") {
		return fmt.Errorf("最终正文未包含两个工具结果：%q", round.text)
	}
	return nil
}

// checkAnthropicToOpenAIToolParallelStream 核验流式 2 轮并行工具闭环。
func (v *verifier) checkAnthropicToOpenAIToolParallelStream() (string, error) {
	model := "provider/mock-openai/" + mockOpenAIModel
	messages := []map[string]any{{"role": "user", "content": "@mock:tool-parallel 开始并行调用"}}
	first, err := v.callAnthropicTools(model, messages, true)
	if err != nil {
		return "", fmt.Errorf("第 1 轮：%w", err)
	}
	if first.stopReason != "tool_use" {
		return "", fmt.Errorf("首轮流式 stop_reason = %q，期望 tool_use", first.stopReason)
	}
	if err := requireParallelToolUses(first.uses); err != nil {
		return "", err
	}
	messages = append(messages,
		anthropicAssistantToolMessage(first.uses),
		anthropicToolResultMessage(first.uses, []string{"sunny-25c", "12:30"}))
	second, err := v.callAnthropicTools(model, messages, true)
	if err != nil {
		return "", fmt.Errorf("第 2 轮：%w", err)
	}
	if err := requireParallelToolFinal(second); err != nil {
		return "", err
	}
	return "流式 2 轮并行工具闭环完整", nil
}

// ----- 故障兜底与错误验收 -----

// checkModelGroupFallback 核验模型组按成员顺序自动切换故障节点。
func (v *verifier) checkModelGroupFallback() (string, error) {
	v.mock.Server.Observer().Reset()
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions", credentialBearer, false,
		openAIChatRequest("group/"+fallbackGroupName+"/"+fallbackModelName, "@mock:basic"))
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("模型组故障兜底", result)
	}
	completion, err := decodeOpenAICompletion(result)
	if err != nil {
		return "", err
	}
	message, err := completionMessage(completion)
	if err != nil {
		return "", err
	}
	if !strings.Contains(openAIMessageText(message), "基础仿真响应正常") {
		return "", fmt.Errorf("兜底后响应正文 = %q", openAIMessageText(message))
	}
	records := v.mock.Server.Observer().Recent(0)
	failIndex, goodIndex := -1, -1
	for index, record := range records {
		if record.Model == mockFailSourceModel && record.StatusCode == http.StatusServiceUnavailable {
			failIndex = index
		}
		if record.Model == mockOpenAIModel && record.StatusCode == http.StatusOK {
			goodIndex = index
		}
	}
	if failIndex < 0 || goodIndex < 0 {
		return "", fmt.Errorf("上游观测记录缺少故障或兜底调用：%+v", records)
	}
	if failIndex > goodIndex {
		return "", errors.New("上游观测顺序不是先故障后兜底")
	}
	return "故障节点 503 后自动切换 mock-gpt 成功", nil
}

// checkUpstream429OpenAI 核验 OpenAI 端点流式请求的前置 429 透传。
func (v *verifier) checkUpstream429OpenAI() (string, error) {
	body := openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:error-429")
	body["stream"] = true
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusTooManyRequests {
		return "", fmt.Errorf("OpenAI 前置错误返回 %d，期望 429（不能是假 200 SSE）：%s", result.Status, result.excerpt())
	}
	if contentType := result.Header.Get("Content-Type"); strings.Contains(contentType, "text/event-stream") {
		return "", fmt.Errorf("OpenAI 前置错误被渲染成 SSE：%s", contentType)
	}
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		return "", fmt.Errorf("解析 OpenAI 429 错误失败：%w（%s）", err, result.excerpt())
	}
	if payload.Error.Type != "rate_limit_error" || payload.Error.Message == "" {
		return "", fmt.Errorf("OpenAI 429 错误结构 = %s", result.excerpt())
	}
	return "返回 HTTP 429 与 OpenAI 原生 rate_limit_error", nil
}

// checkUpstream429Anthropic 核验 Anthropic 端点流式请求的前置 429 透传。
func (v *verifier) checkUpstream429Anthropic() (string, error) {
	body := anthropicMessagesRequest("provider/mock-anthropic/"+mockAnthropicModel, "@mock:error-429")
	body["stream"] = true
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusTooManyRequests {
		return "", fmt.Errorf("Anthropic 前置错误返回 %d，期望 429（不能是假 200 SSE）：%s", result.Status, result.excerpt())
	}
	if contentType := result.Header.Get("Content-Type"); strings.Contains(contentType, "text/event-stream") {
		return "", fmt.Errorf("Anthropic 前置错误被渲染成 SSE：%s", contentType)
	}
	var payload struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		return "", fmt.Errorf("解析 Anthropic 429 错误失败：%w（%s）", err, result.excerpt())
	}
	if payload.Type != "error" || payload.Error.Type != "rate_limit_error" || payload.Error.Message == "" {
		return "", fmt.Errorf("Anthropic 429 错误结构 = %s", result.excerpt())
	}
	return "返回 HTTP 429 与 Anthropic 原生 rate_limit_error", nil
}

// checkMidStreamErrorOpenAI 核验 OpenAI 流式请求在上游中途错误后收到流内错误事件。
func (v *verifier) checkMidStreamErrorOpenAI() (string, error) {
	body := openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:stream-error-mid")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/chat/completions", credentialBearer, false, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("流式中途错误请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeOpenAIStream(stream.Events)
	if err != nil {
		return "", err
	}
	if decoded.Content == "" || len(decoded.ContentEventIndexes) == 0 {
		return "", errors.New("中途错误前没有收到部分正常正文增量")
	}
	if len(decoded.ErrorIndexes) == 0 {
		return "", fmt.Errorf("未收到协议流内错误事件：上游注入中途错误后，客户端收到正常终止（done=%v finish=%q）", decoded.Done, decoded.FinishReason)
	}
	if decoded.ErrorIndexes[0] < decoded.ContentEventIndexes[0] {
		return "", errors.New("流内错误事件出现在正文增量之前")
	}
	if decoded.Done {
		return "", errors.New("流内错误事件之后仍收到 [DONE] 正常结束标记")
	}
	return "先收到部分正文增量，随后收到 OpenAI 流内错误事件并干净结束", nil
}

// checkMidStreamErrorAnthropic 核验 Anthropic 流式请求在上游中途错误后收到流内错误事件。
func (v *verifier) checkMidStreamErrorAnthropic() (string, error) {
	body := anthropicMessagesRequest("provider/mock-anthropic/"+mockAnthropicModel, "@mock:stream-error-mid")
	body["stream"] = true
	stream, err := v.readRelayStream(v.longTerm, "/v1/messages", credentialAPIKey, true, body)
	if err != nil {
		return "", err
	}
	if stream.Status != http.StatusOK {
		return "", fmt.Errorf("流式中途错误请求返回 %d：%s", stream.Status, excerptText(streamBody(stream)))
	}
	decoded, err := decodeAnthropicStream(stream.Events)
	if err != nil {
		return "", err
	}
	if decoded.Text == "" || len(decoded.TextEventIndexes) == 0 {
		return "", errors.New("中途错误前没有收到部分正常正文增量")
	}
	if len(decoded.ErrorIndexes) == 0 {
		return "", fmt.Errorf("未收到协议流内错误事件：上游注入中途错误后，客户端收到正常终止（stopped=%v stop_reason=%q）", decoded.Stopped, decoded.StopReason)
	}
	if decoded.ErrorIndexes[0] < decoded.TextEventIndexes[0] {
		return "", errors.New("流内错误事件出现在正文增量之前")
	}
	if decoded.Stopped {
		return "", errors.New("流内错误事件之后仍收到 message_stop 正常结束事件")
	}
	return "先收到部分正文增量，随后收到 Anthropic 流内错误事件并干净结束", nil
}
