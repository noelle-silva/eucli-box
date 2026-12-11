package apirelay

import (
	"encoding/json"
	"fmt"
	"strings"

	"eucli-box/pkg/types"
)

// anthropicIncomingRequest 是 Anthropic Messages 端点的入站请求体。
// 只声明本端点真正消费的字段；metadata、service_tier 等客户端扩展字段
// 由 encoding/json 默认忽略，保持宽容读取、严格校验核心字段。
type anthropicIncomingRequest struct {
	Model         string                         `json:"model"`
	MaxTokens     int                            `json:"max_tokens"`
	System        json.RawMessage                `json:"system"`
	Messages      []anthropicIncomingMessage     `json:"messages"`
	Tools         []anthropicIncomingTool        `json:"tools"`
	ToolChoice    *anthropicIncomingToolChoice   `json:"tool_choice"`
	Thinking      *anthropicIncomingThinking     `json:"thinking"`
	OutputConfig  *anthropicIncomingOutputConfig `json:"output_config"`
	Temperature   *float64                       `json:"temperature"`
	TopP          *float64                       `json:"top_p"`
	StopSequences []string                       `json:"stop_sequences"`
	Stream        bool                           `json:"stream"`
}

type anthropicIncomingMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// anthropicIncomingBlock 涵盖 Anthropic 的全部内容块形态。
// 按 type 取用对应字段，其余字段天然为空。
type anthropicIncomingBlock struct {
	Type      string                        `json:"type"`
	Text      string                        `json:"text"`
	Source    *anthropicIncomingImageSource `json:"source"`
	Thinking  string                        `json:"thinking"`
	Signature string                        `json:"signature"`
	Data      string                        `json:"data"`
	ID        string                        `json:"id"`
	Name      string                        `json:"name"`
	Input     map[string]any                `json:"input"`
	ToolUseID string                        `json:"tool_use_id"`
	IsError   bool                          `json:"is_error"`
	Content   json.RawMessage               `json:"content"`
}

type anthropicIncomingImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicIncomingTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicIncomingToolChoice struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type anthropicIncomingThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

type anthropicIncomingOutputConfig struct {
	Effort string `json:"effort"`
}

// anthropicSupportedImageMediaTypes 是 Anthropic 图片块允许的媒体类型。
var anthropicSupportedImageMediaTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/jpg":  true,
	"image/webp": true,
	"image/gif":  true,
}

// convertAnthropicRequest 把入站 Anthropic 请求转换为内核统一的模型请求。
func convertAnthropicRequest(request anthropicIncomingRequest) (types.ModelRequest, error) {
	if strings.TrimSpace(request.Model) == "" {
		return types.ModelRequest{}, newRelayInvalidError("model is required", "", "missing_model")
	}
	if request.MaxTokens <= 0 {
		return types.ModelRequest{}, newRelayInvalidError("max_tokens must be greater than 0", "", "")
	}
	if len(request.Messages) == 0 {
		return types.ModelRequest{}, newRelayInvalidError("messages must not be empty", "", "")
	}
	modelRequest := types.ModelRequest{
		Temperature: request.Temperature,
		TopP:        request.TopP,
		Stop:        request.StopSequences,
		Stream:      request.Stream,
	}
	maxTokens := request.MaxTokens
	modelRequest.MaxTokens = &maxTokens

	systemText, err := convertAnthropicSystem(request.System)
	if err != nil {
		return types.ModelRequest{}, err
	}
	messages, err := convertAnthropicMessages(request.Messages)
	if err != nil {
		return types.ModelRequest{}, err
	}
	if systemText != "" {
		messages = append([]types.PromptMessage{{Role: "system", Content: systemText}}, messages...)
	}
	modelRequest.Messages = messages

	tools, err := convertAnthropicTools(request.Tools)
	if err != nil {
		return types.ModelRequest{}, err
	}
	if len(tools) > 0 {
		modelRequest.Tools = tools
		modelRequest.RawTools = true
	}
	toolChoice, err := convertAnthropicToolChoice(request.ToolChoice)
	if err != nil {
		return types.ModelRequest{}, err
	}
	modelRequest.ToolChoice = toolChoice
	if err := applyAnthropicReasoning(&modelRequest, request.Thinking, request.OutputConfig); err != nil {
		return types.ModelRequest{}, err
	}
	return modelRequest, nil
}

// convertAnthropicSystem 解析 system 字段：支持字符串与 text 块数组。
// 数组中的非 text 块是非法输入；解析结果为空时不生成 system 消息。
func convertAnthropicSystem(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", newRelayInvalidError("system must be a string or an array of text blocks", "", "")
		}
		return text, nil
	}
	var blocks []anthropicIncomingBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", newRelayInvalidError("system must be a string or an array of text blocks", "", "")
	}
	var builder strings.Builder
	for _, block := range blocks {
		if block.Type != "text" {
			return "", newRelayInvalidError("system only supports text blocks", "", "")
		}
		builder.WriteString(block.Text)
	}
	return builder.String(), nil
}

// convertAnthropicMessages 按角色把消息逐条转换为统一提示词消息。
func convertAnthropicMessages(incoming []anthropicIncomingMessage) ([]types.PromptMessage, error) {
	converted := make([]types.PromptMessage, 0, len(incoming))
	for _, message := range incoming {
		switch message.Role {
		case "user":
			if err := appendAnthropicUserMessage(&converted, message.Content); err != nil {
				return nil, err
			}
		case "assistant":
			assistant, err := convertAnthropicAssistantMessage(message.Content)
			if err != nil {
				return nil, err
			}
			converted = append(converted, assistant)
		default:
			return nil, newRelayInvalidError("message role must be user or assistant", "", "")
		}
	}
	if err := validateAnthropicToolResults(converted); err != nil {
		return nil, err
	}
	return converted, nil
}

// parseAnthropicContentBlocks 解析消息 content：支持 JSON 字符串与内容块数组。
func parseAnthropicContentBlocks(raw json.RawMessage) ([]anthropicIncomingBlock, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, newRelayInvalidError("content must be a string or an array of content blocks", "", "")
		}
		return []anthropicIncomingBlock{{Type: "text", Text: text}}, nil
	}
	var blocks []anthropicIncomingBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, newRelayInvalidError("content must be a string or an array of content blocks", "", "")
	}
	return blocks, nil
}

// convertAnthropicAssistantMessage 转换一条 assistant 消息：
// 明文累加到正文，图片进入消息图片，思考与工具调用进入消息部件。
func convertAnthropicAssistantMessage(raw json.RawMessage) (types.PromptMessage, error) {
	blocks, err := parseAnthropicContentBlocks(raw)
	if err != nil {
		return types.PromptMessage{}, err
	}
	message := types.PromptMessage{Role: "assistant"}
	var text strings.Builder
	for _, block := range blocks {
		if err := appendAnthropicAssistantBlock(&message, &text, block); err != nil {
			return types.PromptMessage{}, err
		}
	}
	message.Content = text.String()
	return message, nil
}

func appendAnthropicAssistantBlock(message *types.PromptMessage, text *strings.Builder, block anthropicIncomingBlock) error {
	switch block.Type {
	case "text":
		text.WriteString(block.Text)
	case "image":
		image, err := convertAnthropicImage(block)
		if err != nil {
			return err
		}
		message.Images = append(message.Images, image)
	case "thinking":
		message.Parts = append(message.Parts, types.MessagePart{
			Type:      "reasoning",
			Source:    "an",
			Text:      block.Thinking,
			Signature: block.Signature,
		})
	case "redacted_thinking":
		message.Parts = append(message.Parts, types.MessagePart{
			Type:   "reasoning",
			Source: "an",
			Data:   block.Data,
		})
	case "tool_use":
		part, err := convertAnthropicToolUse(block)
		if err != nil {
			return err
		}
		message.Parts = append(message.Parts, part)
	case "tool_result":
		return newRelayInvalidError("tool_result is only allowed in user messages", "", "")
	default:
		return newRelayInvalidError("unsupported content block type: "+block.Type, "", "")
	}
	return nil
}

// convertAnthropicToolUse 转换一次工具调用：id 与 name 必填，参数缺省为空对象。
func convertAnthropicToolUse(block anthropicIncomingBlock) (types.MessagePart, error) {
	id := strings.TrimSpace(block.ID)
	name := strings.TrimSpace(block.Name)
	if id == "" || name == "" {
		return types.MessagePart{}, newRelayInvalidError("tool_use requires id and name", "", "")
	}
	input := block.Input
	if input == nil {
		input = map[string]any{}
	}
	return types.MessagePart{Type: "tool", CallID: block.ID, ToolName: block.Name, Input: input}, nil
}

// appendAnthropicUserMessage 转换一条 user 消息：
// tool_result 块先配对回前序 assistant 消息，剩余的普通 text/image 块
// 再作为一条紧随其后的 user 消息追加，保持混合消息的语义顺序。
func appendAnthropicUserMessage(converted *[]types.PromptMessage, raw json.RawMessage) error {
	blocks, err := parseAnthropicContentBlocks(raw)
	if err != nil {
		return err
	}
	followUp := types.PromptMessage{Role: "user"}
	var text strings.Builder
	hasFollowUp := false
	for _, block := range blocks {
		switch block.Type {
		case "tool_result":
			if err := attachAnthropicToolResult(*converted, block); err != nil {
				return err
			}
		case "text":
			text.WriteString(block.Text)
			hasFollowUp = true
		case "image":
			image, err := convertAnthropicImage(block)
			if err != nil {
				return err
			}
			followUp.Images = append(followUp.Images, image)
			hasFollowUp = true
		case "thinking", "redacted_thinking", "tool_use":
			return newRelayInvalidError(block.Type+" is only allowed in assistant messages", "", "")
		default:
			return newRelayInvalidError("unsupported content block type: "+block.Type, "", "")
		}
	}
	if !hasFollowUp {
		return nil
	}
	followUp.Content = text.String()
	*converted = append(*converted, followUp)
	return nil
}

// attachAnthropicToolResult 把一条工具结果挂到前序 assistant 消息中
// 对应 CallID 的工具部件上；找不到配对时视为非法请求。
func attachAnthropicToolResult(converted []types.PromptMessage, block anthropicIncomingBlock) error {
	toolUseID := strings.TrimSpace(block.ToolUseID)
	if toolUseID == "" {
		return newRelayInvalidError("tool_result requires tool_use_id", "", "")
	}
	if len(converted) == 0 {
		return newRelayInvalidError("tool_result does not match any preceding assistant tool_use", "", "")
	}
	last := &converted[len(converted)-1]
	if last.Role != "assistant" {
		return newRelayInvalidError("tool_result does not match any preceding assistant tool_use", "", "")
	}
	partIndex := anthropicToolPartIndex(*last, toolUseID)
	if partIndex < 0 {
		return newRelayInvalidError("tool_result does not match any preceding assistant tool_use", "", "")
	}
	content, images, err := convertAnthropicToolResultContent(block.Content, toolUseID)
	if err != nil {
		return err
	}
	last.ToolImages = append(last.ToolImages, images...)
	status := types.ToolStatusSuccess
	if block.IsError {
		status = types.ToolStatusFailed
	}
	last.Parts[partIndex].Result = &types.ToolPartResult{
		ActionID:   toolUseID,
		ToolName:   last.Parts[partIndex].ToolName,
		Status:     status,
		Content:    content,
		RawContent: true,
	}
	return nil
}

func anthropicToolPartIndex(message types.PromptMessage, callID string) int {
	for index, part := range message.Parts {
		if part.Type == "tool" && strings.TrimSpace(part.CallID) == callID {
			return index
		}
	}
	return -1
}

// convertAnthropicToolResultContent 解析工具结果内容：
// 字符串原样保留；块数组提取文本，base64 图片转为工具产物图片。
func convertAnthropicToolResultContent(raw json.RawMessage, toolUseID string) (string, []types.PromptToolImage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", nil, nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", nil, newRelayInvalidError("tool_result content must be a string or an array of blocks", "", "")
		}
		return text, nil, nil
	}
	var blocks []anthropicIncomingBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", nil, newRelayInvalidError("tool_result content must be a string or an array of blocks", "", "")
	}
	var text strings.Builder
	images := make([]types.PromptToolImage, 0, len(blocks))
	for index, block := range blocks {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "image":
			image, err := convertAnthropicImage(block)
			if err != nil {
				return "", nil, err
			}
			images = append(images, types.PromptToolImage{
				CallID:       toolUseID,
				AttachmentID: fmt.Sprintf("img-%d", index),
				DataURL:      image.DataURL,
			})
		default:
			return "", nil, newRelayInvalidError("tool_result content only supports text and image blocks", "", "")
		}
	}
	return text.String(), images, nil
}

// convertAnthropicImage 把 base64 图片块转为统一提示词图片。
func convertAnthropicImage(block anthropicIncomingBlock) (types.PromptImage, error) {
	if block.Source == nil {
		return types.PromptImage{}, newRelayInvalidError("image block requires source", "", "")
	}
	if block.Source.Type != "base64" {
		return types.PromptImage{}, newRelayInvalidError("image source type must be base64", "", "")
	}
	mediaType := strings.TrimSpace(block.Source.MediaType)
	if !anthropicSupportedImageMediaTypes[mediaType] {
		return types.PromptImage{}, newRelayInvalidError("unsupported image media type: "+mediaType, "", "")
	}
	data := strings.TrimSpace(block.Source.Data)
	if data == "" {
		return types.PromptImage{}, newRelayInvalidError("image data is required", "", "")
	}
	return types.PromptImage{DataURL: "data:" + mediaType + ";base64," + data}, nil
}

// validateAnthropicToolResults 要求每个 assistant 工具调用都收到对应结果。
func validateAnthropicToolResults(messages []types.PromptMessage) error {
	for _, message := range messages {
		if message.Role != "assistant" {
			continue
		}
		for _, part := range message.Parts {
			if part.Type == "tool" && part.Result == nil {
				return newRelayInvalidError("assistant tool_use missing corresponding tool_result", "", "")
			}
		}
	}
	return nil
}

// convertAnthropicTools 把入站工具定义转为统一工具定义，名称必填。
func convertAnthropicTools(incoming []anthropicIncomingTool) ([]types.ToolDefinition, error) {
	tools := make([]types.ToolDefinition, 0, len(incoming))
	for _, tool := range incoming {
		if strings.TrimSpace(tool.Name) == "" {
			return nil, newRelayInvalidError("tool name is required", "", "")
		}
		tools = append(tools, types.ToolDefinition{
			ID:          tool.Name,
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
		})
	}
	return tools, nil
}

// convertAnthropicToolChoice 把 Anthropic 工具选择约束转为统一形态。
func convertAnthropicToolChoice(choice *anthropicIncomingToolChoice) (*types.ModelToolChoice, error) {
	if choice == nil {
		return nil, nil
	}
	switch strings.TrimSpace(choice.Type) {
	case types.ModelToolChoiceAuto:
		return &types.ModelToolChoice{Mode: types.ModelToolChoiceAuto}, nil
	case types.ModelToolChoiceNone:
		return &types.ModelToolChoice{Mode: types.ModelToolChoiceNone}, nil
	case types.ModelToolChoiceAny:
		return &types.ModelToolChoice{Mode: types.ModelToolChoiceAny}, nil
	case types.ModelToolChoiceTool:
		if strings.TrimSpace(choice.Name) == "" {
			return nil, newRelayInvalidError("tool_choice name is required", "", "")
		}
		return &types.ModelToolChoice{Mode: types.ModelToolChoiceTool, ToolName: choice.Name}, nil
	default:
		return nil, newRelayInvalidError("tool_choice type is invalid", "", "")
	}
}

// applyAnthropicReasoning 把 thinking 与 output_config 落成统一推理参数。
//
//   - disabled：显式关闭推理；
//   - adaptive：新一代形态，程度由 output_config.effort 表达，缺省取服务端默认档位；
//   - enabled：老一代形态，按 budget_tokens 分档映射；
//   - 未提供 thinking 但给出 effort 时，按 effort 单独生效。
func applyAnthropicReasoning(modelRequest *types.ModelRequest, thinking *anthropicIncomingThinking, outputConfig *anthropicIncomingOutputConfig) error {
	effort := ""
	if outputConfig != nil {
		effort = strings.TrimSpace(outputConfig.Effort)
	}
	if thinking == nil {
		if effort == "" {
			return nil
		}
		return setAnthropicReasoningEffort(modelRequest, effort)
	}
	switch thinking.Type {
	case "disabled":
		modelRequest.DisableReasoning = true
		modelRequest.ReasoningEffort = ""
		return nil
	case "adaptive":
		if effort != "" {
			return setAnthropicReasoningEffort(modelRequest, effort)
		}
		modelRequest.ReasoningEffort = types.DefaultReasoningEffort
		return nil
	case "enabled":
		if thinking.BudgetTokens <= 0 {
			return newRelayInvalidError("thinking budget_tokens must be greater than 0", "", "")
		}
		modelRequest.ReasoningEffort = anthropicBudgetReasoningEffort(thinking.BudgetTokens)
		return nil
	default:
		return newRelayInvalidError("thinking type is invalid", "", "")
	}
}

func setAnthropicReasoningEffort(modelRequest *types.ModelRequest, effort string) error {
	canonical := types.CanonicalReasoningEffort(types.ReasoningEffort(effort))
	if canonical == "" {
		return newRelayInvalidError("reasoning effort is invalid", "", "")
	}
	modelRequest.ReasoningEffort = canonical
	return nil
}

// anthropicBudgetReasoningEffort 按与 anthropic_thinking.go 对齐的预算分档
// 把 budget_tokens 映射为统一思考档位。
func anthropicBudgetReasoningEffort(budget int) types.ReasoningEffort {
	switch {
	case budget <= 1536:
		return types.ReasoningEffortLow
	case budget <= 2048:
		return types.ReasoningEffortMedium
	case budget <= 3072:
		return types.ReasoningEffortHigh
	case budget <= 4096:
		return types.ReasoningEffortXHigh
	default:
		return types.ReasoningEffortMax
	}
}
