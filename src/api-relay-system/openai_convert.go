package apirelay

import (
	"bytes"
	"encoding/json"
	"strings"

	"eucli-box/pkg/types"
)

// openAIIncomingRequest 是 OpenAI Chat Completions 的入站请求体。
// 不启用 DisallowUnknownFields：第三方客户端常携带 user / 惩罚系数 /
// store 等可选扩展字段，转换只读取自己认识的字段并宽容忽略其余字段。
type openAIIncomingRequest struct {
	Model               string                       `json:"model"`
	Messages            []openAIIncomingMessage      `json:"messages"`
	Tools               []openAIIncomingTool         `json:"tools"`
	ToolChoice          json.RawMessage              `json:"tool_choice"`
	Temperature         *float64                     `json:"temperature"`
	TopP                *float64                     `json:"top_p"`
	MaxTokens           *int                         `json:"max_tokens"`
	MaxCompletionTokens *int                         `json:"max_completion_tokens"`
	Stop                json.RawMessage              `json:"stop"`
	ReasoningEffort     string                       `json:"reasoning_effort"`
	Stream              bool                         `json:"stream"`
	StreamOptions       *openAIIncomingStreamOptions `json:"stream_options"`
}

type openAIIncomingStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIIncomingMessage struct {
	Role             string                   `json:"role"`
	Content          json.RawMessage          `json:"content"`
	ReasoningContent string                   `json:"reasoning_content"`
	Reasoning        json.RawMessage          `json:"reasoning"`
	ToolCalls        []openAIIncomingToolCall `json:"tool_calls"`
	ToolCallID       string                   `json:"tool_call_id"`
}

type openAIIncomingToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAIIncomingTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type openAIContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	ImageURL json.RawMessage `json:"image_url"`
}

const openAIImageURLUnsupportedMessage = "only base64 image data URLs are supported"

// openAIReasoningSource 是 OpenAI 协议思维链在统一片段模型中的来源标记，
// 与 model-provider-system 的 "op" 隔离约定完全一致。
const openAIReasoningSource = "op"

// convertOpenAIRequest 把已解码的 OpenAI 请求转换为统一模型请求。
// 坐标与流式开关由调用方在解析暴露模型后补齐。
func convertOpenAIRequest(incoming openAIIncomingRequest) (types.ModelRequest, error) {
	if strings.TrimSpace(incoming.Model) == "" {
		return types.ModelRequest{}, openAIInvalid("model is required")
	}
	if len(incoming.Messages) == 0 {
		return types.ModelRequest{}, openAIInvalid("messages are required")
	}
	messages, err := convertOpenAIMessages(incoming.Messages)
	if err != nil {
		return types.ModelRequest{}, err
	}
	tools, err := convertOpenAITools(incoming.Tools)
	if err != nil {
		return types.ModelRequest{}, err
	}
	toolChoice, err := convertOpenAIToolChoice(incoming.ToolChoice)
	if err != nil {
		return types.ModelRequest{}, err
	}
	request := types.ModelRequest{
		Messages:   messages,
		Tools:      tools,
		ToolChoice: toolChoice,
		RawTools:   true,
	}
	if err := applyOpenAIGeneration(&request, incoming); err != nil {
		return types.ModelRequest{}, err
	}
	return request, nil
}

// convertOpenAIMessages 逐条转换消息。role 为 tool 的消息不是独立提示词，
// 而是把结果回填到紧邻的前序 assistant 工具部件上。
func convertOpenAIMessages(incoming []openAIIncomingMessage) ([]types.PromptMessage, error) {
	messages := make([]types.PromptMessage, 0, len(incoming))
	for _, item := range incoming {
		switch role := strings.TrimSpace(item.Role); role {
		case "system", "developer":
			message, err := convertOpenAITextMessage("system", item.Content)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
		case "user":
			message, err := convertOpenAITextMessage("user", item.Content)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
		case "assistant":
			message, err := convertOpenAIAssistantMessage(item)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
		case "tool":
			if err := attachOpenAIToolResult(messages, item); err != nil {
				return nil, err
			}
		default:
			return nil, openAIInvalid("unsupported message role: " + role)
		}
	}
	if err := requireOpenAIToolResults(messages); err != nil {
		return nil, err
	}
	return messages, nil
}

func convertOpenAITextMessage(role string, content json.RawMessage) (types.PromptMessage, error) {
	text, images, err := parseOpenAIMessageContent(content)
	if err != nil {
		return types.PromptMessage{}, err
	}
	return types.PromptMessage{Role: role, Content: text, Images: images}, nil
}

func convertOpenAIAssistantMessage(item openAIIncomingMessage) (types.PromptMessage, error) {
	text, images, err := parseOpenAIMessageContent(item.Content)
	if err != nil {
		return types.PromptMessage{}, err
	}
	parts := make([]types.MessagePart, 0, 1+len(item.ToolCalls))
	if reasoning, ok := openAIReasoningPart(item); ok {
		parts = append(parts, reasoning)
	}
	toolParts, err := convertOpenAIToolCalls(item.ToolCalls)
	if err != nil {
		return types.PromptMessage{}, err
	}
	parts = append(parts, toolParts...)
	return types.PromptMessage{Role: "assistant", Content: text, Images: images, Parts: parts}, nil
}

// parseOpenAIMessageContent 解析 content：null、字符串或内容块数组。
// 文本块按出现顺序直接拼接；图片块只接受 base64 data URL。
func parseOpenAIMessageContent(raw json.RawMessage) (string, []types.PromptImage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil, nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", nil, openAIInvalid("message content is invalid")
		}
		return text, nil, nil
	}
	if trimmed[0] != '[' {
		return "", nil, openAIInvalid("message content must be a string, null, or an array of content blocks")
	}
	var blocks []openAIContentBlock
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return "", nil, openAIInvalid("message content blocks are invalid")
	}
	var text strings.Builder
	var images []types.PromptImage
	for _, block := range blocks {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "image_url":
			url, err := parseOpenAIImageURL(block.ImageURL)
			if err != nil {
				return "", nil, err
			}
			images = append(images, types.PromptImage{DataURL: url})
		default:
			return "", nil, openAIInvalid("unsupported message content block type: " + block.Type)
		}
	}
	return text.String(), images, nil
}

// parseOpenAIImageURL 兼容字符串简写与 {"url": "..."} 对象两种写法。
func parseOpenAIImageURL(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	url := ""
	switch {
	case len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")):
	case trimmed[0] == '"':
		if err := json.Unmarshal(trimmed, &url); err != nil {
			return "", openAIInvalid("image_url must be a string or an object with url")
		}
	case trimmed[0] == '{':
		var payload struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			return "", openAIInvalid("image_url must be a string or an object with url")
		}
		url = payload.URL
	default:
		return "", openAIInvalid("image_url must be a string or an object with url")
	}
	if !isOpenAIBase64ImageDataURL(url) {
		return "", openAIInvalid(openAIImageURLUnsupportedMessage)
	}
	return url, nil
}

// isOpenAIBase64ImageDataURL 校验 base64 data URL 形态与受支持的图片媒体类型。
func isOpenAIBase64ImageDataURL(url string) bool {
	if !strings.HasPrefix(url, "data:image/") {
		return false
	}
	separator := strings.Index(url, ";base64,")
	if separator < 0 {
		return false
	}
	switch url[len("data:"):separator] {
	case "image/png", "image/jpeg", "image/jpg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// openAIReasoningPart 把历史思维链收拢为单个 "op" 来源片段：
// reasoning_content 提供明文，reasoning 提供字符串明文或 encrypted_content 加密体。
func openAIReasoningPart(item openAIIncomingMessage) (types.MessagePart, bool) {
	text := item.ReasoningContent
	data := ""
	raw := bytes.TrimSpace(item.Reasoning)
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
	case raw[0] == '"':
		var value string
		if err := json.Unmarshal(raw, &value); err == nil && strings.TrimSpace(text) == "" {
			text = value
		}
	default:
		var payload struct {
			EncryptedContent string `json:"encrypted_content"`
		}
		if err := json.Unmarshal(raw, &payload); err == nil {
			data = strings.TrimSpace(payload.EncryptedContent)
		}
	}
	if strings.TrimSpace(text) == "" && data == "" {
		return types.MessagePart{}, false
	}
	return types.MessagePart{Type: "reasoning", Source: openAIReasoningSource, Text: text, Data: data}, true
}

func convertOpenAIToolCalls(calls []openAIIncomingToolCall) ([]types.MessagePart, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	parts := make([]types.MessagePart, 0, len(calls))
	for _, call := range calls {
		id := strings.TrimSpace(call.ID)
		name := strings.TrimSpace(call.Function.Name)
		if id == "" || name == "" {
			return nil, openAIInvalid("tool_calls require id and function.name")
		}
		arguments, err := parseOpenAIToolArguments(call.Function.Arguments)
		if err != nil {
			return nil, err
		}
		parts = append(parts, types.MessagePart{
			Type:     "tool",
			CallID:   id,
			ToolName: name,
			Input:    arguments,
			Raw:      call.Function.Arguments,
		})
	}
	return parts, nil
}

func parseOpenAIToolArguments(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}, nil
	}
	arguments := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &arguments); err != nil {
		return nil, openAIInvalid("tool_calls function.arguments must be a JSON object")
	}
	if arguments == nil {
		arguments = map[string]any{}
	}
	return arguments, nil
}

// attachOpenAIToolResult 把 tool 消息的结果回填到紧邻前序 assistant 消息中
// 尚未匹配的对应工具部件；多个并行 tool_call 按 tool_call_id 逐一配对。
func attachOpenAIToolResult(messages []types.PromptMessage, item openAIIncomingMessage) error {
	callID := strings.TrimSpace(item.ToolCallID)
	if callID == "" {
		return openAIInvalid("tool message requires tool_call_id")
	}
	if len(messages) == 0 {
		return openAIToolCallMismatch()
	}
	last := &messages[len(messages)-1]
	if last.Role != "assistant" {
		return openAIToolCallMismatch()
	}
	resultText, _, err := parseOpenAIMessageContent(item.Content)
	if err != nil {
		return err
	}
	for index := range last.Parts {
		part := &last.Parts[index]
		if part.Type != "tool" || part.CallID != callID || part.Result != nil {
			continue
		}
		part.Result = &types.ToolPartResult{
			ActionID:   callID,
			ToolName:   part.ToolName,
			Status:     types.ToolStatusSuccess,
			Content:    resultText,
			RawContent: true,
		}
		return nil
	}
	return openAIToolCallMismatch()
}

func openAIToolCallMismatch() error {
	return openAIInvalid("tool message does not match any preceding assistant tool_call")
}

// requireOpenAIToolResults 保证每条 assistant 工具调用都有对应结果消息，
// 否则统一模型层会拒绝这段不完整的历史。
func requireOpenAIToolResults(messages []types.PromptMessage) error {
	for _, message := range messages {
		if message.Role != "assistant" {
			continue
		}
		for _, part := range message.Parts {
			if part.Type == "tool" && part.Result == nil {
				return openAIInvalid("assistant tool_calls missing corresponding tool result message")
			}
		}
	}
	return nil
}

func convertOpenAITools(tools []openAIIncomingTool) ([]types.ToolDefinition, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	definitions := make([]types.ToolDefinition, 0, len(tools))
	for _, tool := range tools {
		kind := strings.TrimSpace(tool.Type)
		if kind != "" && kind != "function" {
			return nil, openAIInvalid("unsupported tool type: " + kind)
		}
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			return nil, openAIInvalid("tools require function.name")
		}
		definitions = append(definitions, types.ToolDefinition{
			ID:          name,
			Name:        name,
			Description: tool.Function.Description,
			InputSchema: tool.Function.Parameters,
		})
	}
	return definitions, nil
}

func convertOpenAIToolChoice(raw json.RawMessage) (*types.ModelToolChoice, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var mode string
		if err := json.Unmarshal(trimmed, &mode); err != nil {
			return nil, openAIInvalid("tool_choice is invalid")
		}
		switch mode {
		case "auto":
			return &types.ModelToolChoice{Mode: types.ModelToolChoiceAuto}, nil
		case "none":
			return &types.ModelToolChoice{Mode: types.ModelToolChoiceNone}, nil
		case "required":
			return &types.ModelToolChoice{Mode: types.ModelToolChoiceAny}, nil
		default:
			return nil, openAIInvalid("unsupported tool_choice: " + mode)
		}
	}
	var payload struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, openAIInvalid("tool_choice is invalid")
	}
	if payload.Type != "function" {
		return nil, openAIInvalid("unsupported tool_choice type: " + payload.Type)
	}
	name := strings.TrimSpace(payload.Function.Name)
	if name == "" {
		return nil, openAIInvalid("tool_choice function.name is required")
	}
	return &types.ModelToolChoice{Mode: types.ModelToolChoiceTool, ToolName: name}, nil
}

func applyOpenAIGeneration(request *types.ModelRequest, incoming openAIIncomingRequest) error {
	request.Temperature = incoming.Temperature
	request.TopP = incoming.TopP
	maxTokens := incoming.MaxCompletionTokens
	if maxTokens == nil {
		maxTokens = incoming.MaxTokens
	}
	if maxTokens != nil {
		if *maxTokens <= 0 {
			return openAIInvalid("max_tokens must be greater than zero")
		}
		request.MaxTokens = maxTokens
	}
	stop, err := parseOpenAIStop(incoming.Stop)
	if err != nil {
		return err
	}
	request.Stop = stop
	effort, disableReasoning, err := parseOpenAIReasoningEffort(incoming.ReasoningEffort)
	if err != nil {
		return err
	}
	request.ReasoningEffort = effort
	request.DisableReasoning = disableReasoning
	return nil
}

func parseOpenAIStop(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil, openAIInvalid("stop is invalid")
		}
		return []string{value}, nil
	}
	var values []string
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return nil, openAIInvalid("stop must be a string or an array of strings")
	}
	return values, nil
}

// parseOpenAIReasoningEffort 解析思考等级：空串表示不表态，none 表示显式关闭，
// 其余取值必须落在全局规范词汇表内。
func parseOpenAIReasoningEffort(raw string) (types.ReasoningEffort, bool, error) {
	value := strings.TrimSpace(raw)
	switch value {
	case "":
		return "", false, nil
	case "none":
		return "", true, nil
	}
	canonical := types.CanonicalReasoningEffort(types.ReasoningEffort(value))
	if canonical == "" {
		return "", false, openAIInvalid("unsupported reasoning_effort: " + value)
	}
	return canonical, false, nil
}

func openAIInvalid(message string) error {
	return newRelayInvalidError(message, "invalid_request_error", "")
}
