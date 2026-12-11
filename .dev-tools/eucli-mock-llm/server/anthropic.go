package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"devtools/eucli-mock-llm/engine"
)

const (
	// anthropicDefaultSignature 在场景未提供思考签名时作为占位签名，保证 thinking 块完整。
	anthropicDefaultSignature = "sig_mock"
	// anthropicDefaultToolArgChunkSize 是工具参数流式分片的默认字符数。
	anthropicDefaultToolArgChunkSize = 16
)

// 以下负载类型严格对齐 Anthropic Messages 协议的原生 JSON 形态，
// 供非流式响应与流式 SSE 事件共用。
type (
	anthropicErrorPayload struct {
		Type  string               `json:"type"`
		Error anthropicErrorDetail `json:"error"`
	}

	anthropicErrorDetail struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}

	anthropicModelEntry struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		DisplayName string `json:"display_name"`
	}

	anthropicModelListPayload struct {
		Data    []anthropicModelEntry `json:"data"`
		HasMore bool                  `json:"has_more"`
		FirstID string                `json:"first_id"`
		LastID  string                `json:"last_id"`
	}

	anthropicUsagePayload struct {
		InputTokens              int  `json:"input_tokens"`
		OutputTokens             int  `json:"output_tokens"`
		CacheReadInputTokens     *int `json:"cache_read_input_tokens,omitempty"`
		CacheCreationInputTokens *int `json:"cache_creation_input_tokens,omitempty"`
	}

	anthropicMessagePayload struct {
		ID           string                `json:"id"`
		Type         string                `json:"type"`
		Role         string                `json:"role"`
		Model        string                `json:"model"`
		Content      []any                 `json:"content"`
		StopReason   *string               `json:"stop_reason"`
		StopSequence *string               `json:"stop_sequence"`
		Usage        anthropicUsagePayload `json:"usage"`
	}

	// anthropicTextBlock 同时用于正文块与流式起始块的序列化。
	anthropicTextBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}

	anthropicThinkingBlock struct {
		Type      string `json:"type"`
		Thinking  string `json:"thinking"`
		Signature string `json:"signature"`
	}

	anthropicRedactedThinkingBlock struct {
		Type string `json:"type"`
		Data string `json:"data"`
	}

	anthropicToolUseBlock struct {
		Type  string         `json:"type"`
		ID    string         `json:"id"`
		Name  string         `json:"name"`
		Input map[string]any `json:"input"`
	}

	anthropicMessageStartEvent struct {
		Type    string                  `json:"type"`
		Message anthropicMessagePayload `json:"message"`
	}

	anthropicBlockStartEvent struct {
		Type         string `json:"type"`
		Index        int    `json:"index"`
		ContentBlock any    `json:"content_block"`
	}

	anthropicBlockDeltaEvent struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
		Delta any    `json:"delta"`
	}

	anthropicBlockStopEvent struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
	}

	anthropicTextDelta struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}

	anthropicThinkingDelta struct {
		Type     string `json:"type"`
		Thinking string `json:"thinking"`
	}

	anthropicSignatureDelta struct {
		Type      string `json:"type"`
		Signature string `json:"signature"`
	}

	anthropicInputJSONDelta struct {
		Type        string `json:"type"`
		PartialJSON string `json:"partial_json"`
	}

	anthropicMessageDeltaEvent struct {
		Type  string `json:"type"`
		Delta struct {
			StopReason   string  `json:"stop_reason"`
			StopSequence *string `json:"stop_sequence"`
		} `json:"delta"`
		Usage struct {
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}

	anthropicMessageStopEvent struct {
		Type string `json:"type"`
	}
)

// 以下类型对应 Anthropic Messages 请求体的解码形态。
type (
	anthropicMessagesRequest struct {
		Model        string                    `json:"model"`
		Stream       bool                      `json:"stream"`
		MaxTokens    *int                      `json:"max_tokens"`
		Temperature  *float64                  `json:"temperature"`
		System       json.RawMessage           `json:"system"`
		Messages     []anthropicRequestMessage `json:"messages"`
		Tools        []anthropicRequestTool    `json:"tools"`
		Thinking     *anthropicThinkingConfig  `json:"thinking"`
		OutputConfig *anthropicOutputConfig    `json:"output_config"`
	}

	anthropicRequestMessage struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}

	anthropicRequestTool struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}

	anthropicThinkingConfig struct {
		Type string `json:"type"`
	}

	anthropicOutputConfig struct {
		Effort string `json:"effort"`
	}

	// anthropicContentBlock 是内容块数组的并集解码形态：按 type 取用对应字段。
	anthropicContentBlock struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
)

// handleAnthropicListModels 是 GET /anthropic/v1/models 的实现。
func (s *Server) handleAnthropicListModels(w http.ResponseWriter, r *http.Request) {
	if !s.checkAnthropicAuth(r) {
		anthropicWriteError(w, http.StatusUnauthorized, "authentication_error", "invalid api key")
		return
	}
	models := s.Engine().Models(engine.ProtocolAnthropic)
	payload := anthropicModelListPayload{Data: make([]anthropicModelEntry, 0, len(models))}
	for _, model := range models {
		displayName := model.DisplayName
		if displayName == "" {
			displayName = model.ID
		}
		payload.Data = append(payload.Data, anthropicModelEntry{
			ID:          model.ID,
			Type:        "model",
			DisplayName: displayName,
		})
	}
	if len(payload.Data) > 0 {
		payload.FirstID = payload.Data[0].ID
		payload.LastID = payload.Data[len(payload.Data)-1].ID
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleAnthropicMessages 是 POST /anthropic/v1/messages 与 POST /v1/messages 的实现。
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	req := engine.Request{
		Protocol: engine.ProtocolAnthropic,
		Path:     r.URL.Path,
		Headers:  flattenHeaders(r.Header),
	}
	if !s.checkAnthropicAuth(r) {
		recordObserved(s.Observer(), start, req, engine.ResolvedTurn{}, http.StatusUnauthorized, false)
		anthropicWriteError(w, http.StatusUnauthorized, "authentication_error", "invalid api key")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		recordObserved(s.Observer(), start, req, engine.ResolvedTurn{}, http.StatusBadRequest, false)
		anthropicWriteError(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败："+err.Error())
		return
	}
	req.RawBody = body
	if err := anthropicDecodeRequest(&req, body); err != nil {
		recordObserved(s.Observer(), start, req, engine.ResolvedTurn{}, http.StatusBadRequest, false)
		anthropicWriteError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	turn, err := s.Engine().Resolve(req)
	if err != nil {
		status, errorType := anthropicResolveFailure(err)
		recordObserved(s.Observer(), start, req, turn, status, false)
		anthropicWriteError(w, status, errorType, err.Error())
		return
	}
	s.anthropicRender(w, r, req, turn, start)
}

// anthropicResolveFailure 把引擎解算失败映射为 Anthropic 原生错误状态与类型。
func anthropicResolveFailure(err error) (int, string) {
	if errors.Is(err, engine.ErrNoScenarioMatched) {
		return http.StatusBadRequest, "invalid_request_error"
	}
	return http.StatusInternalServerError, "api_error"
}

// anthropicDecodeRequest 把请求体解码为协议无关的 engine.Request。
func anthropicDecodeRequest(req *engine.Request, body []byte) error {
	var payload anthropicMessagesRequest
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("请求体不是合法 JSON：%w", err)
	}
	system, err := anthropicParseSystem(payload.System)
	if err != nil {
		return err
	}
	messages, err := anthropicParseMessages(payload.Messages)
	if err != nil {
		return err
	}
	req.Model = payload.Model
	req.Stream = payload.Stream
	req.System = system
	req.Messages = messages
	req.Tools = anthropicParseTools(payload.Tools)
	req.ReasoningEffort = anthropicReasoningEffort(payload)
	req.MaxTokens = payload.MaxTokens
	req.Temperature = payload.Temperature
	return nil
}

// anthropicParseSystem 兼容纯字符串与文本内容块数组两种 system 形态。
func anthropicParseSystem(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if anthropicIsAbsent(trimmed) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", fmt.Errorf("解析 system 字符串失败：%w", err)
		}
		return text, nil
	}
	text, err := anthropicTextBlocks(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析 system 内容块失败：%w", err)
	}
	return text, nil
}

// anthropicParseMessages 把 Anthropic 消息数组逐条归一化。
func anthropicParseMessages(payloads []anthropicRequestMessage) ([]engine.Message, error) {
	messages := make([]engine.Message, 0, len(payloads))
	for index, payload := range payloads {
		message, err := anthropicParseMessage(payload)
		if err != nil {
			return nil, fmt.Errorf("messages[%d] 解析失败：%w", index, err)
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// anthropicParseMessage 兼容纯字符串与内容块数组两种 content 形态。
func anthropicParseMessage(payload anthropicRequestMessage) (engine.Message, error) {
	message := engine.Message{Role: payload.Role}
	trimmed := bytes.TrimSpace(payload.Content)
	if anthropicIsAbsent(trimmed) {
		return message, nil
	}
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &message.Text); err != nil {
			return engine.Message{}, fmt.Errorf("解析消息文本失败：%w", err)
		}
		return message, nil
	}
	var blocks []anthropicContentBlock
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return engine.Message{}, fmt.Errorf("解析消息内容块失败：%w", err)
	}
	for _, block := range blocks {
		if err := anthropicApplyContentBlock(&message, block); err != nil {
			return engine.Message{}, err
		}
	}
	return message, nil
}

// anthropicApplyContentBlock 把单个内容块并入归一化消息。
func anthropicApplyContentBlock(message *engine.Message, block anthropicContentBlock) error {
	switch block.Type {
	case "text":
		message.Text += block.Text
	case "image":
		message.ImageCount++
	case "tool_use":
		arguments, err := anthropicCompactJSON(block.Input)
		if err != nil {
			return fmt.Errorf("tool_use 块 %q 的参数解析失败：%w", block.Name, err)
		}
		message.ToolCalls = append(message.ToolCalls, engine.IncomingToolCall{
			ID:        block.ID,
			Name:      block.Name,
			Arguments: arguments,
		})
	case "tool_result":
		content, err := anthropicParseToolResultContent(block.Content)
		if err != nil {
			return fmt.Errorf("tool_result 块 %q 的内容解析失败：%w", block.ToolUseID, err)
		}
		message.ToolResults = append(message.ToolResults, engine.IncomingToolResult{
			ToolCallID: block.ToolUseID,
			Content:    content,
			IsError:    block.IsError,
		})
	}
	return nil
}

// anthropicParseToolResultContent 兼容纯字符串与文本内容块数组两种工具结果形态。
func anthropicParseToolResultContent(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if anthropicIsAbsent(trimmed) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var content string
		if err := json.Unmarshal(trimmed, &content); err != nil {
			return "", fmt.Errorf("解析工具结果字符串失败：%w", err)
		}
		return content, nil
	}
	return anthropicTextBlocks(trimmed)
}

// anthropicTextBlocks 拼接内容块数组中的全部文本块，忽略其他类型。
func anthropicTextBlocks(raw json.RawMessage) (string, error) {
	var blocks []anthropicContentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", err
	}
	var builder strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String(), nil
}

// anthropicCompactJSON 把原始 JSON 压缩为紧凑形式；缺失或 null 归一为 "{}"。
func anthropicCompactJSON(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if anthropicIsAbsent(trimmed) {
		return "{}", nil
	}
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, trimmed); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

// anthropicIsAbsent 判断原始 JSON 片段是否缺失或为 null。
func anthropicIsAbsent(trimmed []byte) bool {
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// anthropicParseTools 提取工具名称与描述，供场景动态选工具使用。
func anthropicParseTools(payloads []anthropicRequestTool) []engine.ToolDef {
	tools := make([]engine.ToolDef, 0, len(payloads))
	for _, payload := range payloads {
		tools = append(tools, engine.ToolDef{Name: payload.Name, Description: payload.Description})
	}
	return tools
}

// anthropicReasoningEffort 归一化推理档位：优先 output_config.effort，其次 thinking.type。
func anthropicReasoningEffort(payload anthropicMessagesRequest) string {
	if payload.OutputConfig != nil {
		if effort := strings.TrimSpace(payload.OutputConfig.Effort); effort != "" {
			return effort
		}
	}
	if payload.Thinking != nil {
		return strings.TrimSpace(payload.Thinking.Type)
	}
	return ""
}

// anthropicWriteError 写出 Anthropic 原生错误 JSON。
func anthropicWriteError(w http.ResponseWriter, status int, errorType, message string) {
	writeJSON(w, status, anthropicErrorPayload{
		Type:  "error",
		Error: anthropicErrorDetail{Type: errorType, Message: message},
	})
}

// anthropicRender 分派挂起、HTTP 错误故障与非流式/流式响应渲染。
func (s *Server) anthropicRender(w http.ResponseWriter, r *http.Request, req engine.Request, turn engine.ResolvedTurn, start time.Time) {
	faultMode := engine.FaultNone
	if turn.Fault != nil {
		faultMode = turn.Fault.Mode
	}
	switch faultMode {
	case engine.FaultHangBeforeHeaders:
		<-r.Context().Done()
		recordObserved(s.Observer(), start, req, turn, 0, true)
		return
	case engine.FaultHTTPError:
		status, errorType, message, _ := normalizeFault(turn.Fault)
		recordObserved(s.Observer(), start, req, turn, status, false)
		anthropicWriteError(w, status, errorType, message)
		return
	}
	if req.Stream {
		s.anthropicStreamMessages(w, r, req, turn, start)
		return
	}
	s.anthropicCompleteMessage(w, r, req, turn, start)
}

// anthropicCompleteMessage 渲染非流式 message 响应。
func (s *Server) anthropicCompleteMessage(
	w http.ResponseWriter,
	r *http.Request,
	req engine.Request,
	turn engine.ResolvedTurn,
	start time.Time,
) {
	if err := engine.SleepContext(r.Context(), time.Duration(turn.Stream.InitialDelayMs)*time.Millisecond); err != nil {
		recordObserved(s.Observer(), start, req, turn, 0, true)
		return
	}
	blocks, err := anthropicContentBlocks(turn)
	if err != nil {
		recordObserved(s.Observer(), start, req, turn, http.StatusInternalServerError, false)
		anthropicWriteError(w, http.StatusInternalServerError, "api_error", err.Error())
		return
	}
	stopReason := anthropicStopReason(turn)
	payload := anthropicMessagePayload{
		ID:           s.nextID("msg_mock_"),
		Type:         "message",
		Role:         "assistant",
		Model:        req.Model,
		Content:      blocks,
		StopReason:   &stopReason,
		StopSequence: nil,
		Usage:        anthropicUsage(turn, turn.Usage.OutputTokens),
	}
	recordObserved(s.Observer(), start, req, turn, http.StatusOK, false)
	writeJSON(w, http.StatusOK, payload)
}

// anthropicContentBlocks 按协议顺序构造非流式内容块：隐藏思考、思考、正文、工具调用。
func anthropicContentBlocks(turn engine.ResolvedTurn) ([]any, error) {
	blocks := make([]any, 0, 1+len(turn.ToolCalls))
	if turn.RedactedThinking != "" {
		blocks = append(blocks, anthropicRedactedThinkingBlock{Type: "redacted_thinking", Data: turn.RedactedThinking})
	}
	if turn.Reasoning != "" {
		blocks = append(blocks, anthropicThinkingBlock{
			Type:      "thinking",
			Thinking:  turn.Reasoning,
			Signature: anthropicSignature(turn),
		})
	}
	if turn.Content != "" {
		blocks = append(blocks, anthropicTextBlock{Type: "text", Text: turn.Content})
	}
	for _, call := range turn.ToolCalls {
		input, err := anthropicDecodeToolInput(call.Arguments)
		if err != nil {
			return nil, fmt.Errorf("工具调用 %q 的参数解析失败：%w", call.Name, err)
		}
		blocks = append(blocks, anthropicToolUseBlock{
			Type:  "tool_use",
			ID:    call.ID,
			Name:  call.Name,
			Input: input,
		})
	}
	return blocks, nil
}

// anthropicDecodeToolInput 把紧凑 JSON 参数解析为响应所需的对象形态。
func anthropicDecodeToolInput(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(trimmed), &input); err != nil {
		return nil, err
	}
	if input == nil {
		input = map[string]any{}
	}
	return input, nil
}

// anthropicStopReason 把引擎结束原因映射为 Anthropic 的 stop_reason。
func anthropicStopReason(turn engine.ResolvedTurn) string {
	if len(turn.ToolCalls) > 0 || turn.FinishReason == "tool_calls" || turn.FinishReason == "tool_use" {
		return "tool_use"
	}
	return "end_turn"
}

// anthropicSignature 返回思考签名；场景未配置时回退占位签名。
func anthropicSignature(turn engine.ResolvedTurn) string {
	if turn.ReasoningSignature != "" {
		return turn.ReasoningSignature
	}
	return anthropicDefaultSignature
}

// anthropicUsage 构造用量负载；仅在有缓存命中时附带缓存计数。
func anthropicUsage(turn engine.ResolvedTurn, outputTokens int) anthropicUsagePayload {
	usage := anthropicUsagePayload{
		InputTokens:  turn.Usage.InputTokens,
		OutputTokens: outputTokens,
	}
	if turn.Usage.CachedTokens > 0 {
		cached := turn.Usage.CachedTokens
		created := 0
		usage.CacheReadInputTokens = &cached
		usage.CacheCreationInputTokens = &created
	}
	return usage
}

// anthropicStreamOutcome 是流式推送的终态。
type anthropicStreamOutcome int

const (
	// anthropicStreamContinue 表示该步骤正常完成，继续执行后续步骤。
	anthropicStreamContinue anthropicStreamOutcome = iota
	// anthropicStreamCompleted 表示 message_stop 已正常发出。
	anthropicStreamCompleted
	// anthropicStreamCancelled 表示下游取消导致提前结束。
	anthropicStreamCancelled
	// anthropicStreamErrorSent 表示流内错误事件已发出并结束。
	anthropicStreamErrorSent
	// anthropicStreamDropped 表示已强断连接模拟异常断流。
	anthropicStreamDropped
	// anthropicStreamWriteFailed 表示写出 SSE 事件失败（通常为连接已断开）。
	anthropicStreamWriteFailed
)

// anthropicSSEWriter 以 Anthropic 原生 SSE 格式写出事件并立即刷新。
type anthropicSSEWriter struct {
	response http.ResponseWriter
	flusher  http.Flusher
}

// writeEvent 写出 `event: <type>\ndata: <json>\n\n` 并刷新。
func (writer anthropicSSEWriter) writeEvent(eventType string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("编码 Anthropic SSE 事件 %s 失败：%w", eventType, err)
	}
	if _, err := fmt.Fprintf(writer.response, "event: %s\ndata: %s\n\n", eventType, data); err != nil {
		return fmt.Errorf("写出 Anthropic SSE 事件 %s 失败：%w", eventType, err)
	}
	if writer.flusher != nil {
		writer.flusher.Flush()
	}
	return nil
}

// anthropicStreamSession 持有一次流式回复的全部上下文。
type anthropicStreamSession struct {
	ctx              context.Context
	writer           anthropicSSEWriter
	model            string
	messageID        string
	turn             engine.ResolvedTurn
	chunkSize        int
	chunkDelay       time.Duration
	toolArgChunkSize int
	hangAfterChunks  int
	faultMode        string
	errorType        string
	errorMessage     string
	afterChunks      int
	blockIndex       int
	sentChunks       int
}

// anthropicStreamMessages 渲染流式 SSE 响应。
func (s *Server) anthropicStreamMessages(
	w http.ResponseWriter,
	r *http.Request,
	req engine.Request,
	turn engine.ResolvedTurn,
	start time.Time,
) {
	ctx := r.Context()
	if err := engine.SleepContext(ctx, time.Duration(turn.Stream.InitialDelayMs)*time.Millisecond); err != nil {
		recordObserved(s.Observer(), start, req, turn, 0, true)
		return
	}
	_, errorType, errorMessage, afterChunks := normalizeFault(turn.Fault)
	faultMode := engine.FaultNone
	if turn.Fault != nil {
		faultMode = turn.Fault.Mode
	}
	session := &anthropicStreamSession{
		ctx:              ctx,
		writer:           anthropicSSEWriter{response: w, flusher: prepareSSE(w)},
		model:            req.Model,
		messageID:        s.nextID("msg_mock_"),
		turn:             turn,
		chunkSize:        turn.Stream.ChunkSize,
		chunkDelay:       time.Duration(turn.Stream.ChunkDelayMs) * time.Millisecond,
		toolArgChunkSize: anthropicToolArgChunkSize(turn.Stream.ToolArgChunkSize),
		hangAfterChunks:  turn.Stream.HangAfterChunks,
		faultMode:        faultMode,
		errorType:        errorType,
		errorMessage:     errorMessage,
		afterChunks:      afterChunks,
	}
	outcome, err := session.run()
	if err != nil {
		outcome = anthropicStreamWriteFailed
	}
	cancelled := outcome == anthropicStreamCancelled || outcome == anthropicStreamWriteFailed
	recordObserved(s.Observer(), start, req, turn, http.StatusOK, cancelled)
}

// anthropicToolArgChunkSize 返回工具参数分片大小；非正数时使用默认值。
func anthropicToolArgChunkSize(configured int) int {
	if configured > 0 {
		return configured
	}
	return anthropicDefaultToolArgChunkSize
}

// run 严格按 Anthropic 事件顺序执行流式推送。
func (session *anthropicStreamSession) run() (anthropicStreamOutcome, error) {
	steps := []func() (anthropicStreamOutcome, error){
		session.writeMessageStart,
		session.writeRedactedThinkingBlock,
		session.writeThinkingBlock,
		session.writeTextBlock,
		session.writeToolCallBlocks,
		session.writeMessageDelta,
		session.writeMessageStop,
	}
	for _, step := range steps {
		outcome, err := step()
		if err != nil {
			return anthropicStreamWriteFailed, err
		}
		if outcome != anthropicStreamContinue {
			return outcome, nil
		}
	}
	return anthropicStreamCompleted, nil
}

// writeMessageStart 发送 message_start 事件。
func (session *anthropicStreamSession) writeMessageStart() (anthropicStreamOutcome, error) {
	event := anthropicMessageStartEvent{
		Type: "message_start",
		Message: anthropicMessagePayload{
			ID:           session.messageID,
			Type:         "message",
			Role:         "assistant",
			Model:        session.model,
			Content:      []any{},
			StopReason:   nil,
			StopSequence: nil,
			Usage:        anthropicUsage(session.turn, 0),
		},
	}
	return anthropicStreamContinue, session.writer.writeEvent("message_start", event)
}

// writeRedactedThinkingBlock 发送隐藏思考块：起始即携带完整数据，随即结束。
func (session *anthropicStreamSession) writeRedactedThinkingBlock() (anthropicStreamOutcome, error) {
	if session.turn.RedactedThinking == "" {
		return anthropicStreamContinue, nil
	}
	index := session.blockIndex
	block := anthropicRedactedThinkingBlock{Type: "redacted_thinking", Data: session.turn.RedactedThinking}
	if err := session.startBlock(index, block); err != nil {
		return anthropicStreamWriteFailed, err
	}
	if err := session.stopBlock(index); err != nil {
		return anthropicStreamWriteFailed, err
	}
	session.blockIndex++
	return anthropicStreamContinue, nil
}

// writeThinkingBlock 发送思考块：逐片 thinking_delta 后补一条 signature_delta。
func (session *anthropicStreamSession) writeThinkingBlock() (anthropicStreamOutcome, error) {
	if session.turn.Reasoning == "" {
		return anthropicStreamContinue, nil
	}
	index := session.blockIndex
	if err := session.startBlock(index, anthropicThinkingBlock{Type: "thinking", Thinking: ""}); err != nil {
		return anthropicStreamWriteFailed, err
	}
	for position, chunk := range engine.SplitRunes(session.turn.Reasoning, session.chunkSize) {
		if position > 0 {
			if session.sleepBetweenChunks() {
				return anthropicStreamCancelled, nil
			}
		}
		delta := anthropicThinkingDelta{Type: "thinking_delta", Thinking: chunk}
		if err := session.writeDelta(index, delta); err != nil {
			return anthropicStreamWriteFailed, err
		}
	}
	signature := anthropicSignatureDelta{Type: "signature_delta", Signature: anthropicSignature(session.turn)}
	if err := session.writeDelta(index, signature); err != nil {
		return anthropicStreamWriteFailed, err
	}
	if err := session.stopBlock(index); err != nil {
		return anthropicStreamWriteFailed, err
	}
	session.blockIndex++
	return anthropicStreamContinue, nil
}

// writeTextBlock 发送正文块：逐片 text_delta，并在每片后检查挂起与故障注入。
func (session *anthropicStreamSession) writeTextBlock() (anthropicStreamOutcome, error) {
	if session.turn.Content == "" {
		return anthropicStreamContinue, nil
	}
	index := session.blockIndex
	if err := session.startBlock(index, anthropicTextBlock{Type: "text", Text: ""}); err != nil {
		return anthropicStreamWriteFailed, err
	}
	for position, chunk := range engine.SplitRunes(session.turn.Content, session.chunkSize) {
		if position > 0 {
			if session.sleepBetweenChunks() {
				return anthropicStreamCancelled, nil
			}
		}
		if err := session.writeDelta(index, anthropicTextDelta{Type: "text_delta", Text: chunk}); err != nil {
			return anthropicStreamWriteFailed, err
		}
		session.sentChunks++
		outcome, triggered, err := session.textFault()
		if err != nil {
			return anthropicStreamWriteFailed, err
		}
		if triggered {
			return outcome, nil
		}
	}
	if err := session.stopBlock(index); err != nil {
		return anthropicStreamWriteFailed, err
	}
	session.blockIndex++
	return anthropicStreamContinue, nil
}

// textFault 在正文分片之后检查挂起与流内故障条件。
func (session *anthropicStreamSession) textFault() (anthropicStreamOutcome, bool, error) {
	if session.hangAfterChunks > 0 && session.sentChunks >= session.hangAfterChunks {
		<-session.ctx.Done()
		return anthropicStreamCancelled, true, nil
	}
	if session.sentChunks < session.afterChunks {
		return anthropicStreamContinue, false, nil
	}
	switch session.faultMode {
	case engine.FaultMidStreamError:
		payload := anthropicErrorPayload{
			Type:  "error",
			Error: anthropicErrorDetail{Type: session.errorType, Message: session.errorMessage},
		}
		if err := session.writer.writeEvent("error", payload); err != nil {
			return anthropicStreamWriteFailed, true, err
		}
		return anthropicStreamErrorSent, true, nil
	case engine.FaultMidStreamDrop:
		abortConnection(session.writer.response)
		return anthropicStreamDropped, true, nil
	default:
		return anthropicStreamContinue, false, nil
	}
}

// writeToolCallBlocks 依次发送全部工具调用块。
func (session *anthropicStreamSession) writeToolCallBlocks() (anthropicStreamOutcome, error) {
	for _, call := range session.turn.ToolCalls {
		outcome, err := session.writeToolCallBlock(call)
		if err != nil || outcome != anthropicStreamContinue {
			return outcome, err
		}
	}
	return anthropicStreamContinue, nil
}

// writeToolCallBlock 发送单个工具调用块：起始 input 为空，参数按 input_json_delta 分片。
func (session *anthropicStreamSession) writeToolCallBlock(call engine.ResolvedToolCall) (anthropicStreamOutcome, error) {
	index := session.blockIndex
	block := anthropicToolUseBlock{Type: "tool_use", ID: call.ID, Name: call.Name, Input: map[string]any{}}
	if err := session.startBlock(index, block); err != nil {
		return anthropicStreamWriteFailed, err
	}
	for position, chunk := range engine.SplitRunes(call.Arguments, session.toolArgChunkSize) {
		if position > 0 {
			if session.sleepBetweenChunks() {
				return anthropicStreamCancelled, nil
			}
		}
		delta := anthropicInputJSONDelta{Type: "input_json_delta", PartialJSON: chunk}
		if err := session.writeDelta(index, delta); err != nil {
			return anthropicStreamWriteFailed, err
		}
	}
	if err := session.stopBlock(index); err != nil {
		return anthropicStreamWriteFailed, err
	}
	session.blockIndex++
	return anthropicStreamContinue, nil
}

// writeMessageDelta 发送 message_delta 事件，携带停止原因与输出用量。
func (session *anthropicStreamSession) writeMessageDelta() (anthropicStreamOutcome, error) {
	event := anthropicMessageDeltaEvent{Type: "message_delta"}
	event.Delta.StopReason = anthropicStopReason(session.turn)
	event.Delta.StopSequence = nil
	event.Usage.OutputTokens = session.turn.Usage.OutputTokens
	return anthropicStreamContinue, session.writer.writeEvent("message_delta", event)
}

// writeMessageStop 发送 message_stop 事件。
func (session *anthropicStreamSession) writeMessageStop() (anthropicStreamOutcome, error) {
	return anthropicStreamContinue, session.writer.writeEvent("message_stop", anthropicMessageStopEvent{Type: "message_stop"})
}

// startBlock 发送 content_block_start 事件。
func (session *anthropicStreamSession) startBlock(index int, block any) error {
	event := anthropicBlockStartEvent{Type: "content_block_start", Index: index, ContentBlock: block}
	return session.writer.writeEvent("content_block_start", event)
}

// writeDelta 发送 content_block_delta 事件。
func (session *anthropicStreamSession) writeDelta(index int, delta any) error {
	event := anthropicBlockDeltaEvent{Type: "content_block_delta", Index: index, Delta: delta}
	return session.writer.writeEvent("content_block_delta", event)
}

// stopBlock 发送 content_block_stop 事件。
func (session *anthropicStreamSession) stopBlock(index int) error {
	return session.writer.writeEvent("content_block_stop", anthropicBlockStopEvent{Type: "content_block_stop", Index: index})
}

// sleepBetweenChunks 在分片之间执行可取消等待；返回 true 表示已被下游取消。
func (session *anthropicStreamSession) sleepBetweenChunks() bool {
	return engine.SleepContext(session.ctx, session.chunkDelay) != nil
}
