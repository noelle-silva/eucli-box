package modelprovider

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

type openAIAdapter struct{}

type openAIModelListResponse struct {
	Data []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"data"`
}

type openAIUsagePayload struct {
	PromptTokens        *int                       `json:"prompt_tokens"`
	CompletionTokens    *int                       `json:"completion_tokens"`
	TotalTokens         *int                       `json:"total_tokens"`
	PromptTokensDetails *openAIPromptTokensDetails `json:"prompt_tokens_details"`
}

type openAIPromptTokensDetails struct {
	CachedTokens *int `json:"cached_tokens"`
}

type openAICompleteResponse struct {
	ID      string              `json:"id"`
	Usage   *openAIUsagePayload `json:"usage"`
	Choices []struct {
		Message struct {
			Content          string          `json:"content"`
			ReasoningContent string          `json:"reasoning_content"`
			Reasoning        json.RawMessage `json:"reasoning"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}

type openAIStreamResponse struct {
	ID      string               `json:"id"`
	Usage   *openAIUsagePayload  `json:"usage"`
	Choices []openAIStreamChoice `json:"choices"`
	// Error 是上游在流内下发的错误体（如 data: {"error":{...}}），
	// 出现即代表本次生成失败，必须立刻中断而不是当作正常结束。
	Error *openAIStreamErrorPayload `json:"error"`
}

// openAIStreamErrorPayload 是 OpenAI 兼容流内错误事件的错误体。
type openAIStreamErrorPayload struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// providerStreamErrorFallbackMessage 是流内错误体没有任何可读消息时的兜底文案。
const providerStreamErrorFallbackMessage = "provider stream returned error"

// providerStreamFailure 把上游流内错误事件转换为服务失败错误。
// 双协议适配器共用：错误经中转层分类后，以对应协议的流内 error 事件下发给客户端。
func providerStreamFailure(event sseEvent, structuredMessage string, errorType string) error {
	return providerServiceFailedWithDetails(
		providerStreamErrorMessage(event, structuredMessage),
		nil,
		providerStreamErrorDetails(event, errorType),
	)
}

// providerStreamErrorMessage 提取流内错误事件的可读消息：
// 优先结构化错误体的消息，其次从整帧 JSON 中提取，最后退回固定文案。
func providerStreamErrorMessage(event sseEvent, structuredMessage string) string {
	if message := strings.TrimSpace(structuredMessage); message != "" {
		return message
	}
	if message := strings.TrimSpace(upstreamErrorMessage([]byte(event.Data))); message != "" {
		return message
	}
	return providerStreamErrorFallbackMessage
}

// providerStreamErrorDetails 组装流内错误事件的诊断细节：
// 原始帧、可解析的 JSON 与可用的错误类型。
func providerStreamErrorDetails(event sseEvent, errorType string) map[string]any {
	details := map[string]any{"body": event.Data}
	if decoded := decodeJSONBody([]byte(event.Data)); decoded != nil {
		details["json"] = decoded
	}
	if errorType = strings.TrimSpace(errorType); errorType != "" {
		details["type"] = errorType
	}
	return details
}

type openAIStreamChoice struct {
	Delta openAIStreamDelta `json:"delta"`
}

type openAIStreamDelta struct {
	Content          string                `json:"content"`
	ReasoningContent string                `json:"reasoning_content"`
	Reasoning        json.RawMessage       `json:"reasoning"`
	ToolCalls        []openAIToolCallDelta `json:"tool_calls"`
}

type openAIToolCallDelta struct {
	Index    int                    `json:"index"`
	ID       string                 `json:"id"`
	Function openAIToolCallFunction `json:"function"`
}

type openAIToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// openAITokenUsage 把 OpenAI 的用量字段归一为统一容器：原样搬运，不做换算。
func openAITokenUsage(payload *openAIUsagePayload) *types.TokenUsage {
	if payload == nil {
		return nil
	}
	usage := &types.TokenUsage{InputTokens: payload.PromptTokens, OutputTokens: payload.CompletionTokens, TotalTokens: payload.TotalTokens}
	if usage.IsEmpty() {
		return nil
	}
	return usage
}

// openAICacheRate 从 OpenAI 用量里取出缓存命中量与总输入量：
// 未命中量 = 总输入量 − 命中量；任一项缺失即视为没有缓存真值。
func openAICacheRate(payload *openAIUsagePayload) *float64 {
	if payload == nil || payload.PromptTokens == nil || payload.PromptTokensDetails == nil || payload.PromptTokensDetails.CachedTokens == nil {
		return nil
	}
	hit := *payload.PromptTokensDetails.CachedTokens
	miss := *payload.PromptTokens - hit
	return types.CacheRateFromHitMiss(hit, miss)
}

// openAIContextTokens 把 OpenAI 用量归一成这次调用的输入上下文规模：
// prompt_tokens 已经包含命中缓存的令牌，本身就是本次请求的上下文规模，不做加减。
func openAIContextTokens(payload *openAIUsagePayload) *int {
	if payload == nil || payload.PromptTokens == nil {
		return nil
	}
	total := *payload.PromptTokens
	return &total
}

// openAIContextTotalTokens 计算本轮回复完成后的上下文规模：prompt_tokens 加上本次输出。
// 上游直接给出 total_tokens 时以它为准（两者本来就是同一件事），都缺才算没有真值。
func openAIContextTotalTokens(payload *openAIUsagePayload) *int {
	if payload == nil || payload.PromptTokens == nil {
		return nil
	}
	if payload.TotalTokens != nil {
		total := *payload.TotalTokens
		return &total
	}
	if payload.CompletionTokens == nil {
		return nil
	}
	total := *payload.PromptTokens + *payload.CompletionTokens
	return &total
}

type openAIToolCallBuilder struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

type openAIStreamParser struct {
	sse           *sseParser
	onEvent       types.ModelStreamHandler
	id            string
	content       strings.Builder
	reasoning     strings.Builder
	reasoningData string
	toolCalls     map[int]*openAIToolCallBuilder
	usage         *openAIUsagePayload
	createdAt     time.Time
}

type openAIReasoningPayload struct {
	EncryptedContent string `json:"encrypted_content"`
}

func (openAIAdapter) BuildListModelsRequest(provider types.Provider, timeout int64) (types.HTTPRequest, error) {
	return types.HTTPRequest{
		Method:  "GET",
		URL:     joinURL(provider.BaseURL, "/models"),
		Headers: map[string]string{"Authorization": "Bearer " + provider.Key},
		Timeout: time.Duration(timeout),
	}, nil
}

func (openAIAdapter) ParseListModelsResponse(response types.HTTPResponse) ([]types.ModelInfo, error) {
	if err := requireSuccess(response); err != nil {
		return nil, err
	}
	var payload openAIModelListResponse
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return nil, providerParseFailed("failed to parse OpenAI model list", err)
	}
	models := make([]types.ModelInfo, 0, len(payload.Data))
	for _, model := range payload.Data {
		name := model.Name
		if name == "" {
			name = model.ID
		}
		if model.ID != "" {
			models = append(models, types.ModelInfo{ID: model.ID, Name: name})
		}
	}
	return models, nil
}

func (openAIAdapter) BuildCompleteRequest(provider types.Provider, request types.ModelRequest, timeout int64) (types.HTTPRequest, error) {
	messages, err := openAIMessages(request.Messages)
	if err != nil {
		return types.HTTPRequest{}, err
	}
	body := map[string]any{
		"model":    request.Coordinate.ModelID,
		"messages": messages,
	}
	if request.MaxTokens != nil && *request.MaxTokens > 0 {
		body["max_tokens"] = *request.MaxTokens
	}
	// auto 档位表示不表态：不发送 reasoning_effort，交给模型默认行为。
	// 温度与 top_p 是同一组采样参数，与推理参数互斥：开启推理时不发送。
	if effort := openAIReasoningEffort(request.ReasoningEffort); effort != "" {
		body["reasoning_effort"] = effort
	} else {
		if request.Temperature != nil {
			body["temperature"] = *request.Temperature
		}
		if request.TopP != nil {
			body["top_p"] = *request.TopP
		}
	}
	if len(request.Stop) > 0 {
		body["stop"] = request.Stop
	}
	if request.Stream {
		body["stream"] = true
		// 主动索取用量：OpenAI 兼容流式响应默认不带用量，打开 include_usage 后末段带回。
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	if len(request.Tools) > 0 {
		body["tools"] = openAITools(request.Tools, request.RawTools)
	}
	if request.ToolChoice != nil && len(request.Tools) > 0 {
		toolChoice, err := openAIToolChoice(*request.ToolChoice)
		if err != nil {
			return types.HTTPRequest{}, err
		}
		body["tool_choice"] = toolChoice
	}
	payload, err := encodeJSONBody(body)
	if err != nil {
		return types.HTTPRequest{}, err
	}
	return types.HTTPRequest{
		Method:   "POST",
		URL:      joinURL(provider.BaseURL, "/chat/completions"),
		Headers:  map[string]string{"Authorization": "Bearer " + provider.Key, "Content-Type": "application/json"},
		BodyKind: types.HTTPBodyJSON,
		Body:     payload,
		Timeout:  time.Duration(timeout),
	}, nil
}

// openAIToolChoice 把跨协议的工具选择约束落成 OpenAI 的 tool_choice 形态。
// any 在 OpenAI 侧的字面量是 required；tool 必须点名一个工具。
func openAIToolChoice(choice types.ModelToolChoice) (any, error) {
	switch strings.TrimSpace(choice.Mode) {
	case types.ModelToolChoiceAuto:
		return "auto", nil
	case types.ModelToolChoiceNone:
		return "none", nil
	case types.ModelToolChoiceAny:
		return "required", nil
	case types.ModelToolChoiceTool:
		name := strings.TrimSpace(choice.ToolName)
		if name == "" {
			return nil, providerInvalid("tool choice tool name is required", nil)
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": name}}, nil
	default:
		return nil, providerInvalid("tool choice mode is invalid", nil)
	}
}

// openAIReasoningEffort 把统一档位映射成 reasoning_effort 字面量。
// 空档位表示本次调用不开启推理，auto 档位表示不表态，两者都返回空串，
// 由调用方直接省略该字段。
func openAIReasoningEffort(effort types.ReasoningEffort) string {
	if types.TrimReasoningEffort(effort) == "" {
		return ""
	}
	normalized := types.NormalizeReasoningEffort(effort, types.DefaultReasoningEffort)
	if normalized == types.ReasoningEffortAuto {
		return ""
	}
	return string(normalized)
}

func (openAIAdapter) NewCompleteStreamParser(onEvent types.ModelStreamHandler) completeStreamParser {
	parser := &openAIStreamParser{onEvent: onEvent, toolCalls: map[int]*openAIToolCallBuilder{}, createdAt: time.Now().UTC()}
	parser.sse = newSSEParser(parser.acceptEvent)
	return parser
}

func (p *openAIStreamParser) Accept(data []byte) error {
	return p.sse.Accept(data)
}

func (p *openAIStreamParser) Finish(response types.HTTPResponse) (types.ModelResponse, error) {
	if err := requireSuccess(response); err != nil {
		return types.ModelResponse{}, err
	}
	if err := p.sse.Finish(); err != nil {
		return types.ModelResponse{}, err
	}
	result := types.ModelResponse{ID: p.id, Content: p.content.String(), Reasoning: p.reasoning.String(), ReasoningSource: "op", ReasoningData: p.reasoningData, Usage: openAITokenUsage(p.usage), CacheRate: openAICacheRate(p.usage), ContextTokens: openAIContextTokens(p.usage), ContextTotalTokens: openAIContextTotalTokens(p.usage), Raw: response.Body, CreatedAt: p.createdAt}
	indexes := make([]int, 0, len(p.toolCalls))
	for index := range p.toolCalls {
		indexes = append(indexes, index)
	}
	sortInts(indexes)
	for _, index := range indexes {
		builder := p.toolCalls[index]
		if builder == nil || strings.TrimSpace(builder.Name) == "" {
			continue
		}
		argsRaw := builder.Arguments.String()
		args, argumentError := toolIntentArguments(argsRaw)
		id := strings.TrimSpace(builder.ID)
		if id == "" {
			id = "tool-call-" + strconv.Itoa(index)
		}
		result.ToolIntents = append(result.ToolIntents, types.ToolIntent{ID: id, ToolName: builder.Name, Arguments: args, Raw: argsRaw, ArgumentError: argumentError, CreatedAt: result.CreatedAt})
	}
	return result, nil
}

func (p *openAIStreamParser) acceptEvent(event sseEvent) error {
	if strings.TrimSpace(event.Data) == "[DONE]" {
		return nil
	}
	var payload openAIStreamResponse
	if err := json.Unmarshal([]byte(event.Data), &payload); err != nil {
		return providerParseFailed("failed to parse OpenAI stream event", err)
	}
	// 流内错误事件必须立刻失败：继续把后续帧当成正常结束会伪造 finish_reason 与 [DONE]。
	if payload.Error != nil || event.Event == "error" {
		message, errorType := "", ""
		if payload.Error != nil {
			message = payload.Error.Message
			errorType = payload.Error.Type
		}
		return providerStreamFailure(event, message, errorType)
	}
	if p.id == "" {
		p.id = payload.ID
	}
	if payload.Usage != nil {
		p.usage = payload.Usage
	}
	for _, choice := range payload.Choices {
		if err := p.acceptChoiceDelta(choice.Delta); err != nil {
			return err
		}
	}
	return nil
}

// acceptChoiceDelta 应用单条 choice 的内容、推理与工具调用增量。
func (p *openAIStreamParser) acceptChoiceDelta(delta openAIStreamDelta) error {
	if err := p.acceptContentDelta(delta.Content); err != nil {
		return err
	}
	if err := p.acceptReasoningDelta(delta.ReasoningContent, delta.Reasoning); err != nil {
		return err
	}
	return p.acceptToolCallDeltas(delta.ToolCalls)
}

// acceptContentDelta 累积正文增量并通知流事件回调。
func (p *openAIStreamParser) acceptContentDelta(content string) error {
	if content == "" {
		return nil
	}
	p.content.WriteString(content)
	if p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventContentDelta, ContentDelta: content, Content: p.content.String(), CreatedAt: time.Now().UTC()})
}

// acceptReasoningDelta 累积推理增量与推理数据并通知流事件回调。
func (p *openAIStreamParser) acceptReasoningDelta(reasoningContent string, rawReasoning json.RawMessage) error {
	reasoningDelta := reasoningContent
	reasoningData := ""
	if text, data, err := parseOpenAIReasoningPayload(rawReasoning); err != nil {
		return providerParseFailed("failed to parse OpenAI stream reasoning payload", err)
	} else {
		if reasoningDelta == "" {
			reasoningDelta = text
		}
		reasoningData = data
	}
	if reasoningDelta != "" {
		p.reasoning.WriteString(reasoningDelta)
	}
	if reasoningData != "" {
		p.reasoningData = reasoningData
	}
	if (reasoningDelta == "" && reasoningData == "") || p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: reasoningDelta, Reasoning: p.reasoning.String(), ReasoningSource: "op", ReasoningData: p.reasoningData, CreatedAt: time.Now().UTC()})
}

// acceptToolCallDeltas 把工具调用增量累积到按索引对应的构建器，
// 并在本条增量有实际内容时实时通知流事件回调。
func (p *openAIStreamParser) acceptToolCallDeltas(toolCalls []openAIToolCallDelta) error {
	for _, toolCall := range toolCalls {
		builder := p.toolCalls[toolCall.Index]
		if builder == nil {
			builder = &openAIToolCallBuilder{}
			p.toolCalls[toolCall.Index] = builder
		}
		if toolCall.ID != "" {
			builder.ID = toolCall.ID
		}
		if toolCall.Function.Name != "" {
			builder.Name = toolCall.Function.Name
		}
		if toolCall.Function.Arguments != "" {
			builder.Arguments.WriteString(toolCall.Function.Arguments)
		}
		if p.onEvent == nil || (toolCall.ID == "" && toolCall.Function.Name == "" && toolCall.Function.Arguments == "") {
			continue
		}
		if err := p.onEvent(types.ModelStreamEvent{
			Type:               types.ModelStreamEventToolCallDelta,
			ToolCallIndex:      toolCall.Index,
			ToolCallID:         toolCall.ID,
			ToolName:           toolCall.Function.Name,
			ToolArgumentsDelta: toolCall.Function.Arguments,
			CreatedAt:          time.Now().UTC(),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (openAIAdapter) ParseCompleteResponse(response types.HTTPResponse) (types.ModelResponse, error) {
	if err := requireSuccess(response); err != nil {
		return types.ModelResponse{}, err
	}
	var payload openAICompleteResponse
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return types.ModelResponse{}, providerParseFailed("failed to parse OpenAI completion", err)
	}
	result := types.ModelResponse{ID: payload.ID, Usage: openAITokenUsage(payload.Usage), CacheRate: openAICacheRate(payload.Usage), ContextTokens: openAIContextTokens(payload.Usage), ContextTotalTokens: openAIContextTotalTokens(payload.Usage), Raw: response.Body, CreatedAt: time.Now().UTC()}
	if len(payload.Choices) == 0 {
		return result, nil
	}
	message := payload.Choices[0].Message
	result.Content = message.Content
	result.Reasoning = message.ReasoningContent
	text, data, err := parseOpenAIReasoningPayload(message.Reasoning)
	if err != nil {
		return types.ModelResponse{}, providerParseFailed("failed to parse OpenAI reasoning payload", err)
	}
	if result.Reasoning == "" {
		result.Reasoning = text
	}
	result.ReasoningData = data
	if strings.TrimSpace(result.Reasoning) != "" || strings.TrimSpace(result.ReasoningData) != "" {
		result.ReasoningSource = "op"
	}
	for _, toolCall := range message.ToolCalls {
		args, argumentError := toolIntentArguments(toolCall.Function.Arguments)
		result.ToolIntents = append(result.ToolIntents, types.ToolIntent{ID: toolCall.ID, ToolName: toolCall.Function.Name, Arguments: args, Raw: toolCall.Function.Arguments, ArgumentError: argumentError, CreatedAt: result.CreatedAt})
	}
	return result, nil
}

func parseOpenAIReasoningPayload(raw json.RawMessage) (string, string, error) {
	if len(raw) == 0 {
		return "", "", nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", "", nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", "", err
		}
		return text, "", nil
	}
	var payload openAIReasoningPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", err
	}
	return "", strings.TrimSpace(payload.EncryptedContent), nil
}

func openAIMessages(messages []types.PromptMessage) ([]map[string]any, error) {
	converted := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		toolParts := promptToolParts(message)
		if message.Role == "assistant" && len(toolParts) > 0 {
			if err := requireToolResults(toolParts); err != nil {
				return nil, err
			}
			assistant := openAIAssistantMessage(message)
			toolCalls := make([]map[string]any, 0, len(toolParts))
			for _, part := range toolParts {
				arguments, err := toolArgumentsJSON(part)
				if err != nil {
					return nil, err
				}
				toolCalls = append(toolCalls, map[string]any{"id": part.CallID, "type": "function", "function": map[string]any{"name": part.ToolName, "arguments": arguments}})
			}
			assistant["tool_calls"] = toolCalls
			converted = append(converted, assistant)
			for _, part := range toolParts {
				if part.Result == nil {
					continue
				}
				converted = append(converted, map[string]any{"role": "tool", "tool_call_id": part.CallID, "content": toolResultText(part)})
			}
			// 工具产物图跟随工具结果之后：补一条用户消息装图，
			// 图前带锚点文字，模型不会把它误认成用户发言。
			if len(message.ToolImages) > 0 {
				converted = append(converted, openAIToolImagesMessage(toolParts, message.ToolImages))
			}
			continue
		}
		if message.Role == "assistant" {
			converted = append(converted, openAIAssistantMessage(message))
		} else {
			converted = append(converted, map[string]any{"role": message.Role, "content": openAIMessageContent(message)})
		}
	}
	return converted, nil
}

// openAIToolImagesMessage 把工具产物图组装为一条用户消息：
// 每张图前带锚点文字；图片只出现在这里，不出现在助手消息上。
// 超出预算的图不发图片本体，只发锚点文字与占位文字。
func openAIToolImagesMessage(toolParts []types.MessagePart, images []types.PromptToolImage) map[string]any {
	items := []map[string]any{}
	for _, image := range images {
		items = append(items, map[string]any{"type": "text", "text": toolImageAnchorText(toolNameForCall(toolParts, image.CallID), image.CallID, image.AttachmentID)})
		if placeholder := strings.TrimSpace(image.Placeholder); placeholder != "" {
			items = append(items, map[string]any{"type": "text", "text": placeholder})
			continue
		}
		items = append(items, map[string]any{"type": "image_url", "image_url": map[string]any{"url": image.DataURL}})
	}
	return map[string]any{"role": "user", "content": items}
}

// openAIAssistantMessage 组装历史助手消息。
// 思维链按 source 隔离：明文 reasoning_content 与加密体 reasoning.encrypted_content
// 都只取 source 为 "op" 的片段，同进同退；该消息没有 "op" 来源记录时两个字段都不发。
func openAIAssistantMessage(message types.PromptMessage) map[string]any {
	assistant := map[string]any{"role": "assistant", "content": openAIMessageContent(message)}
	if reasoning := promptReasoningTextForSource(message, "op"); reasoning != "" {
		assistant["reasoning_content"] = reasoning
	}
	if part, ok := firstPromptReasoningPartForSource(message, "op"); ok {
		if data := strings.TrimSpace(part.Data); data != "" {
			assistant["reasoning"] = map[string]any{"encrypted_content": data}
		}
	}
	return assistant
}

func openAIMessageContent(message types.PromptMessage) any {
	if len(message.Images) == 0 {
		return message.Content
	}
	parts := []map[string]any{}
	if strings.TrimSpace(message.Content) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": message.Content})
	}
	for _, image := range message.Images {
		if placeholder := strings.TrimSpace(image.Placeholder); placeholder != "" {
			parts = append(parts, map[string]any{"type": "text", "text": placeholder})
			continue
		}
		dataURL := strings.TrimSpace(image.DataURL)
		if dataURL == "" {
			continue
		}
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL}})
	}
	if len(parts) == 0 {
		return message.Content
	}
	return parts
}

func openAITools(tools []types.ToolDefinition, raw bool) []map[string]any {
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		converted = append(converted, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": modelToolDescriptionForRequest(tool, raw),
				"parameters":  toolSchemaForRequest(tool.InputSchema, raw),
			},
		})
	}
	return converted
}
