package apirelay

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// openAIStreamWriter 负责一次流式 Chat Completions 的 SSE 输出。
// 响应头延迟到首个事件真正写出时才提交：在任何事件之前发生的模型解析
// 或上游建连失败，仍可按标准 HTTP 状态返回 JSON 错误。
type openAIStreamWriter struct {
	w            http.ResponseWriter
	flusher      http.Flusher
	id           string
	created      int64
	model        string
	includeUsage bool
	committed    bool
	sentRole     bool
	emittedTools bool
}

func (s *system) streamOpenAIChatCompletion(
	w http.ResponseWriter,
	r *http.Request,
	exposed ExposedModel,
	request types.ModelRequest,
	options *openAIIncomingStreamOptions,
) {
	writer := newOpenAIStreamWriter(
		w,
		"chatcmpl-"+utils.NewID("relay"),
		s.now().Unix(),
		exposed.ID,
		options != nil && options.IncludeUsage,
	)
	response, err := s.providers.CompleteStream(r.Context(), request, writer.handleEvent)
	if err != nil {
		writer.writeErrorEvent(err)
		return
	}
	// 写端失败时客户端连接已不可用，没有可回报的通道。
	_ = writer.finish(response)
}

func newOpenAIStreamWriter(w http.ResponseWriter, id string, created int64, model string, includeUsage bool) *openAIStreamWriter {
	flusher, _ := w.(http.Flusher)
	return &openAIStreamWriter{
		w:            w,
		flusher:      flusher,
		id:           id,
		created:      created,
		model:        model,
		includeUsage: includeUsage,
	}
}

// commit 在首个事件写出前提交 SSE 响应头，并清除可能存在的写超时。
func (writer *openAIStreamWriter) commit() {
	if writer.committed {
		return
	}
	rc := http.NewResponseController(writer.w)
	_ = rc.SetWriteDeadline(time.Time{})
	header := writer.w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	writer.w.WriteHeader(http.StatusOK)
	writer.committed = true
}

func (writer *openAIStreamWriter) writeChunk(chunk any) error {
	writer.commit()
	payload, err := json.Marshal(chunk)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(writer.w, "data: "+string(payload)+"\n\n"); err != nil {
		return err
	}
	writer.flush()
	return nil
}

func (writer *openAIStreamWriter) writeChoiceChunk(delta openAIStreamDelta, finishReason *string) error {
	return writer.writeChunk(openAIStreamChunk{
		ID:      writer.id,
		Object:  "chat.completion.chunk",
		Created: writer.created,
		Model:   writer.model,
		Choices: []openAIStreamChoice{{Index: 0, Delta: delta, FinishReason: finishReason}},
	})
}

func (writer *openAIStreamWriter) flush() {
	if writer.flusher != nil {
		writer.flusher.Flush()
	}
}

// handleEvent 把统一流事件翻译为 OpenAI 增量块；首个增量附带 assistant 角色。
func (writer *openAIStreamWriter) handleEvent(event types.ModelStreamEvent) error {
	switch event.Type {
	case types.ModelStreamEventReasoningDelta:
		if event.ReasoningDelta == "" {
			return nil
		}
		delta := openAIStreamDelta{ReasoningContent: &event.ReasoningDelta}
		writer.attachRole(&delta)
		return writer.writeChoiceChunk(delta, nil)
	case types.ModelStreamEventContentDelta:
		if event.ContentDelta == "" {
			return nil
		}
		delta := openAIStreamDelta{Content: &event.ContentDelta}
		writer.attachRole(&delta)
		return writer.writeChoiceChunk(delta, nil)
	case types.ModelStreamEventToolCallDelta:
		writer.emittedTools = true
		delta := openAIToolCallDelta(event)
		writer.attachRole(&delta)
		return writer.writeChoiceChunk(delta, nil)
	default:
		return nil
	}
}

func (writer *openAIStreamWriter) attachRole(delta *openAIStreamDelta) {
	if writer.sentRole {
		return
	}
	delta.Role = "assistant"
	writer.sentRole = true
}

func openAIToolCallDelta(event types.ModelStreamEvent) openAIStreamDelta {
	index := event.ToolCallIndex
	call := openAIStreamToolCall{Index: &index}
	if id := strings.TrimSpace(event.ToolCallID); id != "" {
		call.ID = id
		call.Type = "function"
	}
	function := openAIStreamToolFunction{Name: event.ToolName, Arguments: event.ToolArgumentsDelta}
	if function.Name != "" || function.Arguments != "" {
		call.Function = &function
	}
	return openAIStreamDelta{ToolCalls: []openAIStreamToolCall{call}}
}

// finish 补齐角色块与未推送的增量，然后发出终止块、可选用量块与 [DONE]。
func (writer *openAIStreamWriter) finish(response types.ModelResponse) error {
	if err := writer.emitFallbackBlocks(response); err != nil {
		return err
	}
	reason := openAIFinishReason(response.ToolIntents)
	if err := writer.writeChoiceChunk(openAIStreamDelta{}, &reason); err != nil {
		return err
	}
	if writer.includeUsage {
		if usage := openAIUsageFrom(response.Usage); usage != nil {
			if err := writer.writeChunk(openAIStreamChunk{
				ID:      writer.id,
				Object:  "chat.completion.chunk",
				Created: writer.created,
				Model:   writer.model,
				Choices: []openAIStreamChoice{},
				Usage:   usage,
			}); err != nil {
				return err
			}
		}
	}
	return writer.writeDone()
}

// emitFallbackBlocks 处理上游没有推送任何增量的情形：先补角色块，
// 再把最终响应里的正文与工具调用补发出去，避免内容丢失。
func (writer *openAIStreamWriter) emitFallbackBlocks(response types.ModelResponse) error {
	if writer.sentRole {
		return nil
	}
	if err := writer.writeChoiceChunk(openAIStreamDelta{Role: "assistant"}, nil); err != nil {
		return err
	}
	writer.sentRole = true
	if writer.emittedTools {
		return nil
	}
	if response.Content != "" {
		content := response.Content
		if err := writer.writeChoiceChunk(openAIStreamDelta{Content: &content}, nil); err != nil {
			return err
		}
	}
	return writer.writeToolIntentDeltas(response.ToolIntents)
}

func (writer *openAIStreamWriter) writeToolIntentDeltas(intents []types.ToolIntent) error {
	for index, intent := range intents {
		position := index
		call := openAIStreamToolCall{Index: &position}
		if id := strings.TrimSpace(intent.ID); id != "" {
			call.ID = id
			call.Type = "function"
		}
		function := openAIStreamToolFunction{Name: intent.ToolName, Arguments: openAIToolArguments(intent)}
		call.Function = &function
		if err := writer.writeChoiceChunk(openAIStreamDelta{ToolCalls: []openAIStreamToolCall{call}}, nil); err != nil {
			return err
		}
	}
	return nil
}

// writeErrorEvent 按提交状态选择错误出口：未提交时仍走标准 HTTP JSON 错误，
// 已提交时只能追加一条 SSE 错误事件，且不得再次调用 WriteHeader。
func (writer *openAIStreamWriter) writeErrorEvent(err error) {
	if !writer.committed {
		writeOpenAIError(writer.w, err)
		return
	}
	relayErr := classifyRelayError(err)
	payload, marshalErr := json.Marshal(openAIErrorResponse{Error: openAIErrorBody{
		Message: relayErr.Message,
		Type:    relayErr.ErrorType,
		Code:    relayErrorCode(relayErr.Code),
	}})
	if marshalErr != nil {
		return
	}
	if _, writeErr := io.WriteString(writer.w, "data: "+string(payload)+"\n\n"); writeErr != nil {
		return
	}
	writer.flush()
}

func (writer *openAIStreamWriter) writeDone() error {
	writer.commit()
	if _, err := io.WriteString(writer.w, "data: [DONE]\n\n"); err != nil {
		return err
	}
	writer.flush()
	return nil
}

type openAIStreamChunk struct {
	ID      string               `json:"id"`
	Object  string               `json:"object"`
	Created int64                `json:"created"`
	Model   string               `json:"model"`
	Choices []openAIStreamChoice `json:"choices"`
	Usage   *openAIUsage         `json:"usage,omitempty"`
}

type openAIStreamChoice struct {
	Index        int               `json:"index"`
	Delta        openAIStreamDelta `json:"delta"`
	FinishReason *string           `json:"finish_reason"`
}

type openAIStreamDelta struct {
	Role             string                 `json:"role,omitempty"`
	Content          *string                `json:"content,omitempty"`
	ReasoningContent *string                `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIStreamToolCall `json:"tool_calls,omitempty"`
}

type openAIStreamToolCall struct {
	Index    *int                      `json:"index"`
	ID       string                    `json:"id,omitempty"`
	Type     string                    `json:"type,omitempty"`
	Function *openAIStreamToolFunction `json:"function,omitempty"`
}

type openAIStreamToolFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}
