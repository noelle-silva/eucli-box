package apirelay

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// HandleOpenAIChatCompletions 处理 POST /v1/chat/completions：
// 解析入站 OpenAI 协议、解析暴露模型，再分派到非流式或流式输出。
func (s *system) HandleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	var incoming openAIIncomingRequest
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		writeOpenAIError(w, openAIInvalid("invalid JSON request body"))
		return
	}
	exposed, err := s.ResolveModel(r.Context(), incoming.Model)
	if err != nil {
		writeOpenAIError(w, err)
		return
	}
	modelRequest, err := convertOpenAIRequest(incoming)
	if err != nil {
		writeOpenAIError(w, err)
		return
	}
	modelRequest.Coordinate = exposed.Coordinate
	modelRequest.Stream = incoming.Stream
	if incoming.Stream {
		s.streamOpenAIChatCompletion(w, r, exposed, modelRequest, incoming.StreamOptions)
		return
	}
	s.completeOpenAIChatCompletion(w, r, exposed, modelRequest)
}

func (s *system) completeOpenAIChatCompletion(w http.ResponseWriter, r *http.Request, exposed ExposedModel, request types.ModelRequest) {
	response, err := s.providers.Complete(r.Context(), request)
	if err != nil {
		writeOpenAIError(w, err)
		return
	}
	writeRelayJSON(w, http.StatusOK, s.newOpenAICompletionResponse(exposed, response))
}

func (s *system) newOpenAICompletionResponse(exposed ExposedModel, response types.ModelResponse) openAIChatCompletionResponse {
	return openAIChatCompletionResponse{
		ID:      s.openAICompletionID(response.ID),
		Object:  "chat.completion",
		Created: s.openAICompletionCreated(response.CreatedAt),
		Model:   exposed.ID,
		Choices: []openAIChatChoice{{
			Index:        0,
			Message:      openAIResponseMessage(response),
			FinishReason: openAIFinishReason(response.ToolIntents),
		}},
		Usage: openAIUsageFrom(response.Usage),
	}
}

func (s *system) openAICompletionID(upstreamID string) string {
	if id := strings.TrimSpace(upstreamID); id != "" {
		return id
	}
	return "chatcmpl-" + utils.NewID("relay")
}

func (s *system) openAICompletionCreated(createdAt time.Time) int64 {
	if createdAt.IsZero() {
		return s.now().Unix()
	}
	return createdAt.Unix()
}

func openAIResponseMessage(response types.ModelResponse) openAIAssistantMessage {
	message := openAIAssistantMessage{
		Role:             "assistant",
		ReasoningContent: response.Reasoning,
		ToolCalls:        openAIResponseToolCalls(response.ToolIntents),
	}
	if response.Content != "" || len(response.ToolIntents) == 0 {
		content := response.Content
		message.Content = &content
	}
	return message
}

func openAIResponseToolCalls(intents []types.ToolIntent) []openAIToolCall {
	if len(intents) == 0 {
		return nil
	}
	calls := make([]openAIToolCall, 0, len(intents))
	for _, intent := range intents {
		calls = append(calls, openAIToolCall{
			ID:       intent.ID,
			Type:     "function",
			Function: openAIToolFunction{Name: intent.ToolName, Arguments: openAIToolArguments(intent)},
		})
	}
	return calls
}

// openAIToolArguments 优先回放上游原始参数文本，缺失时把解析后的参数重新编码。
func openAIToolArguments(intent types.ToolIntent) string {
	if raw := strings.TrimSpace(intent.Raw); raw != "" {
		return intent.Raw
	}
	if intent.Arguments == nil {
		return "{}"
	}
	payload, err := json.Marshal(intent.Arguments)
	if err != nil {
		return "{}"
	}
	return string(payload)
}

func openAIFinishReason(intents []types.ToolIntent) string {
	if len(intents) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func openAIUsageFrom(usage *types.TokenUsage) *openAIUsage {
	if usage.IsEmpty() {
		return nil
	}
	prompt := openAITokenCount(usage.InputTokens)
	completion := openAITokenCount(usage.OutputTokens)
	total := prompt + completion
	if usage.TotalTokens != nil {
		total = *usage.TotalTokens
	}
	return &openAIUsage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total}
}

func openAITokenCount(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

type openAIChatCompletionResponse struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []openAIChatChoice `json:"choices"`
	Usage   *openAIUsage       `json:"usage,omitempty"`
}

type openAIChatChoice struct {
	Index        int                    `json:"index"`
	Message      openAIAssistantMessage `json:"message"`
	FinishReason string                 `json:"finish_reason"`
}

type openAIAssistantMessage struct {
	Role             string           `json:"role"`
	Content          *string          `json:"content"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}
