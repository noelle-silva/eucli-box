package modelprovider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"eucli-box/pkg/types"
)

type protocolAdapter interface {
	BuildListModelsRequest(provider types.Provider, timeout int64) (types.HTTPRequest, error)
	ParseListModelsResponse(response types.HTTPResponse) ([]types.ModelInfo, error)
	BuildCompleteRequest(provider types.Provider, request types.ModelRequest, timeout int64) (types.HTTPRequest, error)
	ParseCompleteResponse(response types.HTTPResponse) (types.ModelResponse, error)
	NewCompleteStreamParser(onEvent types.ModelStreamHandler) completeStreamParser
}

type completeStreamParser interface {
	Accept(data []byte) error
	Finish(response types.HTTPResponse) (types.ModelResponse, error)
}

type promptImageData struct {
	MediaType string
	Base64    string
}

type sseEvent struct {
	Event string
	Data  string
}

type sseParser struct {
	buffer    string
	eventName string
	dataLines []string
	onEvent   func(event sseEvent) error
}

func newSSEParser(onEvent func(event sseEvent) error) *sseParser {
	return &sseParser{onEvent: onEvent}
}

func (p *sseParser) Accept(data []byte) error {
	p.buffer += string(data)
	for {
		index := strings.IndexByte(p.buffer, '\n')
		if index < 0 {
			return nil
		}
		line := strings.TrimSuffix(p.buffer[:index], "\r")
		p.buffer = p.buffer[index+1:]
		if err := p.acceptLine(line); err != nil {
			return err
		}
	}
}

func (p *sseParser) Finish() error {
	if strings.TrimSpace(p.buffer) != "" {
		if err := p.acceptLine(strings.TrimSuffix(p.buffer, "\r")); err != nil {
			return err
		}
	}
	p.buffer = ""
	return p.dispatch()
}

func (p *sseParser) acceptLine(line string) error {
	if line == "" {
		return p.dispatch()
	}
	if strings.HasPrefix(line, ":") {
		return nil
	}
	name, value, ok := strings.Cut(line, ":")
	if !ok {
		return nil
	}
	value = strings.TrimPrefix(value, " ")
	switch name {
	case "event":
		p.eventName = value
	case "data":
		p.dataLines = append(p.dataLines, value)
	}
	return nil
}

func (p *sseParser) dispatch() error {
	if len(p.dataLines) == 0 {
		p.eventName = ""
		return nil
	}
	event := sseEvent{Event: p.eventName, Data: strings.Join(p.dataLines, "\n")}
	p.eventName = ""
	p.dataLines = nil
	if p.onEvent == nil {
		return nil
	}
	return p.onEvent(event)
}

func sortInts(values []int) {
	for i := 1; i < len(values); i++ {
		value := values[i]
		j := i - 1
		for j >= 0 && values[j] > value {
			values[j+1] = values[j]
			j--
		}
		values[j+1] = value
	}
}

// protocolOptions 是协议清单的唯一事实源。
//
// 它同时服务两件事：客户端下拉项的渲染来源，以及 adapterFor 的取值域。
// 新增一条协议在这里加一项、并在 protocolAdapterFor 里给出对应适配器即可，
// 两边不会漂移——清单本身就是"服务端认哪些协议"的定义。
// 顺序即客户端展示顺序，默认推荐项排在第一位。
var protocolOptions = []types.CapabilityOption{
	{
		Value:       string(types.ProviderProtocolAnthropicLatest),
		Label:       "Anthropic (Latest)",
		Description: "下发 adaptive 思考参数，新一代 Claude 唯一接受的形态",
	},
	{
		Value:       string(types.ProviderProtocolOpenAI),
		Label:       "OpenAI 兼容",
		Description: "兼容 OpenAI 协议的第三方服务商与中转站",
	},
	{
		Value:       string(types.ProviderProtocolAnthropicLegacy),
		Label:       "Anthropic (Legacy)",
		Description: "下发 budget_tokens 预算形态，仅供不支持 adaptive 的老模型",
	},
}

// adapterFor 为某个协议装配适配器。
//
// 取值域由 protocolOptions 定义，这里只负责"给定协议 -> 适配器"的映射，
// 因此不可能把清单里没有的协议悄悄放行，也不会漏配清单里的协议。
func adapterFor(protocol types.ProviderProtocol) (protocolAdapter, error) {
	switch protocol {
	case types.ProviderProtocolOpenAI:
		return openAIAdapter{}, nil
	case types.ProviderProtocolAnthropicLatest:
		return anthropicAdapter{thinking: anthropicThinkingBuilder{mode: anthropicThinkingAdaptive}}, nil
	case types.ProviderProtocolAnthropicLegacy:
		return anthropicAdapter{thinking: anthropicThinkingBuilder{mode: anthropicThinkingBudget}}, nil
	default:
		return nil, providerUnsupportedProtocol("provider protocol is not supported", nil)
	}
}

func joinURL(baseURL string, path string) string {
	return normalizeBaseURL(baseURL) + "/" + strings.TrimLeft(path, "/")
}

func encodeJSONBody(value any) ([]byte, error) {
	buf := bytes.NewBuffer(nil)
	encoder := json.NewEncoder(buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, providerInvalid("failed to encode provider request", err)
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func requireSuccess(response types.HTTPResponse) error {
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		return nil
	}
	message := fmt.Sprintf("provider service returned status %d", response.StatusCode)
	if upstreamMessage := upstreamErrorMessage(response.Body); upstreamMessage != "" {
		message = upstreamMessage
	}
	return providerServiceFailedWithDetails(message, nil, upstreamHTTPErrorDetails(response))
}

func upstreamHTTPErrorDetails(response types.HTTPResponse) map[string]any {
	details := map[string]any{
		"statusCode": response.StatusCode,
		"headers":    response.Headers,
		"body":       string(response.Body),
	}
	if decoded := decodeJSONBody(response.Body); decoded != nil {
		details["json"] = decoded
	}
	return details
}

func upstreamErrorMessage(body []byte) string {
	decoded := decodeJSONBody(body)
	if decoded == nil {
		return strings.TrimSpace(string(body))
	}
	root, ok := decoded.(map[string]any)
	if !ok {
		return ""
	}
	if errBox, ok := root["error"].(map[string]any); ok {
		if msg := strings.TrimSpace(fmt.Sprint(errBox["message"])); msg != "" {
			return msg
		}
	}
	if msg := strings.TrimSpace(fmt.Sprint(root["message"])); msg != "" {
		return msg
	}
	return ""
}

func decodeJSONBody(body []byte) any {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil
	}
	return decoded
}

func parseToolArguments(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, providerParseFailed("failed to parse tool arguments", err)
	}
	return args, nil
}

// toolIntentArguments 解析一次工具调用的原始参数文本。
// 单个调用的参数文本无法解析成合法参数时，不升级为整轮响应失败，
// 而是返回失败原因，交由运行时包装为该次调用的失败结果。
func toolIntentArguments(raw string) (map[string]any, string) {
	args, err := parseToolArguments(raw)
	if err != nil {
		return nil, err.Error()
	}
	return args, ""
}

func parsePromptImageDataURL(dataURL string) (promptImageData, error) {
	dataURL = strings.TrimSpace(dataURL)
	if !strings.HasPrefix(dataURL, "data:") {
		return promptImageData{}, providerInvalid("image must be a data url", nil)
	}
	header, payload, ok := strings.Cut(strings.TrimPrefix(dataURL, "data:"), ",")
	if !ok || strings.TrimSpace(payload) == "" {
		return promptImageData{}, providerInvalid("image data url is invalid", nil)
	}
	mediaType, suffix, ok := strings.Cut(header, ";")
	if !ok || strings.ToLower(strings.TrimSpace(suffix)) != "base64" {
		return promptImageData{}, providerInvalid("image data url must be base64", nil)
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "image/jpg" {
		mediaType = "image/jpeg"
	}
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		cleanPayload := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(payload), "\r", ""), "\n", "")
		if _, err := base64.StdEncoding.DecodeString(cleanPayload); err != nil {
			return promptImageData{}, providerInvalid("image data url base64 is invalid", err)
		}
		return promptImageData{MediaType: mediaType, Base64: cleanPayload}, nil
	default:
		return promptImageData{}, providerInvalid("image media type is unsupported", nil)
	}
}

// toolSchemaForRequest 按调用方声明选择工具 Schema 的落成方式：
// raw 为 true 时原样保真，否则走本系统统一的注入逻辑。
func toolSchemaForRequest(schema map[string]any, raw bool) map[string]any {
	if raw {
		return rawToolSchema(schema)
	}
	return toolSchema(schema)
}

// rawToolSchema 原样保真外部调用方提供的工具 Schema：
// 只补齐顶层 type，绝不注入 eucliInvocationMode。
func rawToolSchema(schema map[string]any) map[string]any {
	out := make(map[string]any, len(schema)+1)
	if schema == nil {
		out["properties"] = map[string]any{}
	} else {
		for key, value := range schema {
			out[key] = value
		}
	}
	if value, exists := out["type"]; !exists || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
		out["type"] = "object"
	}
	return out
}

func toolSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return toolSchemaWithInvocationMode(map[string]any{"type": "object", "properties": map[string]any{}})
	}
	return toolSchemaWithInvocationMode(schema)
}

func toolSchemaWithInvocationMode(schema map[string]any) map[string]any {
	out := make(map[string]any, len(schema)+1)
	for key, value := range schema {
		out[key] = value
	}
	properties, _ := out["properties"].(map[string]any)
	if properties == nil {
		properties = map[string]any{}
	} else {
		cloned := make(map[string]any, len(properties)+1)
		for key, value := range properties {
			cloned[key] = value
		}
		properties = cloned
	}
	if _, exists := properties["eucliInvocationMode"]; !exists {
		properties["eucliInvocationMode"] = map[string]any{"type": "string", "enum": []string{"sync", "async"}, "description": "Optional. Use async to let this tool run in the background and return the real result later."}
	}
	out["properties"] = properties
	if strings.TrimSpace(fmt.Sprint(out["type"])) == "" {
		out["type"] = "object"
	}
	return out
}
