package types

import "time"

type ProviderProtocol string

// ProviderConnectionMode 是供应商的接入模式：
//   - api：直接填写 Base URL、标准协议与 API Key 轮询接入。
//   - provider_plugin：由已安装的独立供应商插件实例提供鉴权、模型发现与代理转发。
type ProviderConnectionMode string

const (
	ProviderConnectionModeAPI    ProviderConnectionMode = "api"
	ProviderConnectionModePlugin ProviderConnectionMode = "provider_plugin"
)

// Anthropic 协议存在两代互不兼容的思考参数形态，因此拆成两条独立轨道：
//
//   - anthropic_latest：thinking.type=adaptive 搭配 output_config.effort。
//     这是新一代 Claude 唯一接受的形态，也是当前默认应选用的协议。
//   - anthropic_legacy：thinking.type=enabled 搭配 budget_tokens 预算。
//     只服务于尚未支持 adaptive 的老模型，需要时由使用者显式选择。
//
// 两条轨道共用同一套请求/响应解析与缓存断点逻辑，差异仅在思考参数的构造，
// 因此不存在任何按模型名分支的判断。
const (
	ProviderProtocolOpenAI          ProviderProtocol = "openai"
	ProviderProtocolAnthropicLatest ProviderProtocol = "anthropic_latest"
	ProviderProtocolAnthropicLegacy ProviderProtocol = "anthropic_legacy"
)

type Provider struct {
	ID               string                    `json:"id"`
	Name             string                    `json:"name"`
	ConnectionMode   ProviderConnectionMode    `json:"connectionMode"`
	BaseURL          string                    `json:"baseUrl,omitempty"`
	Key              string                    `json:"key,omitempty"`
	Protocol         ProviderProtocol          `json:"protocol,omitempty"`
	APIKeyStrategy   RotationStrategy          `json:"apiKeyStrategy,omitempty"`
	APIKeys          []ProviderAPIKey          `json:"apiKeys,omitempty"`
	PluginID         string                    `json:"pluginId,omitempty"`
	PluginConfig     map[string]any            `json:"pluginConfig,omitempty"`
	Models           []ModelInfo               `json:"models,omitempty"`
	RegisteredModels []ProviderRegisteredModel `json:"registeredModels,omitempty"`
	CreatedAt        time.Time                 `json:"createdAt"`
	UpdatedAt        time.Time                 `json:"updatedAt"`
}

type ProviderSummary struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	ConnectionMode       ProviderConnectionMode `json:"connectionMode"`
	Protocol             ProviderProtocol       `json:"protocol,omitempty"`
	PluginID             string                 `json:"pluginId,omitempty"`
	APIKeyCount          int                    `json:"apiKeyCount"`
	EnabledAPIKeyCount   int                    `json:"enabledApiKeyCount"`
	RegisteredModelCount int                    `json:"registeredModelCount"`
	UpdatedAt            time.Time              `json:"updatedAt"`
}

type RotationStrategy string

const (
	RotationStrategySequential     RotationStrategy = "sequential"
	RotationStrategyWeightedRandom RotationStrategy = "weighted_random"
	// RotationStrategyFallback 按成员顺序顺位兜底：每次都从第一个成员开始，
	// 它失败才换下一个，整条链都失败才报错。
	RotationStrategyFallback RotationStrategy = "fallback"
)

// RotationStrategyOption 是策略清单里的一项：value 是客户端提交时原样回填的取值，
// label 与 description 只用于渲染下拉项，不参与任何服务端判断。
type RotationStrategyOption struct {
	Value       RotationStrategy `json:"value"`
	Label       string           `json:"label"`
	Description string           `json:"description"`
}

// CapabilityOption 是一份"服务端认的取值清单"里的一项，供客户端渲染下拉项。
//
// value 是唯一被服务端接受的提交值，必须能原样落回对应字段；
// label 与 description 只用于展示，不参与任何服务端判断。
// 客户端不得复制这些取值：词汇表归服务端所有，客户端只渲染拿到的清单。
type CapabilityOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Capabilities 是服务端对外声明的一份完整能力清单。
//
// 它回答"这个服务端接受哪些取值"，让客户端不必硬编码任何枚举。
// Protocols 与 ReasoningEfforts 的顺序即客户端下拉的展示顺序。
type Capabilities struct {
	ConnectionModes  []CapabilityOption `json:"connectionModes"`
	Protocols        []CapabilityOption `json:"protocols"`
	ReasoningEfforts []CapabilityOption `json:"reasoningEfforts"`
	PermissionModes  []CapabilityOption `json:"permissionModes"`
}

type ProviderAPIKey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Key       string    `json:"key"`
	Enabled   bool      `json:"enabled"`
	Weight    int       `json:"weight"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ProviderRegisteredModel 是供应商登记的对外模型：ID 是对外引用身份，
// SourceModelID 是实际发往上游的模型名。
type ProviderRegisteredModel struct {
	ID                     string           `json:"id"`
	SourceModelID          string           `json:"sourceModelId"`
	Protocol               ProviderProtocol `json:"protocol,omitempty"`
	SupportsReasoning      bool             `json:"supportsReasoning,omitempty"`
	DefaultReasoningEffort ReasoningEffort  `json:"defaultReasoningEffort,omitempty"`
	CreatedAt              time.Time        `json:"createdAt"`
	UpdatedAt              time.Time        `json:"updatedAt"`
}

type ModelInfo struct {
	ID                     string           `json:"id"`
	Name                   string           `json:"name"`
	Protocol               ProviderProtocol `json:"protocol,omitempty"`
	SupportsReasoning      bool             `json:"supportsReasoning,omitempty"`
	DefaultReasoningEffort ReasoningEffort  `json:"defaultReasoningEffort,omitempty"`
}

type ModelCoordinate struct {
	Kind         string `json:"kind,omitempty"`
	GroupID      string `json:"groupId,omitempty"`
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	ModelID      string `json:"modelId"`
}

type ModelGroup struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Models    []ModelGroupModel `json:"models"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

// ModelGroupModel 是模型组对外暴露的模型入口：对外只认 ID，
// 成员才是实际可用的供应商模型。
type ModelGroupModel struct {
	ID                     string             `json:"id"`
	Strategy               RotationStrategy   `json:"strategy"`
	SupportsReasoning      bool               `json:"supportsReasoning,omitempty"`
	DefaultReasoningEffort ReasoningEffort    `json:"defaultReasoningEffort,omitempty"`
	Members                []ModelGroupMember `json:"members"`
	CreatedAt              time.Time          `json:"createdAt"`
	UpdatedAt              time.Time          `json:"updatedAt"`
}

type ModelGroupMember struct {
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
	Weight     int    `json:"weight"`
}

const (
	ModelToolChoiceAuto = "auto"
	ModelToolChoiceNone = "none"
	ModelToolChoiceAny  = "any"
	ModelToolChoiceTool = "tool"
)

// ModelToolChoice 是跨协议归一的工具选择约束：
//   - auto：模型自行决定是否调用工具
//   - none：禁止调用工具
//   - any ：必须调用至少一个工具（OpenAI 侧对应 required，Anthropic 侧对应 any）
//   - tool：强制调用 ToolName 指定的工具
type ModelToolChoice struct {
	Mode     string `json:"mode"`
	ToolName string `json:"toolName,omitempty"`
}

type ModelRequest struct {
	Coordinate       ModelCoordinate  `json:"coordinate"`
	Messages         []PromptMessage  `json:"messages"`
	Temperature      *float64         `json:"temperature,omitempty"`
	TopP             *float64         `json:"topP,omitempty"`
	MaxTokens        *int             `json:"maxTokens,omitempty"`
	Stop             []string         `json:"stop,omitempty"`
	ReasoningEffort  ReasoningEffort  `json:"reasoningEffort,omitempty"`
	DisableReasoning bool             `json:"disableReasoning,omitempty"`
	Tools            []ToolDefinition `json:"tools,omitempty"`
	ToolChoice       *ModelToolChoice `json:"toolChoice,omitempty"`
	RawTools         bool             `json:"rawTools,omitempty"`
	Stream           bool             `json:"stream,omitempty"`
}

const (
	ModelRequestListModelsTimeoutDefaultMs = 30_000
	ModelRequestListModelsTimeoutMinMs     = 5_000
	ModelRequestListModelsTimeoutMaxMs     = 120_000

	ModelRequestCompletionTimeoutDefaultMs = 300_000
	ModelRequestCompletionTimeoutMinMs     = 30_000
	ModelRequestCompletionTimeoutMaxMs     = 600_000

	ModelRequestStreamIdleTimeoutDefaultMs = 120_000
	ModelRequestStreamIdleTimeoutMinMs     = 15_000
	ModelRequestStreamIdleTimeoutMaxMs     = 300_000
)

type ModelRequestConfig struct {
	ListModelsTimeoutMs int       `json:"listModelsTimeoutMs"`
	CompletionTimeoutMs int       `json:"completionTimeoutMs"`
	StreamIdleTimeoutMs int       `json:"streamIdleTimeoutMs"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// RequestModel 是一次实际请求真正发往的供应商与模型。
// 坐标指向模型组时，组已在解析阶段落成具体一家，这里记录的永远是实际发出的那一个。
type RequestModel struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName,omitempty"`
	ModelID      string `json:"modelId"`
}

type ModelResponse struct {
	ID                 string       `json:"id"`
	Content            string       `json:"content"`
	Reasoning          string       `json:"reasoning,omitempty"`
	ReasoningSource    string       `json:"reasoningSource,omitempty"`
	ReasoningSignature string       `json:"reasoningSignature,omitempty"`
	ReasoningData      string       `json:"reasoningData,omitempty"`
	ToolIntents        []ToolIntent `json:"toolIntents,omitempty"`
	Usage              *TokenUsage  `json:"usage,omitempty"`
	// CacheRate 是本次调用由上游缓存命中/未命中量算出的缓存率；上游没有缓存数据时为 nil。
	CacheRate *float64 `json:"cacheRate,omitempty"`
	// ContextTokens 是本次调用的输入上下文规模真值，按各服务商自身上游字段口径归一：
	// 口径差异只存在于适配器内部，消费方只读这个数，不再二次换算。上游没有用量数据时为 nil。
	ContextTokens *int `json:"contextTokens,omitempty"`
	// ContextTotalTokens 是本次回复完成后的上下文规模真值：输入上下文加上本次输出。
	// 它回答「这条回复之后，上下文已经到多少」，同样由适配器按上游口径归一。
	ContextTotalTokens *int `json:"contextTotalTokens,omitempty"`
	// RequestModel 是这次实际发出去的供应商与模型：坐标是模型组时也已落成具体一家。
	RequestModel *RequestModel `json:"requestModel,omitempty"`
	// CallStartedAt / CallFinishedAt 是最终成功那一次候选调用的墙钟起止时刻（进程内计时事实，不序列化）。
	CallStartedAt  time.Time `json:"-"`
	CallFinishedAt time.Time `json:"-"`
	Raw            []byte    `json:"raw,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
}

type ModelStreamEventType string

const (
	ModelStreamEventContentDelta   ModelStreamEventType = "content_delta"
	ModelStreamEventReasoningDelta ModelStreamEventType = "reasoning_delta"
	ModelStreamEventToolCallDelta  ModelStreamEventType = "tool_call_delta"
)

type ModelStreamEvent struct {
	Type               ModelStreamEventType `json:"type"`
	ContentDelta       string               `json:"contentDelta,omitempty"`
	Content            string               `json:"content,omitempty"`
	ReasoningDelta     string               `json:"reasoningDelta,omitempty"`
	Reasoning          string               `json:"reasoning,omitempty"`
	ReasoningSource    string               `json:"reasoningSource,omitempty"`
	ReasoningSignature string               `json:"reasoningSignature,omitempty"`
	ReasoningData      string               `json:"reasoningData,omitempty"`
	ToolCallIndex      int                  `json:"toolCallIndex,omitempty"`
	ToolCallID         string               `json:"toolCallId,omitempty"`
	ToolName           string               `json:"toolName,omitempty"`
	ToolArgumentsDelta string               `json:"toolArgumentsDelta,omitempty"`
	CreatedAt          time.Time            `json:"createdAt"`
}

type ModelStreamHandler func(event ModelStreamEvent) error
