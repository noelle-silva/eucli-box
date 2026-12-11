package apirelay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

const (
	anthropicBlockKindThinking = "thinking"
	anthropicBlockKindText     = "text"
	anthropicBlockKindToolUse  = "tool_use"
)

// anthropicStreamWriter 承载一次 Anthropic SSE 回复的全部状态。
//
// HTTP 响应头延迟到首个事件时才提交：在此之前上游或模型解析失败，
// 仍能按普通 HTTP 错误返回标准 Anthropic JSON 错误体。
type anthropicStreamWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	id      string
	model   string

	committed bool

	nextBlockIndex      int
	activeBlockKind     string
	activeBlockIndex    int
	activeToolOrdinal   int
	emittedToolOrdinals map[int]bool
	lastSignature       string
	// lastRedactedData 记录已下发的加密思考载体：解析器会在后续每个思考事件里
	// 重复携带整份数据，按值去重，保证 redacted_thinking 块只发送一次。
	lastRedactedData string
}

func newAnthropicStreamWriter(w http.ResponseWriter, id string, model string) *anthropicStreamWriter {
	flusher, _ := w.(http.Flusher)
	return &anthropicStreamWriter{
		w:                   w,
		flusher:             flusher,
		id:                  id,
		model:               model,
		emittedToolOrdinals: map[int]bool{},
	}
}

// handleEvent 把内核对齐后的流事件翻译为 Anthropic SSE 事件。
// 写流失败原样返回，由模型供应系统终止本次生成。
func (w *anthropicStreamWriter) handleEvent(event types.ModelStreamEvent) error {
	switch event.Type {
	case types.ModelStreamEventReasoningDelta:
		return w.handleReasoningDelta(event)
	case types.ModelStreamEventContentDelta:
		return w.handleContentDelta(event)
	case types.ModelStreamEventToolCallDelta:
		return w.handleToolCallDelta(event)
	default:
		return nil
	}
}

// ensureStarted 提交 SSE 响应头并发出 message_start；只执行一次。
func (w *anthropicStreamWriter) ensureStarted() error {
	if w.committed {
		return nil
	}
	controller := http.NewResponseController(w.w)
	_ = controller.SetWriteDeadline(time.Time{})
	header := w.w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.w.WriteHeader(http.StatusOK)
	w.committed = true
	return w.writeRawEvent("message_start", anthropicMessageStartEvent{
		Type: "message_start",
		Message: anthropicStreamMessage{
			ID:           w.id,
			Type:         "message",
			Role:         "assistant",
			Model:        w.model,
			Content:      []any{},
			StopReason:   nil,
			StopSequence: nil,
			Usage:        anthropicUsage{},
		},
	})
}

// writeEvent 保证流已开始后写出一个具名事件并 flush。
func (w *anthropicStreamWriter) writeEvent(eventType string, payload any) error {
	if err := w.ensureStarted(); err != nil {
		return err
	}
	return w.writeRawEvent(eventType, payload)
}

func (w *anthropicStreamWriter) writeRawEvent(eventType string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w.w, "event: %s\ndata: %s\n\n", eventType, data); err != nil {
		return err
	}
	if w.flusher != nil {
		w.flusher.Flush()
	}
	return nil
}

// handleReasoningDelta 处理思考增量：加密载体落成一个独立的 redacted_thinking 块，
// 明文增量与签名增量则归入 thinking 块。二者可出现在同一事件中，各自独立下发。
func (w *anthropicStreamWriter) handleReasoningDelta(event types.ModelStreamEvent) error {
	if event.ReasoningSource == "an" && event.ReasoningData != "" && event.ReasoningData != w.lastRedactedData {
		if err := w.emitRedactedThinking(event.ReasoningData); err != nil {
			return err
		}
		w.lastRedactedData = event.ReasoningData
	}
	signatureDelta := w.nextSignatureDelta(event.ReasoningSignature)
	if event.ReasoningDelta == "" && signatureDelta == "" {
		return nil
	}
	if w.activeBlockKind != anthropicBlockKindThinking {
		if err := w.startBlock(anthropicBlockKindThinking, anthropicThinkingBlock{Type: anthropicBlockKindThinking}); err != nil {
			return err
		}
	}
	if event.ReasoningDelta != "" {
		if err := w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
			Type:  "content_block_delta",
			Index: w.activeBlockIndex,
			Delta: anthropicThinkingDelta{Type: "thinking_delta", Thinking: event.ReasoningDelta},
		}); err != nil {
			return err
		}
	}
	if signatureDelta == "" {
		return nil
	}
	w.lastSignature = event.ReasoningSignature
	return w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
		Type:  "content_block_delta",
		Index: w.activeBlockIndex,
		Delta: anthropicSignatureDelta{Type: "signature_delta", Signature: signatureDelta},
	})
}

// nextSignatureDelta 把解析器累计的完整签名折算成尚未下发的增量后缀。
// 解析器每次 signature_delta 都把累计后的完整签名放在事件里，因此必须先对比
// 上一次签名，只发新增后缀，避免重复发送同一份签名。
func (w *anthropicStreamWriter) nextSignatureDelta(signature string) string {
	if signature == "" {
		return ""
	}
	return strings.TrimPrefix(signature, w.lastSignature)
}

// emitRedactedThinking 落成一个自包含的 redacted_thinking 块：START 后立即 STOP。
func (w *anthropicStreamWriter) emitRedactedThinking(data string) error {
	if err := w.closeActiveBlock(); err != nil {
		return err
	}
	index := w.nextBlockIndex
	w.nextBlockIndex++
	if err := w.writeEvent("content_block_start", anthropicContentBlockStartEvent{
		Type:         "content_block_start",
		Index:        index,
		ContentBlock: anthropicRedactedThinkingBlock{Type: "redacted_thinking", Data: data},
	}); err != nil {
		return err
	}
	return w.writeEvent("content_block_stop", anthropicContentBlockStopEvent{Type: "content_block_stop", Index: index})
}

// handleContentDelta 处理正文增量：块类型切换时先关闭当前块。
func (w *anthropicStreamWriter) handleContentDelta(event types.ModelStreamEvent) error {
	if event.ContentDelta == "" {
		return nil
	}
	if w.activeBlockKind != anthropicBlockKindText {
		if err := w.startBlock(anthropicBlockKindText, anthropicTextBlock{Type: anthropicBlockKindText}); err != nil {
			return err
		}
	}
	return w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
		Type:  "content_block_delta",
		Index: w.activeBlockIndex,
		Delta: anthropicTextDelta{Type: "text_delta", Text: event.ContentDelta},
	})
}

// handleToolCallDelta 处理工具调用增量：同一个 ToolCallIndex 复用当前块，
// 切换到下一个工具时关闭旧块并开启新块。
func (w *anthropicStreamWriter) handleToolCallDelta(event types.ModelStreamEvent) error {
	if w.activeBlockKind != anthropicBlockKindToolUse || w.activeToolOrdinal != event.ToolCallIndex {
		if err := w.startToolBlock(event); err != nil {
			return err
		}
	}
	if event.ToolArgumentsDelta == "" {
		return nil
	}
	return w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
		Type:  "content_block_delta",
		Index: w.activeBlockIndex,
		Delta: anthropicInputJSONDelta{Type: "input_json_delta", PartialJSON: event.ToolArgumentsDelta},
	})
}

func (w *anthropicStreamWriter) startToolBlock(event types.ModelStreamEvent) error {
	block := anthropicToolUseBlock{
		Type:  anthropicBlockKindToolUse,
		ID:    event.ToolCallID,
		Name:  event.ToolName,
		Input: map[string]any{},
	}
	if err := w.startBlock(anthropicBlockKindToolUse, block); err != nil {
		return err
	}
	w.activeToolOrdinal = event.ToolCallIndex
	w.emittedToolOrdinals[event.ToolCallIndex] = true
	return nil
}

// startBlock 关闭当前活动块后分配新块下标并发出 content_block_start。
func (w *anthropicStreamWriter) startBlock(kind string, block any) error {
	if err := w.closeActiveBlock(); err != nil {
		return err
	}
	index := w.nextBlockIndex
	w.nextBlockIndex++
	if err := w.writeEvent("content_block_start", anthropicContentBlockStartEvent{
		Type:         "content_block_start",
		Index:        index,
		ContentBlock: block,
	}); err != nil {
		return err
	}
	w.activeBlockKind = kind
	w.activeBlockIndex = index
	return nil
}

// closeActiveBlock 关闭当前活动块；没有活动块时是空操作。
func (w *anthropicStreamWriter) closeActiveBlock() error {
	if w.activeBlockKind == "" {
		return nil
	}
	index := w.activeBlockIndex
	w.activeBlockKind = ""
	return w.writeEvent("content_block_stop", anthropicContentBlockStopEvent{Type: "content_block_stop", Index: index})
}

// finish 收尾一次已成功完成的流：补齐未推增量的内容，随后发出
// message_delta 与 message_stop。
func (w *anthropicStreamWriter) finish(response types.ModelResponse) {
	if err := w.ensureStarted(); err != nil {
		return
	}
	if len(w.emittedToolOrdinals) == 0 && len(response.ToolIntents) > 0 {
		if err := w.emitToolIntents(response.ToolIntents); err != nil {
			return
		}
	}
	if w.nextBlockIndex == 0 && response.Content != "" {
		if err := w.emitFullText(response.Content); err != nil {
			return
		}
	}
	if err := w.closeActiveBlock(); err != nil {
		return
	}
	if err := w.writeEvent("message_delta", anthropicMessageDeltaEvent{
		Type: "message_delta",
		Delta: anthropicMessageDelta{
			StopReason:   anthropicStopReason(response.ToolIntents),
			StopSequence: nil,
		},
		Usage: anthropicUsageFromTokenUsage(response.Usage),
	}); err != nil {
		return
	}
	_ = w.writeEvent("message_stop", anthropicMessageStopEvent{Type: "message_stop"})
}

// emitToolIntents 把最终响应里的工具调用按未推增量的场景整块补发：
// 每个工具一个 START + 一段完整 input_json_delta + STOP。
func (w *anthropicStreamWriter) emitToolIntents(intents []types.ToolIntent) error {
	if err := w.closeActiveBlock(); err != nil {
		return err
	}
	for _, intent := range intents {
		index := w.nextBlockIndex
		w.nextBlockIndex++
		if err := w.writeEvent("content_block_start", anthropicContentBlockStartEvent{
			Type:  "content_block_start",
			Index: index,
			ContentBlock: anthropicToolUseBlock{
				Type:  anthropicBlockKindToolUse,
				ID:    intent.ID,
				Name:  intent.ToolName,
				Input: map[string]any{},
			},
		}); err != nil {
			return err
		}
		arguments, err := marshalAnthropicToolArguments(intent.Arguments)
		if err != nil {
			return err
		}
		if err := w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
			Type:  "content_block_delta",
			Index: index,
			Delta: anthropicInputJSONDelta{Type: "input_json_delta", PartialJSON: arguments},
		}); err != nil {
			return err
		}
		if err := w.writeEvent("content_block_stop", anthropicContentBlockStopEvent{Type: "content_block_stop", Index: index}); err != nil {
			return err
		}
	}
	return nil
}

// emitFullText 在没有任何增量时补发一段完整正文。
func (w *anthropicStreamWriter) emitFullText(text string) error {
	if err := w.startBlock(anthropicBlockKindText, anthropicTextBlock{Type: anthropicBlockKindText}); err != nil {
		return err
	}
	return w.writeEvent("content_block_delta", anthropicContentBlockDeltaEvent{
		Type:  "content_block_delta",
		Index: w.activeBlockIndex,
		Delta: anthropicTextDelta{Type: "text_delta", Text: text},
	})
}

// writeError 在流结束后按提交状态选择错误出口：
// 未提交时返回标准 HTTP 错误；已提交时发出一条 SSE error 事件。
func (w *anthropicStreamWriter) writeError(err error) {
	if !w.committed {
		writeAnthropicError(w.w, err)
		return
	}
	relayErr := classifyRelayError(err)
	_ = w.writeEvent("error", anthropicStreamErrorEvent{
		Type:  "error",
		Error: anthropicErrorBody{Type: relayErr.ErrorType, Message: relayErr.Message},
	})
}

func anthropicStopReason(intents []types.ToolIntent) string {
	if len(intents) > 0 {
		return "tool_use"
	}
	return "end_turn"
}

func marshalAnthropicToolArguments(arguments map[string]any) (string, error) {
	if arguments == nil {
		return "{}", nil
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// ----- SSE 事件载荷 -----

type anthropicMessageStartEvent struct {
	Type    string                 `json:"type"`
	Message anthropicStreamMessage `json:"message"`
}

type anthropicStreamMessage struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Model        string         `json:"model"`
	Content      []any          `json:"content"`
	StopReason   any            `json:"stop_reason"`
	StopSequence any            `json:"stop_sequence"`
	Usage        anthropicUsage `json:"usage"`
}

type anthropicContentBlockStartEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock any    `json:"content_block"`
}

type anthropicContentBlockDeltaEvent struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta any    `json:"delta"`
}

type anthropicContentBlockStopEvent struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
}

type anthropicMessageDeltaEvent struct {
	Type  string                `json:"type"`
	Delta anthropicMessageDelta `json:"delta"`
	Usage anthropicUsage        `json:"usage"`
}

type anthropicMessageDelta struct {
	StopReason   string `json:"stop_reason"`
	StopSequence any    `json:"stop_sequence"`
}

type anthropicMessageStopEvent struct {
	Type string `json:"type"`
}

type anthropicStreamErrorEvent struct {
	Type  string             `json:"type"`
	Error anthropicErrorBody `json:"error"`
}

type anthropicThinkingDelta struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type anthropicSignatureDelta struct {
	Type      string `json:"type"`
	Signature string `json:"signature"`
}

type anthropicTextDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type anthropicInputJSONDelta struct {
	Type        string `json:"type"`
	PartialJSON string `json:"partial_json"`
}
