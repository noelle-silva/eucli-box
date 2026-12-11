package server

import (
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
	// openAIMockCreatedAt 是所有 OpenAI 响应统一使用的固定创建时间戳，便于稳定断言。
	openAIMockCreatedAt int64 = 1700000000
	// openAIMockOwner 是模型列表声明的归属方。
	openAIMockOwner = "eucli-mock-llm"
	// openAIAuthErrorMessage 是鉴权失败的协议原生错误信息。
	openAIAuthErrorMessage = "invalid api key"

	openAIObjectList                = "list"
	openAIObjectModel               = "model"
	openAIObjectChatCompletion      = "chat.completion"
	openAIObjectChatCompletionChunk = "chat.completion.chunk"
	openAIStreamDone                = "[DONE]"

	// openAIDefaultToolArgChunkSize 是工具参数 JSON 流式分片的默认字符数。
	openAIDefaultToolArgChunkSize = 16
)

// openAIChatRequest 是 OpenAI Chat Completions 请求体中本仿真服务关心的字段。
type openAIChatRequest struct {
	Model               string               `json:"model"`
	Stream              bool                 `json:"stream"`
	StreamOptions       *openAIStreamOptions `json:"stream_options"`
	ReasoningEffort     string               `json:"reasoning_effort"`
	MaxTokens           *int                 `json:"max_tokens"`
	MaxCompletionTokens *int                 `json:"max_completion_tokens"`
	Temperature         *float64             `json:"temperature"`
	Messages            []openAIMessageInput `json:"messages"`
	Tools               []openAIToolInput    `json:"tools"`
}

// openAIStreamOptions 是流式请求的附加选项。
type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// openAIMessageInput 是请求中的单条消息。
type openAIMessageInput struct {
	Role       string                `json:"role"`
	Content    json.RawMessage       `json:"content"`
	ToolCalls  []openAIToolCallInput `json:"tool_calls"`
	ToolCallID string                `json:"tool_call_id"`
}

// openAIToolCallInput 是历史助手消息中携带的工具调用。
type openAIToolCallInput struct {
	ID       string              `json:"id"`
	Type     string              `json:"type"`
	Function openAIFunctionInput `json:"function"`
}

// openAIFunctionInput 是工具调用的函数名与参数文本。
type openAIFunctionInput struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// openAIToolInput 是请求声明的工具定义。
type openAIToolInput struct {
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

// openAIToolFunction 是工具定义中的函数元数据。
type openAIToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// openAIContentBlock 是多模态消息内容中的单个内容块。
type openAIContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// openAIErrorDetail 是 OpenAI 原生错误体。
type openAIErrorDetail struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Code    *string `json:"code"`
}

// openAIErrorResponse 是 OpenAI 原生错误响应。
type openAIErrorResponse struct {
	Error openAIErrorDetail `json:"error"`
}

// openAIModelEntry 是模型列表中的单个模型。
type openAIModelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
	Name    string `json:"name"`
}

// openAIModelList 是 OpenAI 模型列表响应。
type openAIModelList struct {
	Object string             `json:"object"`
	Data   []openAIModelEntry `json:"data"`
}

// openAIUsageDetail 是 prompt_tokens_details 的缓存命中明细。
type openAIUsageDetail struct {
	CachedTokens int `json:"cached_tokens"`
}

// openAIUsage 是 OpenAI 用量字段。
type openAIUsage struct {
	PromptTokens        int                `json:"prompt_tokens"`
	CompletionTokens    int                `json:"completion_tokens"`
	TotalTokens         int                `json:"total_tokens"`
	PromptTokensDetails *openAIUsageDetail `json:"prompt_tokens_details,omitempty"`
}

// openAIFunctionCall 是非流式响应中的函数调用。
type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// openAIToolCall 是非流式响应中的工具调用。
type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

// openAIResponseMessage 是非流式响应中的助手消息。
type openAIResponseMessage struct {
	Role             string           `json:"role"`
	Content          string           `json:"content"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
}

// openAIChoice 是非流式响应中的单条选择。
type openAIChoice struct {
	Index        int                   `json:"index"`
	Message      openAIResponseMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

// openAICompletion 是 OpenAI Chat Completions 非流式响应。
type openAICompletion struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []openAIChoice `json:"choices"`
	Usage   openAIUsage    `json:"usage"`
}

// openAIFunctionDelta 是流式工具调用中的函数增量。
type openAIFunctionDelta struct {
	Name      string  `json:"name,omitempty"`
	Arguments *string `json:"arguments,omitempty"`
}

// openAIToolCallDelta 是流式工具调用增量。
type openAIToolCallDelta struct {
	Index    int                  `json:"index"`
	ID       string               `json:"id,omitempty"`
	Type     string               `json:"type,omitempty"`
	Function *openAIFunctionDelta `json:"function,omitempty"`
}

// openAIStreamDelta 是流式分片的消息增量。
type openAIStreamDelta struct {
	Role             string                `json:"role,omitempty"`
	Content          string                `json:"content,omitempty"`
	ReasoningContent string                `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIToolCallDelta `json:"tool_calls,omitempty"`
}

// openAIStreamChoice 是流式分片中的单条选择。
type openAIStreamChoice struct {
	Index        int               `json:"index"`
	Delta        openAIStreamDelta `json:"delta"`
	FinishReason *string           `json:"finish_reason"`
}

// openAIStreamChunk 是单条 SSE 流式分片。
type openAIStreamChunk struct {
	ID      string               `json:"id"`
	Object  string               `json:"object"`
	Created int64                `json:"created"`
	Model   string               `json:"model"`
	Choices []openAIStreamChoice `json:"choices"`
	Usage   *openAIUsage         `json:"usage,omitempty"`
}

// handleOpenAIListModels 处理 GET /openai/v1/models，返回 OpenAI 模型列表。
func (s *Server) handleOpenAIListModels(w http.ResponseWriter, r *http.Request) {
	if !s.checkOpenAIAuth(r) {
		writeOpenAIError(w, http.StatusUnauthorized, openAIAuthErrorMessage,
			"authentication_error", openAIErrorCode("invalid_api_key"))
		return
	}
	models := s.Engine().Models(engine.ProtocolOpenAI)
	entries := make([]openAIModelEntry, 0, len(models))
	for _, model := range models {
		name := model.DisplayName
		if name == "" {
			name = model.ID
		}
		entries = append(entries, openAIModelEntry{
			ID:      model.ID,
			Object:  openAIObjectModel,
			Created: openAIMockCreatedAt,
			OwnedBy: openAIMockOwner,
			Name:    name,
		})
	}
	writeJSON(w, http.StatusOK, openAIModelList{Object: openAIObjectList, Data: entries})
}

// handleOpenAIChatCompletions 处理 OpenAI Chat Completions 端点。
func (s *Server) handleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	req := engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Path:     r.URL.Path,
		Headers:  flattenHeaders(r.Header),
	}
	if !s.checkOpenAIAuth(r) {
		s.failOpenAIRequest(w, start, req, engine.ResolvedTurn{}, http.StatusUnauthorized,
			"authentication_error", "invalid_api_key", openAIAuthErrorMessage)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.failOpenAIRequest(w, start, req, engine.ResolvedTurn{}, http.StatusBadRequest,
			"invalid_request_error", "invalid_body", "读取请求体失败："+err.Error())
		return
	}
	req.RawBody = body
	parsed, err := decodeOpenAIChatRequest(req, body)
	if err != nil {
		s.failOpenAIRequest(w, start, req, engine.ResolvedTurn{}, http.StatusBadRequest,
			"invalid_request_error", "invalid_request", err.Error())
		return
	}
	turn, err := s.Engine().Resolve(parsed)
	if err != nil {
		status, errType, errCode := openAIResolveFailure(err)
		s.failOpenAIRequest(w, start, parsed, engine.ResolvedTurn{}, status, errType, errCode, err.Error())
		return
	}
	s.serveOpenAITurn(w, r, start, parsed, turn)
}

// failOpenAIRequest 记录一次失败的请求观测并写出 OpenAI 原生错误响应。
func (s *Server) failOpenAIRequest(
	w http.ResponseWriter,
	start time.Time,
	req engine.Request,
	turn engine.ResolvedTurn,
	status int,
	errType string,
	errCode string,
	message string,
) {
	recordObserved(s.Observer(), start, req, turn, status, false)
	writeOpenAIError(w, status, message, errType, openAIErrorCode(errCode))
}

// openAIResolveFailure 把引擎解算错误映射为 OpenAI 错误的状态码、类型与错误码。
func openAIResolveFailure(err error) (int, string, string) {
	if errors.Is(err, engine.ErrNoScenarioMatched) {
		return http.StatusBadRequest, "invalid_request_error", "scenario_not_matched"
	}
	return http.StatusInternalServerError, "api_error", ""
}

// decodeOpenAIChatRequest 解析请求体并归一化为引擎请求；失败时返回原始 base。
func decodeOpenAIChatRequest(base engine.Request, body []byte) (engine.Request, error) {
	var raw openAIChatRequest
	if err := json.Unmarshal(body, &raw); err != nil {
		return base, fmt.Errorf("解析 OpenAI Chat Completions 请求体失败：%w", err)
	}
	messages, system, err := parseOpenAIMessages(raw.Messages)
	if err != nil {
		return base, err
	}
	request := base
	request.Model = raw.Model
	request.Stream = raw.Stream
	request.IncludeUsage = raw.StreamOptions != nil && raw.StreamOptions.IncludeUsage
	request.ReasoningEffort = raw.ReasoningEffort
	request.MaxTokens = raw.MaxTokens
	if request.MaxTokens == nil {
		request.MaxTokens = raw.MaxCompletionTokens
	}
	request.Temperature = raw.Temperature
	request.System = system
	request.Messages = messages
	request.Tools = parseOpenAITools(raw.Tools)
	return request, nil
}

// parseOpenAIMessages 把请求消息归一化为引擎消息，并汇总系统提示词。
func parseOpenAIMessages(rawMessages []openAIMessageInput) ([]engine.Message, string, error) {
	messages := make([]engine.Message, 0, len(rawMessages))
	systemParts := make([]string, 0, len(rawMessages))
	for index, rawMessage := range rawMessages {
		text, imageCount, err := parseOpenAIContent(rawMessage.Content)
		if err != nil {
			return nil, "", fmt.Errorf("messages[%d].content 非法：%w", index, err)
		}
		message := engine.Message{Role: rawMessage.Role, Text: text, ImageCount: imageCount}
		switch rawMessage.Role {
		case "system", "developer":
			if text != "" {
				systemParts = append(systemParts, text)
			}
		case "assistant":
			message.ToolCalls = parseOpenAIToolCalls(rawMessage.ToolCalls)
		case "tool":
			message.ToolResults = []engine.IncomingToolResult{{
				ToolCallID: rawMessage.ToolCallID,
				Content:    text,
			}}
		}
		messages = append(messages, message)
	}
	return messages, strings.Join(systemParts, "\n"), nil
}

// parseOpenAIContent 解析消息内容：null/空、纯字符串或多模态内容块数组。
func parseOpenAIContent(raw json.RawMessage) (string, int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", 0, nil
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", 0, fmt.Errorf("解析字符串内容失败：%w", err)
		}
		return text, 0, nil
	case '[':
		return parseOpenAIContentBlocks(raw)
	default:
		return "", 0, errors.New("content 只支持字符串、内容块数组或 null")
	}
}

// parseOpenAIContentBlocks 拼接文本块并统计图片块数量。
func parseOpenAIContentBlocks(raw json.RawMessage) (string, int, error) {
	var blocks []openAIContentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", 0, fmt.Errorf("解析内容块数组失败：%w", err)
	}
	var builder strings.Builder
	imageCount := 0
	for _, block := range blocks {
		switch block.Type {
		case "text":
			builder.WriteString(block.Text)
		case "image_url":
			imageCount++
		}
	}
	return builder.String(), imageCount, nil
}

// parseOpenAIToolCalls 提取历史助手消息中的工具调用。
func parseOpenAIToolCalls(rawCalls []openAIToolCallInput) []engine.IncomingToolCall {
	if len(rawCalls) == 0 {
		return nil
	}
	calls := make([]engine.IncomingToolCall, 0, len(rawCalls))
	for _, rawCall := range rawCalls {
		calls = append(calls, engine.IncomingToolCall{
			ID:        rawCall.ID,
			Name:      rawCall.Function.Name,
			Arguments: rawCall.Function.Arguments,
		})
	}
	return calls
}

// parseOpenAITools 提取请求声明的工具名与描述。
func parseOpenAITools(rawTools []openAIToolInput) []engine.ToolDef {
	if len(rawTools) == 0 {
		return nil
	}
	tools := make([]engine.ToolDef, 0, len(rawTools))
	for _, rawTool := range rawTools {
		tools = append(tools, engine.ToolDef{
			Name:        rawTool.Function.Name,
			Description: rawTool.Function.Description,
		})
	}
	return tools
}

// serveOpenAITurn 执行故障、首包延迟与响应渲染。
func (s *Server) serveOpenAITurn(w http.ResponseWriter, r *http.Request, start time.Time, req engine.Request, turn engine.ResolvedTurn) {
	if s.handleOpenAIFault(w, r, start, req, turn) {
		return
	}
	if err := engine.SleepContext(r.Context(), openAIMilliseconds(turn.Stream.InitialDelayMs)); err != nil {
		recordObserved(s.Observer(), start, req, turn, http.StatusOK, true)
		return
	}
	if req.Stream {
		s.serveOpenAIStream(w, r, start, req, turn)
		return
	}
	s.serveOpenAICompletion(w, start, req, turn)
}

// handleOpenAIFault 执行首包前故障；返回 true 表示请求已被故障处理完毕。
func (s *Server) handleOpenAIFault(w http.ResponseWriter, r *http.Request, start time.Time, req engine.Request, turn engine.ResolvedTurn) bool {
	if turn.Fault == nil {
		return false
	}
	switch turn.Fault.Mode {
	case engine.FaultHangBeforeHeaders:
		<-r.Context().Done()
		recordObserved(s.Observer(), start, req, turn, http.StatusOK, true)
		return true
	case engine.FaultHTTPError:
		status, errType, errMsg, _ := normalizeFault(turn.Fault)
		recordObserved(s.Observer(), start, req, turn, status, false)
		writeOpenAIError(w, status, errMsg, errType, nil)
		return true
	default:
		return false
	}
}

// serveOpenAICompletion 写出非流式 chat.completion 响应并记录观测。
func (s *Server) serveOpenAICompletion(w http.ResponseWriter, start time.Time, req engine.Request, turn engine.ResolvedTurn) {
	writeJSON(w, http.StatusOK, openAICompletionPayload(s.nextID("chatcmpl-mock-"), req.Model, turn))
	recordObserved(s.Observer(), start, req, turn, http.StatusOK, false)
}

// openAICompletionPayload 构造非流式 chat.completion 响应。
func openAICompletionPayload(id, model string, turn engine.ResolvedTurn) openAICompletion {
	message := openAIResponseMessage{
		Role:             "assistant",
		Content:          turn.Content,
		ReasoningContent: turn.Reasoning,
	}
	for _, call := range turn.ToolCalls {
		message.ToolCalls = append(message.ToolCalls, openAIToolCall{
			ID:       call.ID,
			Type:     "function",
			Function: openAIFunctionCall{Name: call.Name, Arguments: call.Arguments},
		})
	}
	return openAICompletion{
		ID:      id,
		Object:  openAIObjectChatCompletion,
		Created: openAIMockCreatedAt,
		Model:   model,
		Choices: []openAIChoice{{Index: 0, Message: message, FinishReason: turn.FinishReason}},
		Usage:   openAIUsageOf(turn.Usage),
	}
}

// openAIUsageOf 把引擎用量换算成 OpenAI 用量字段。
func openAIUsageOf(usage engine.UsagePlan) openAIUsage {
	result := openAIUsage{
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		TotalTokens:      usage.InputTokens + usage.OutputTokens,
	}
	if usage.CachedTokens > 0 {
		result.PromptTokensDetails = &openAIUsageDetail{CachedTokens: usage.CachedTokens}
	}
	return result
}

// serveOpenAIStream 写出流式 SSE 响应并在结束时记录观测。
func (s *Server) serveOpenAIStream(w http.ResponseWriter, r *http.Request, start time.Time, req engine.Request, turn engine.ResolvedTurn) {
	emitter := &openAIStreamEmitter{
		w:       w,
		flusher: prepareSSE(w),
		id:      s.nextID("chatcmpl-mock-"),
		model:   req.Model,
		delay:   openAIMilliseconds(turn.Stream.ChunkDelayMs),
	}
	cancelled := emitOpenAIStream(r.Context(), emitter, req, turn)
	recordObserved(s.Observer(), start, req, turn, http.StatusOK, cancelled)
}

// openAIStreamEmitter 负责逐条写出 SSE data 帧并在帧间施加可取消延迟。
type openAIStreamEmitter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	id      string
	model   string
	delay   time.Duration
	started bool
}

// emitOpenAIStream 按 OpenAI 流式顺序推送推理、正文、工具调用、收尾与用量；
// 返回 true 表示客户端在推送完成前取消了请求。
func emitOpenAIStream(ctx context.Context, emitter *openAIStreamEmitter, req engine.Request, turn engine.ResolvedTurn) bool {
	faultMode := ""
	if turn.Fault != nil {
		faultMode = turn.Fault.Mode
	}
	_, faultType, faultMessage, afterChunks := normalizeFault(turn.Fault)

	for _, chunk := range engine.SplitRunes(turn.Reasoning, turn.Stream.ChunkSize) {
		if err := emitter.emitDelta(ctx, openAIStreamDelta{ReasoningContent: chunk}); err != nil {
			return openAIStreamInterrupted(ctx)
		}
	}
	sentChunks := 0
	for _, chunk := range engine.SplitRunes(turn.Content, turn.Stream.ChunkSize) {
		sentChunks++
		if err := emitter.emitDelta(ctx, openAIStreamDelta{Content: chunk}); err != nil {
			return openAIStreamInterrupted(ctx)
		}
		if turn.Stream.HangAfterChunks > 0 && sentChunks >= turn.Stream.HangAfterChunks {
			<-ctx.Done()
			return true
		}
		if faultMode == engine.FaultMidStreamError && sentChunks >= afterChunks {
			if err := emitter.emitError(ctx, faultType, faultMessage); err != nil {
				return openAIStreamInterrupted(ctx)
			}
			return false
		}
		if faultMode == engine.FaultMidStreamDrop && sentChunks >= afterChunks {
			abortConnection(emitter.w)
			return false
		}
	}
	if err := emitter.emitToolCalls(ctx, turn); err != nil {
		return openAIStreamInterrupted(ctx)
	}
	if err := emitter.emitFinish(ctx, turn.FinishReason); err != nil {
		return openAIStreamInterrupted(ctx)
	}
	if req.IncludeUsage {
		if err := emitter.emitUsage(ctx, openAIUsageOf(turn.Usage)); err != nil {
			return openAIStreamInterrupted(ctx)
		}
	}
	if err := emitter.emitData(ctx, openAIStreamDone); err != nil {
		return openAIStreamInterrupted(ctx)
	}
	return false
}

// openAIStreamInterrupted 判断流式推送中断是否由客户端取消引起。
func openAIStreamInterrupted(ctx context.Context) bool {
	return ctx.Err() != nil
}

// emitDelta 推送一条消息增量分片；整个流的第一条分片附带 role。
func (emitter *openAIStreamEmitter) emitDelta(ctx context.Context, delta openAIStreamDelta) error {
	if !emitter.started {
		delta.Role = "assistant"
	}
	return emitter.emit(ctx, openAIStreamChunk{
		ID:      emitter.id,
		Object:  openAIObjectChatCompletionChunk,
		Created: openAIMockCreatedAt,
		Model:   emitter.model,
		Choices: []openAIStreamChoice{{Index: 0, Delta: delta}},
	})
}

// emitToolCalls 推送全部工具调用：首片声明 id/name，随后按分片推送参数 JSON。
func (emitter *openAIStreamEmitter) emitToolCalls(ctx context.Context, turn engine.ResolvedTurn) error {
	chunkSize := turn.Stream.ToolArgChunkSize
	if chunkSize <= 0 {
		chunkSize = openAIDefaultToolArgChunkSize
	}
	for index, call := range turn.ToolCalls {
		emptyArguments := ""
		if err := emitter.emitDelta(ctx, openAIStreamDelta{ToolCalls: []openAIToolCallDelta{{
			Index: index,
			ID:    call.ID,
			Type:  "function",
			Function: &openAIFunctionDelta{
				Name:      call.Name,
				Arguments: &emptyArguments,
			},
		}}}); err != nil {
			return err
		}
		for _, part := range engine.SplitRunes(call.Arguments, chunkSize) {
			if err := emitter.emitDelta(ctx, openAIStreamDelta{ToolCalls: []openAIToolCallDelta{{
				Index:    index,
				Function: &openAIFunctionDelta{Arguments: &part},
			}}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// emitFinish 推送携带 finish_reason 的收尾分片。
func (emitter *openAIStreamEmitter) emitFinish(ctx context.Context, finishReason string) error {
	return emitter.emit(ctx, openAIStreamChunk{
		ID:      emitter.id,
		Object:  openAIObjectChatCompletionChunk,
		Created: openAIMockCreatedAt,
		Model:   emitter.model,
		Choices: []openAIStreamChoice{{
			Index:        0,
			Delta:        openAIStreamDelta{},
			FinishReason: &finishReason,
		}},
	})
}

// emitUsage 推送 choices 为空、仅携带 usage 的用量分片。
func (emitter *openAIStreamEmitter) emitUsage(ctx context.Context, usage openAIUsage) error {
	return emitter.emit(ctx, openAIStreamChunk{
		ID:      emitter.id,
		Object:  openAIObjectChatCompletionChunk,
		Created: openAIMockCreatedAt,
		Model:   emitter.model,
		Choices: []openAIStreamChoice{},
		Usage:   &usage,
	})
}

// emitError 推送流内错误事件；错误分片不包含 choices。
func (emitter *openAIStreamEmitter) emitError(ctx context.Context, errType, message string) error {
	return emitter.emit(ctx, openAIErrorResponse{Error: openAIErrorDetail{Message: message, Type: errType}})
}

// emit 把负载编码为 JSON 并作为一条 data 帧写出。
func (emitter *openAIStreamEmitter) emit(ctx context.Context, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("编码 OpenAI SSE 负载失败：%w", err)
	}
	return emitter.emitData(ctx, string(data))
}

// emitData 在帧间施加可取消延迟后写出 data 帧并立即 Flush。
func (emitter *openAIStreamEmitter) emitData(ctx context.Context, data string) error {
	if emitter.started {
		if err := engine.SleepContext(ctx, emitter.delay); err != nil {
			return err
		}
	}
	_, _ = io.WriteString(emitter.w, "data: "+data+"\n\n")
	if emitter.flusher != nil {
		emitter.flusher.Flush()
	}
	emitter.started = true
	return nil
}

// writeOpenAIError 写出 OpenAI 原生错误响应；code 为 nil 时输出 JSON null。
func writeOpenAIError(w http.ResponseWriter, status int, message, errType string, code *string) {
	writeJSON(w, status, openAIErrorResponse{Error: openAIErrorDetail{
		Message: message,
		Type:    errType,
		Code:    code,
	}})
}

// openAIErrorCode 把错误码字符串转为可空指针；空串视为无错误码。
func openAIErrorCode(code string) *string {
	if code == "" {
		return nil
	}
	return &code
}

// openAIMilliseconds 把毫秒数换算为 time.Duration。
func openAIMilliseconds(value int) time.Duration {
	return time.Duration(value) * time.Millisecond
}
