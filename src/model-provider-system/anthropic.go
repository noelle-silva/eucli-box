package modelprovider

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

// anthropicAdapter 对应一条 Anthropic 轨道。两条轨道共用全部请求/响应逻辑，
// 仅在思考参数的构造上不同，形态由 thinking 决定。
type anthropicAdapter struct {
	thinking anthropicThinkingBuilder
}

type anthropicModelListResponse struct {
	Data []struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"data"`
}

type anthropicUsagePayload struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	// OutputTokensDetails 里带 thinking_tokens：本轮输出中用于内部推理的量。
	// 它与正文共用 output_tokens 配额，因此诊断截断时必须一并读出来。
	OutputTokensDetails *struct {
		ThinkingTokens *int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// anthropicOutputTokens 取本轮输出总量，缺失按 0 处理（仅用于错误诊断）。
func anthropicOutputTokens(payload *anthropicUsagePayload) int {
	if payload == nil || payload.OutputTokens == nil {
		return 0
	}
	return *payload.OutputTokens
}

// anthropicThinkingTokens 取本轮思考用量，缺失按 0 处理（仅用于错误诊断）。
func anthropicThinkingTokens(payload *anthropicUsagePayload) int {
	if payload == nil || payload.OutputTokensDetails == nil || payload.OutputTokensDetails.ThinkingTokens == nil {
		return 0
	}
	return *payload.OutputTokensDetails.ThinkingTokens
}

// anthropicTokenUsage 把 Anthropic 的用量字段归一为统一容器：原样搬运，不做换算。
func anthropicTokenUsage(payload *anthropicUsagePayload) *types.TokenUsage {
	if payload == nil {
		return nil
	}
	usage := &types.TokenUsage{InputTokens: payload.InputTokens, OutputTokens: payload.OutputTokens}
	if usage.IsEmpty() {
		return nil
	}
	return usage
}

// anthropicCacheRate 从 Anthropic 用量里取出缓存命中量与未命中量：
// 命中量 = 从缓存读取量；未命中量 = 新鲜输入量 + 写入缓存量。
// 任一项缺失即视为没有缓存真值。
func anthropicCacheRate(payload *anthropicUsagePayload) *float64 {
	if payload == nil || payload.InputTokens == nil || payload.CacheReadInputTokens == nil || payload.CacheCreationInputTokens == nil {
		return nil
	}
	return types.CacheRateFromHitMiss(*payload.CacheReadInputTokens, *payload.InputTokens+*payload.CacheCreationInputTokens)
}

// anthropicContextTokens 把 Anthropic 用量归一成这次调用的输入上下文规模：
// input_tokens 只统计新鲜输入，缓存读取量与缓存写入量同样是本次请求带给模型的上下文，
// 三者之和才是上下文真值。input_tokens 缺失即视为没有真值；
// 两个缓存计数在未启用缓存时上游不返回，缺失即视为 0。
func anthropicContextTokens(payload *anthropicUsagePayload) *int {
	if payload == nil || payload.InputTokens == nil {
		return nil
	}
	total := *payload.InputTokens
	if payload.CacheCreationInputTokens != nil {
		total += *payload.CacheCreationInputTokens
	}
	if payload.CacheReadInputTokens != nil {
		total += *payload.CacheReadInputTokens
	}
	return &total
}

// anthropicContextTotalTokens 计算本轮回复完成后的上下文规模：
// 模型这次读到的输入上下文加上它这次写出来的输出，也就是回复之后上下文到达的量。
// 输入侧或输出量任一项缺失即没有真值，不虚构。
func anthropicContextTotalTokens(payload *anthropicUsagePayload) *int {
	input := anthropicContextTokens(payload)
	if input == nil || payload.OutputTokens == nil {
		return nil
	}
	total := *input + *payload.OutputTokens
	return &total
}

type anthropicCompleteResponse struct {
	ID         string                 `json:"id"`
	StopReason string                 `json:"stop_reason"`
	Usage      *anthropicUsagePayload `json:"usage"`
	Content    []struct {
		Type      string         `json:"type"`
		Text      string         `json:"text"`
		Thinking  string         `json:"thinking"`
		Signature string         `json:"signature"`
		Data      string         `json:"data"`
		ID        string         `json:"id"`
		Name      string         `json:"name"`
		Input     map[string]any `json:"input"`
	} `json:"content"`
}

type anthropicStreamPayload struct {
	Type    string `json:"type"`
	Message struct {
		ID    string                 `json:"id"`
		Usage *anthropicUsagePayload `json:"usage"`
	} `json:"message"`
	Usage *anthropicUsagePayload `json:"usage"`
	Index int                    `json:"index"`
	// StopReason 出现在 message_delta 事件里，标记本轮生成为何结束。
	StopReason   string `json:"stop_reason"`
	ContentBlock struct {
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
		// StopReason 随 message_delta 事件下发，标记本轮生成为何结束。
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	// Error 是上游在流内下发的错误体（event: error），出现即代表本次生成失败。
	Error *anthropicStreamErrorPayload `json:"error"`
}

// anthropicStreamErrorPayload 是 Anthropic 流内错误事件的错误体。
type anthropicStreamErrorPayload struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type anthropicToolUseBuilder struct {
	ID          string
	Name        string
	Input       map[string]any
	PartialJSON strings.Builder
}

type anthropicStreamParser struct {
	sse                *sseParser
	onEvent            types.ModelStreamHandler
	id                 string
	stopReason         string
	content            strings.Builder
	reasoning          strings.Builder
	reasoningSignature string
	reasoningData      string
	toolUses           map[int]*anthropicToolUseBuilder
	// toolOrdinals 把 Anthropic 的内容块下标（可能从 1 或 2 开始）映射为
	// 连续 0-based 的工具序号；nextToolOrdinal 是下一个待分配的序号。
	toolOrdinals    map[int]int
	nextToolOrdinal int
	usage           *anthropicUsagePayload
	createdAt       time.Time
}

func (anthropicAdapter) BuildListModelsRequest(provider types.Provider, timeout int64) (types.HTTPRequest, error) {
	return types.HTTPRequest{
		Method: "GET",
		URL:    joinURL(provider.BaseURL, "/models"),
		Headers: map[string]string{
			"x-api-key":         provider.Key,
			"anthropic-version": "2023-06-01",
		},
		Timeout: time.Duration(timeout),
	}, nil
}

func (anthropicAdapter) ParseListModelsResponse(response types.HTTPResponse) ([]types.ModelInfo, error) {
	if err := requireSuccess(response); err != nil {
		return nil, err
	}
	var payload anthropicModelListResponse
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return nil, providerParseFailed("failed to parse Anthropic model list", err)
	}
	models := make([]types.ModelInfo, 0, len(payload.Data))
	for _, model := range payload.Data {
		name := model.DisplayName
		if name == "" {
			name = model.ID
		}
		if model.ID != "" {
			models = append(models, types.ModelInfo{ID: model.ID, Name: name})
		}
	}
	return models, nil
}

func (a anthropicAdapter) BuildCompleteRequest(provider types.Provider, request types.ModelRequest, timeout int64) (types.HTTPRequest, error) {
	messages, systemText, err := anthropicMessages(request.Messages)
	if err != nil {
		return types.HTTPRequest{}, err
	}
	body := map[string]any{
		"model":    request.Coordinate.ModelID,
		"messages": messages,
	}
	// 思考参数按轨道形态构造，输出上限随之推导。
	// auto 档位与未开启推理都不发送思考字段，由模型默认行为决定。
	body["max_tokens"] = a.thinking.apply(body, request.ReasoningEffort, request.MaxTokens)
	// 温度与 top_p 是同一组采样参数，与思考参数互斥：思考开启时不发送。
	if request.ReasoningEffort == "" {
		if request.Temperature != nil {
			body["temperature"] = *request.Temperature
		}
		if request.TopP != nil {
			body["top_p"] = *request.TopP
		}
	}
	if len(request.Stop) > 0 {
		body["stop_sequences"] = request.Stop
	}
	if request.Stream {
		body["stream"] = true
	}
	if systemText != "" {
		body["system"] = anthropicSystemContent(systemText)
	}
	if len(request.Tools) > 0 {
		body["tools"] = anthropicToolsWithCacheBreakpoint(request.Tools, request.RawTools)
	}
	if request.ToolChoice != nil && len(request.Tools) > 0 {
		toolChoice, err := anthropicToolChoice(*request.ToolChoice)
		if err != nil {
			return types.HTTPRequest{}, err
		}
		body["tool_choice"] = toolChoice
	}
	anthropicMarkLastMessageCacheBreakpoint(messages)
	payload, err := encodeJSONBody(body)
	if err != nil {
		return types.HTTPRequest{}, err
	}
	return types.HTTPRequest{
		Method: "POST",
		URL:    joinURL(provider.BaseURL, "/messages"),
		Headers: map[string]string{
			"x-api-key":         provider.Key,
			"anthropic-version": "2023-06-01",
			"Content-Type":      "application/json",
		},
		BodyKind: types.HTTPBodyJSON,
		Body:     payload,
		Timeout:  time.Duration(timeout),
	}, nil
}

func (anthropicAdapter) NewCompleteStreamParser(onEvent types.ModelStreamHandler) completeStreamParser {
	parser := &anthropicStreamParser{onEvent: onEvent, toolUses: map[int]*anthropicToolUseBuilder{}, toolOrdinals: map[int]int{}, createdAt: time.Now().UTC()}
	parser.sse = newSSEParser(parser.acceptEvent)
	return parser
}

func (p *anthropicStreamParser) Accept(data []byte) error {
	return p.sse.Accept(data)
}

func (p *anthropicStreamParser) Finish(response types.HTTPResponse) (types.ModelResponse, error) {
	if err := requireSuccess(response); err != nil {
		return types.ModelResponse{}, err
	}
	if err := p.sse.Finish(); err != nil {
		return types.ModelResponse{}, err
	}
	// 拒答与截断必须显式失败，否则上层会把它当成一次成功的空回复。
	if err := anthropicStopReasonError(p.stopReason, anthropicOutputTokens(p.usage), anthropicThinkingTokens(p.usage)); err != nil {
		return types.ModelResponse{}, err
	}
	result := types.ModelResponse{ID: p.id, Content: p.content.String(), Reasoning: p.reasoning.String(), ReasoningSource: "an", ReasoningSignature: p.reasoningSignature, ReasoningData: p.reasoningData, Usage: anthropicTokenUsage(p.usage), CacheRate: anthropicCacheRate(p.usage), ContextTokens: anthropicContextTokens(p.usage), ContextTotalTokens: anthropicContextTotalTokens(p.usage), Raw: response.Body, CreatedAt: p.createdAt}
	indexes := make([]int, 0, len(p.toolUses))
	for index := range p.toolUses {
		indexes = append(indexes, index)
	}
	sortInts(indexes)
	for _, index := range indexes {
		builder := p.toolUses[index]
		if builder == nil || strings.TrimSpace(builder.Name) == "" {
			continue
		}
		argsRaw := strings.TrimSpace(builder.PartialJSON.String())
		args := builder.Input
		argumentError := ""
		if argsRaw != "" {
			args, argumentError = toolIntentArguments(argsRaw)
		} else if args == nil {
			args = map[string]any{}
		}
		id := strings.TrimSpace(builder.ID)
		if id == "" {
			id = "tool-use-" + strconv.Itoa(index)
		}
		result.ToolIntents = append(result.ToolIntents, types.ToolIntent{ID: id, ToolName: builder.Name, Arguments: args, Raw: argsRaw, ArgumentError: argumentError, CreatedAt: result.CreatedAt})
	}
	return result, nil
}

func (p *anthropicStreamParser) acceptEvent(event sseEvent) error {
	if strings.TrimSpace(event.Data) == "" {
		return nil
	}
	var payload anthropicStreamPayload
	if err := json.Unmarshal([]byte(event.Data), &payload); err != nil {
		return providerParseFailed("failed to parse Anthropic stream event", err)
	}
	// 流内错误事件必须立刻失败：继续解析会伪造 message_delta(end_turn) 与 message_stop。
	if payload.Type == "error" || event.Event == "error" || payload.Error != nil {
		return anthropicStreamFailure(event, payload)
	}
	if p.id == "" {
		p.id = payload.Message.ID
	}
	// 用量真值分两段带回：message_start 在 message.usage，message_delta 在顶层 usage。
	// 逐项取最新真值，不丢弃上游任一字段。
	p.mergeUsage(payload.Message.Usage)
	p.mergeUsage(payload.Usage)
	// stop_reason 随 message_delta 下发，记录最后一次真值。
	if stopReason := strings.TrimSpace(payload.Delta.StopReason); stopReason != "" {
		p.stopReason = stopReason
	}
	switch payload.Type {
	case "content_block_start":
		return p.acceptContentBlockStart(payload)
	case "content_block_delta":
		return p.acceptContentBlockDelta(payload)
	}
	return nil
}

// anthropicStreamFailure 把流内错误事件转换为服务失败错误：
// 优先错误体自身的类型与消息，缺失时回退事件类型与整帧 JSON 的消息。
func anthropicStreamFailure(event sseEvent, payload anthropicStreamPayload) error {
	message, errorType := "", ""
	if payload.Error != nil {
		message = payload.Error.Message
		errorType = payload.Error.Type
	}
	if strings.TrimSpace(errorType) == "" {
		errorType = payload.Type
	}
	return providerStreamFailure(event, message, errorType)
}

// acceptContentBlockStart 处理一个内容块的起始事件。
func (p *anthropicStreamParser) acceptContentBlockStart(payload anthropicStreamPayload) error {
	switch payload.ContentBlock.Type {
	case "text":
		return p.appendText(payload.ContentBlock.Text)
	case "thinking":
		// 只接收上游实际给出的字段：thinking 块起始事件里的空 signature/data
		// 不能覆盖此前 redacted_thinking 已记录的加密载体。
		if signature := strings.TrimSpace(payload.ContentBlock.Signature); signature != "" {
			p.reasoningSignature = signature
		}
		if data := strings.TrimSpace(payload.ContentBlock.Data); data != "" {
			p.reasoningData = data
		}
		return p.appendReasoning(payload.ContentBlock.Thinking)
	case "redacted_thinking":
		return p.acceptRedactedThinking(payload.ContentBlock.Data)
	case "tool_use":
		return p.acceptToolUseStart(payload)
	default:
		return nil
	}
}

// acceptRedactedThinking 记录不可见思考载体；有数据时实时通知调用方。
func (p *anthropicStreamParser) acceptRedactedThinking(data string) error {
	p.reasoningData = strings.TrimSpace(data)
	if p.reasoningData == "" || p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventReasoningDelta, Reasoning: p.reasoning.String(), ReasoningSource: "an", ReasoningSignature: p.reasoningSignature, ReasoningData: p.reasoningData, CreatedAt: time.Now().UTC()})
}

// acceptToolUseStart 登记一次工具调用并发出起始增量事件。
// 起始块自带参数（非空）时一并编码进事件；常见的空 {} 不发参数。
func (p *anthropicStreamParser) acceptToolUseStart(payload anthropicStreamPayload) error {
	builder := p.toolUses[payload.Index]
	if builder == nil {
		builder = &anthropicToolUseBuilder{}
		p.toolUses[payload.Index] = builder
	}
	builder.ID = payload.ContentBlock.ID
	builder.Name = payload.ContentBlock.Name
	builder.Input = payload.ContentBlock.Input
	ordinal := p.toolOrdinal(payload.Index)
	if p.onEvent == nil {
		return nil
	}
	argumentsDelta := ""
	if len(payload.ContentBlock.Input) > 0 {
		encoded, err := json.Marshal(payload.ContentBlock.Input)
		if err != nil {
			return providerParseFailed("failed to encode Anthropic tool input", err)
		}
		argumentsDelta = string(encoded)
	}
	return p.onEvent(types.ModelStreamEvent{
		Type:               types.ModelStreamEventToolCallDelta,
		ToolCallIndex:      ordinal,
		ToolCallID:         payload.ContentBlock.ID,
		ToolName:           payload.ContentBlock.Name,
		ToolArgumentsDelta: argumentsDelta,
		CreatedAt:          time.Now().UTC(),
	})
}

// acceptContentBlockDelta 处理一个内容块的增量事件。
func (p *anthropicStreamParser) acceptContentBlockDelta(payload anthropicStreamPayload) error {
	switch payload.Delta.Type {
	case "text_delta":
		return p.appendText(payload.Delta.Text)
	case "thinking_delta":
		return p.appendReasoning(payload.Delta.Thinking)
	case "signature_delta":
		return p.acceptSignatureDelta(payload.Delta.Signature)
	case "input_json_delta":
		return p.acceptInputJSONDelta(payload)
	default:
		return nil
	}
}

// acceptSignatureDelta 累积思考签名并实时通知调用方。
func (p *anthropicStreamParser) acceptSignatureDelta(signature string) error {
	p.reasoningSignature += signature
	if p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventReasoningDelta, Reasoning: p.reasoning.String(), ReasoningSource: "an", ReasoningSignature: p.reasoningSignature, ReasoningData: p.reasoningData, CreatedAt: time.Now().UTC()})
}

// acceptInputJSONDelta 累积工具参数增量并实时通知调用方。
func (p *anthropicStreamParser) acceptInputJSONDelta(payload anthropicStreamPayload) error {
	builder := p.toolUses[payload.Index]
	if builder == nil {
		builder = &anthropicToolUseBuilder{}
		p.toolUses[payload.Index] = builder
	}
	builder.PartialJSON.WriteString(payload.Delta.PartialJSON)
	if p.onEvent == nil || payload.Delta.PartialJSON == "" {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{
		Type:               types.ModelStreamEventToolCallDelta,
		ToolCallIndex:      p.toolOrdinal(payload.Index),
		ToolArgumentsDelta: payload.Delta.PartialJSON,
		CreatedAt:          time.Now().UTC(),
	})
}

// toolOrdinal 取出内容块下标对应的连续工具序号；首次见到该下标时分配下一个序号。
func (p *anthropicStreamParser) toolOrdinal(index int) int {
	if ordinal, ok := p.toolOrdinals[index]; ok {
		return ordinal
	}
	ordinal := p.nextToolOrdinal
	p.nextToolOrdinal++
	p.toolOrdinals[index] = ordinal
	return ordinal
}

// mergeUsage 把一次事件带到的用量字段并入已累积的用量：只覆盖上游本次给出的项。
func (p *anthropicStreamParser) mergeUsage(payload *anthropicUsagePayload) {
	if payload == nil {
		return
	}
	if p.usage == nil {
		p.usage = &anthropicUsagePayload{}
	}
	if payload.InputTokens != nil {
		p.usage.InputTokens = payload.InputTokens
	}
	if payload.OutputTokens != nil {
		p.usage.OutputTokens = payload.OutputTokens
	}
	if payload.CacheCreationInputTokens != nil {
		p.usage.CacheCreationInputTokens = payload.CacheCreationInputTokens
	}
	if payload.CacheReadInputTokens != nil {
		p.usage.CacheReadInputTokens = payload.CacheReadInputTokens
	}
}

func (p *anthropicStreamParser) appendText(delta string) error {
	if delta == "" {
		return nil
	}
	p.content.WriteString(delta)
	if p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventContentDelta, ContentDelta: delta, Content: p.content.String(), CreatedAt: time.Now().UTC()})
}

func (p *anthropicStreamParser) appendReasoning(delta string) error {
	if delta == "" {
		return nil
	}
	p.reasoning.WriteString(delta)
	if p.onEvent == nil {
		return nil
	}
	return p.onEvent(types.ModelStreamEvent{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: delta, Reasoning: p.reasoning.String(), ReasoningSource: "an", ReasoningSignature: p.reasoningSignature, ReasoningData: p.reasoningData, CreatedAt: time.Now().UTC()})
}

func (anthropicAdapter) ParseCompleteResponse(response types.HTTPResponse) (types.ModelResponse, error) {
	if err := requireSuccess(response); err != nil {
		return types.ModelResponse{}, err
	}
	var payload anthropicCompleteResponse
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return types.ModelResponse{}, providerParseFailed("failed to parse Anthropic completion", err)
	}
	// 拒答与截断必须显式失败，否则上层会把它当成一次成功的空回复。
	if err := anthropicStopReasonError(payload.StopReason, anthropicOutputTokens(payload.Usage), anthropicThinkingTokens(payload.Usage)); err != nil {
		return types.ModelResponse{}, err
	}
	createdAt := time.Now().UTC()
	result := types.ModelResponse{ID: payload.ID, Usage: anthropicTokenUsage(payload.Usage), CacheRate: anthropicCacheRate(payload.Usage), ContextTokens: anthropicContextTokens(payload.Usage), ContextTotalTokens: anthropicContextTotalTokens(payload.Usage), Raw: response.Body, CreatedAt: createdAt}
	for _, item := range payload.Content {
		switch item.Type {
		case "text":
			if result.Content == "" {
				result.Content = item.Text
			} else {
				result.Content += "\n" + item.Text
			}
		case "thinking":
			if item.Thinking == "" && item.Signature == "" && item.Data == "" {
				continue
			}
			if result.Reasoning == "" {
				result.Reasoning = item.Thinking
			} else {
				result.Reasoning += item.Thinking
			}
			// 只接收上游实际给出的字段：thinking 块里的空 signature/data
			// 不能覆盖此前 redacted_thinking 已记录的加密载体。
			if signature := strings.TrimSpace(item.Signature); signature != "" {
				result.ReasoningSignature = signature
			}
			if data := strings.TrimSpace(item.Data); data != "" {
				result.ReasoningData = data
			}
		case "redacted_thinking":
			result.ReasoningData = strings.TrimSpace(item.Data)
			result.ReasoningSource = "an"
		case "tool_use":
			result.ToolIntents = append(result.ToolIntents, types.ToolIntent{ID: item.ID, ToolName: item.Name, Arguments: item.Input, CreatedAt: createdAt})
		}
	}
	if strings.TrimSpace(result.Reasoning) != "" || strings.TrimSpace(result.ReasoningSignature) != "" || strings.TrimSpace(result.ReasoningData) != "" {
		result.ReasoningSource = "an"
	}
	return result, nil
}

func anthropicMessages(messages []types.PromptMessage) ([]map[string]any, string, error) {
	converted := make([]map[string]any, 0, len(messages))
	systemText := ""
	for _, message := range messages {
		switch message.Role {
		case "system":
			if systemText == "" {
				systemText = message.Content
			} else {
				systemText += "\n\n" + message.Content
			}
		case "user", "assistant":
			toolParts := promptToolParts(message)
			if message.Role == "assistant" && len(toolParts) > 0 {
				if err := requireToolResults(toolParts); err != nil {
					return nil, "", err
				}
				content, err := anthropicAssistantToolContent(message, toolParts)
				if err != nil {
					return nil, "", err
				}
				converted = append(converted, map[string]any{"role": "assistant", "content": appendAnthropicReasoningContent(content, message)})
				resultBlocks, err := anthropicToolResultBlocks(toolParts, message.ToolImages)
				if err != nil {
					return nil, "", err
				}
				if len(resultBlocks) > 0 {
					converted = append(converted, map[string]any{"role": "user", "content": resultBlocks})
				}
				continue
			}
			content, err := anthropicMessageContent(message)
			if err != nil {
				return nil, "", err
			}
			if message.Role == "assistant" {
				content = appendAnthropicReasoningContent(content, message)
			}
			converted = append(converted, map[string]any{"role": message.Role, "content": content})
		default:
			return nil, "", providerInvalid("Anthropic messages only support system, user, and assistant roles", nil)
		}
	}
	return converted, systemText, nil
}

// appendAnthropicReasoningContent 把 Anthropic 自己的思维链回传为 thinking 块。
// 明文与签名必须同源：两者都只取 source 为 "an" 的片段，别家的思考一概不搬，
// 否则 Claude 会把别家的思路当成自己的，且明文与签名互相对不上。
// 该消息没有任何 "an" 来源的思维链记录时直接返回原 content，不伪造 thinking 块。
// 只有加密数据而没有明文与签名时，它是 redacted_thinking 载体，按原形态回传。
func appendAnthropicReasoningContent(content any, message types.PromptMessage) any {
	thinkingText := promptReasoningTextForSource(message, "an")
	carrierPart, hasCarrier := firstPromptReasoningPartForSource(message, "an")
	if thinkingText == "" && !hasCarrier {
		return content
	}
	signature := strings.TrimSpace(carrierPart.Signature)
	data := strings.TrimSpace(carrierPart.Data)
	var block map[string]any
	if thinkingText == "" && signature == "" && data != "" {
		block = map[string]any{"type": "redacted_thinking", "data": data}
	} else {
		block = map[string]any{"type": "thinking", "thinking": thinkingText}
		if signature != "" {
			block["signature"] = signature
		}
		if data != "" {
			block["data"] = data
		}
	}
	blocks, ok := content.([]map[string]any)
	if ok {
		return append([]map[string]any{block}, blocks...)
	}
	// content is a plain string (正文为空时返回 "")
	// 当正文为空时，thinking 块作为唯一内容块，不额外加 text 块
	if strings.TrimSpace(message.Content) == "" {
		return []map[string]any{block}
	}
	return []map[string]any{block, map[string]any{"type": "text", "text": message.Content}}
}

func anthropicAssistantToolContent(message types.PromptMessage, toolParts []types.MessagePart) ([]map[string]any, error) {
	content := []map[string]any{}
	if strings.TrimSpace(message.Content) != "" {
		content = append(content, map[string]any{"type": "text", "text": message.Content})
	}
	for _, part := range toolParts {
		content = append(content, map[string]any{"type": "tool_use", "id": part.CallID, "name": part.ToolName, "input": part.Input})
	}
	if len(content) == 0 {
		return nil, providerInvalid("assistant tool message has no content", nil)
	}
	return content, nil
}

// anthropicToolResultBlocks 组装工具结果块：结果文本 + 该次调用的产物图片
// （锚点文字块 + 图片块），图片直接并进 tool_result，协议原生支持。
func anthropicToolResultBlocks(toolParts []types.MessagePart, toolImages []types.PromptToolImage) ([]map[string]any, error) {
	blocks := []map[string]any{}
	for _, part := range toolParts {
		if part.Result == nil {
			continue
		}
		content := []map[string]any{{"type": "text", "text": toolResultText(part)}}
		for _, image := range toolImages {
			if strings.TrimSpace(image.CallID) != strings.TrimSpace(part.CallID) {
				continue
			}
			content = append(content, map[string]any{"type": "text", "text": toolImageAnchorText(part.ToolName, image.CallID, image.AttachmentID)})
			if placeholder := strings.TrimSpace(image.Placeholder); placeholder != "" {
				content = append(content, map[string]any{"type": "text", "text": placeholder})
				continue
			}
			parsed, err := parsePromptImageDataURL(image.DataURL)
			if err != nil {
				return nil, err
			}
			content = append(content, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": parsed.MediaType, "data": parsed.Base64}})
		}
		block := map[string]any{"type": "tool_result", "tool_use_id": part.CallID, "content": content}
		if part.Result.Status != types.ToolStatusSuccess {
			block["is_error"] = true
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}
func anthropicMessageContent(message types.PromptMessage) (any, error) {
	if len(message.Images) == 0 {
		return message.Content, nil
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
		parsed, err := parsePromptImageDataURL(image.DataURL)
		if err != nil {
			return nil, err
		}
		parts = append(parts, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": parsed.MediaType, "data": parsed.Base64}})
	}
	if len(parts) == 0 {
		return message.Content, nil
	}
	return parts, nil
}

func anthropicTools(tools []types.ToolDefinition, raw bool) []map[string]any {
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		converted = append(converted, map[string]any{
			"name":         tool.Name,
			"description":  modelToolDescriptionForRequest(tool, raw),
			"input_schema": toolSchemaForRequest(tool.InputSchema, raw),
		})
	}
	return converted
}

// anthropicToolChoice 把跨协议的工具选择约束落成 Anthropic 的 tool_choice 形态。
// tool 必须点名一个工具。
func anthropicToolChoice(choice types.ModelToolChoice) (map[string]any, error) {
	switch strings.TrimSpace(choice.Mode) {
	case types.ModelToolChoiceAuto:
		return map[string]any{"type": "auto"}, nil
	case types.ModelToolChoiceNone:
		return map[string]any{"type": "none"}, nil
	case types.ModelToolChoiceAny:
		return map[string]any{"type": "any"}, nil
	case types.ModelToolChoiceTool:
		name := strings.TrimSpace(choice.ToolName)
		if name == "" {
			return nil, providerInvalid("tool choice tool name is required", nil)
		}
		return map[string]any{"type": "tool", "name": name}, nil
	default:
		return nil, providerInvalid("tool choice mode is invalid", nil)
	}
}
