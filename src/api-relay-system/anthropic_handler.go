package apirelay

import (
	"context"
	"encoding/json"
	"net/http"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// HandleAnthropicMessages 提供 POST /v1/messages：
// 入站 Anthropic Messages 请求统一转换为内核模型请求，经模型供应系统
// 完成调度、兜底与熔断后，再按 Anthropic 协议输出非流式响应或 SSE 事件流。
func (s *system) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	var request anthropicIncomingRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeAnthropicError(w, newRelayInvalidError("invalid request body", "", ""))
		return
	}
	modelRequest, err := convertAnthropicRequest(request)
	if err != nil {
		writeAnthropicError(w, err)
		return
	}
	exposed, err := s.ResolveModel(r.Context(), request.Model)
	if err != nil {
		writeAnthropicError(w, err)
		return
	}
	modelRequest.Coordinate = exposed.Coordinate
	modelRequest.Stream = request.Stream
	if request.Stream {
		s.streamAnthropicMessages(r.Context(), w, exposed.ID, modelRequest)
		return
	}
	response, err := s.providers.Complete(r.Context(), modelRequest)
	if err != nil {
		writeAnthropicError(w, err)
		return
	}
	writeRelayJSON(w, http.StatusOK, anthropicMessageFromResponse(exposed.ID, response))
}

// anthropicMessageFromResponse 按 Anthropic message 结构组装非流式响应。
func anthropicMessageFromResponse(model string, response types.ModelResponse) anthropicMessageResponse {
	id := response.ID
	if id == "" {
		id = utils.NewID("msg")
	}
	content := make([]any, 0, 2+len(response.ToolIntents))
	content = append(content, anthropicReasoningContent(response)...)
	if response.Content != "" || (len(content) == 0 && len(response.ToolIntents) == 0) {
		content = append(content, anthropicTextBlock{Type: "text", Text: response.Content})
	}
	for _, intent := range response.ToolIntents {
		answer := intent.Arguments
		if answer == nil {
			answer = map[string]any{}
		}
		content = append(content, anthropicToolUseBlock{
			Type:  "tool_use",
			ID:    intent.ID,
			Name:  intent.ToolName,
			Input: answer,
		})
	}
	stopReason := "end_turn"
	if len(response.ToolIntents) > 0 {
		stopReason = "tool_use"
	}
	return anthropicMessageResponse{
		ID:           id,
		Type:         "message",
		Role:         "assistant",
		Model:        model,
		Content:      content,
		StopReason:   stopReason,
		StopSequence: nil,
		Usage:        anthropicUsageFromTokenUsage(response.Usage),
	}
}

// anthropicReasoningContent 把上游思维链还原为 thinking / redacted_thinking 块。
// 加密载体与可见思考同时存在时依次输出两个块（先 redacted_thinking，再 thinking）；
// 只有其一存在时只输出对应块。
func anthropicReasoningContent(response types.ModelResponse) []any {
	var blocks []any
	if response.ReasoningSource == "an" && response.ReasoningData != "" {
		blocks = append(blocks, anthropicRedactedThinkingBlock{Type: "redacted_thinking", Data: response.ReasoningData})
	}
	if response.Reasoning != "" || response.ReasoningSignature != "" {
		blocks = append(blocks, anthropicThinkingBlock{
			Type:      "thinking",
			Thinking:  response.Reasoning,
			Signature: response.ReasoningSignature,
		})
	}
	return blocks
}

// anthropicUsageFromTokenUsage 取统一用量中的输入与输出真值，缺失按 0 处理。
func anthropicUsageFromTokenUsage(usage *types.TokenUsage) anthropicUsage {
	converted := anthropicUsage{}
	if usage == nil {
		return converted
	}
	if usage.InputTokens != nil {
		converted.InputTokens = *usage.InputTokens
	}
	if usage.OutputTokens != nil {
		converted.OutputTokens = *usage.OutputTokens
	}
	return converted
}

// streamAnthropicMessages 驱动一次 SSE 流式回复：
// 写流失败会向上游传播，以终止本次生成；流结束后的收尾由 writer 负责。
func (s *system) streamAnthropicMessages(ctx context.Context, w http.ResponseWriter, model string, request types.ModelRequest) {
	writer := newAnthropicStreamWriter(w, utils.NewID("msg"), model)
	response, err := s.providers.CompleteStream(ctx, request, writer.handleEvent)
	if err != nil {
		writer.writeError(err)
		return
	}
	writer.finish(response)
}

// ----- 非流式响应载荷 -----

type anthropicMessageResponse struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Model        string         `json:"model"`
	Content      []any          `json:"content"`
	StopReason   string         `json:"stop_reason"`
	StopSequence any            `json:"stop_sequence"`
	Usage        anthropicUsage `json:"usage"`
}

type anthropicUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type anthropicThinkingBlock struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking"`
	Signature string `json:"signature,omitempty"`
}

type anthropicRedactedThinkingBlock struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

type anthropicTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type anthropicToolUseBlock struct {
	Type  string         `json:"type"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}
