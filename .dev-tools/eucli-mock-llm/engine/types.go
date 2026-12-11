// Package engine 提供协议无关的仿真模型上游核心引擎：
// 负责场景配置校验、请求匹配、多轮剧本推进、模板展开与请求观测。
package engine

import (
	"encoding/json"
	"time"
)

const (
	// SchemaVersion 是场景配置文件的当前版本号。
	SchemaVersion = 1

	// ProtocolOpenAI 表示 OpenAI 兼容协议。
	ProtocolOpenAI = "openai"
	// ProtocolAnthropic 表示 Anthropic Messages 协议。
	ProtocolAnthropic = "anthropic"

	// MatchScopeLastUser 是默认匹配范围：仅匹配最近一条触发用户消息。
	MatchScopeLastUser = "last_user"
	// MatchScopeAnyUser 匹配历史任意用户消息。
	MatchScopeAnyUser = "any_user"

	// FaultNone 表示不注入故障。
	FaultNone = ""
	// FaultHTTPError 在首包提交前返回 HTTP 4xx/5xx 协议原生错误 JSON。
	FaultHTTPError = "http_error"
	// FaultMidStreamError 在流式输出若干分片后发送流内错误事件并结束。
	FaultMidStreamError = "mid_stream_error"
	// FaultMidStreamDrop 在流式输出若干分片后不发结束标记直接异常中止。
	FaultMidStreamDrop = "mid_stream_drop"
	// FaultHangBeforeHeaders 在发送响应头前阻塞等待 ctx.Done()。
	FaultHangBeforeHeaders = "hang_before_headers"
)

const (
	roleUser = "user"
	roleTool = "tool"
)

// ScenarioFile 是一份场景配置文件（JSON Schema v1）。
type ScenarioFile struct {
	SchemaVersion int         `json:"schemaVersion"`
	Models        []ModelSpec `json:"models,omitempty"`
	Scenarios     []Scenario  `json:"scenarios"`
}

// ModelSpec 描述一个可供下游请求的仿真模型。
type ModelSpec struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName,omitempty"`
	Protocols   []string `json:"protocols,omitempty"` // 空表示支持全部协议
}

// Scenario 描述一个可匹配的剧本化响应。
type Scenario struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Priority    int       `json:"priority,omitempty"` // 数值越大优先级越高；同优先级按加载顺序先匹配先得
	Match       MatchRule `json:"match"`
	// Reply 是单轮场景的简写形式；Steps 支持按工具调用轮次（toolRound=0,1,2...）推进的多轮剧本。
	// 校验规则：Reply 与 Steps 不能同时为空，也不能同时非空。
	Reply *TurnPlan  `json:"reply,omitempty"`
	Steps []TurnPlan `json:"steps,omitempty"`
}

// MatchRule 描述场景的匹配条件。
type MatchRule struct {
	Triggers  []string `json:"triggers,omitempty"`  // 大小写不敏感子串匹配；任一命中即匹配
	Regex     string   `json:"regex,omitempty"`     // 可选 Go 正则表达式
	Scope     string   `json:"scope,omitempty"`     // 空或 "last_user" 或 "any_user"
	Models    []string `json:"models,omitempty"`    // 精确匹配模型 ID，或以 "*" 结尾的前缀匹配；空表示全部
	Protocols []string `json:"protocols,omitempty"` // "openai" / "anthropic"；空表示全部
	HasTools  *bool    `json:"hasTools,omitempty"`  // 非空时要求请求是否声明了 tools
	Fallback  bool     `json:"fallback,omitempty"`  // true 表示无触发词/正则要求，仅作兜底匹配
}

// TurnPlan 描述单轮回复的内容与流式/故障行为。
type TurnPlan struct {
	Reasoning          string         `json:"reasoning,omitempty"`
	ReasoningSignature string         `json:"reasoningSignature,omitempty"`
	RedactedThinking   string         `json:"redactedThinking,omitempty"`
	Content            string         `json:"content,omitempty"`
	RepeatText         string         `json:"repeatText,omitempty"`
	RepeatCount        int            `json:"repeatCount,omitempty"`
	ToolCalls          []ToolCallPlan `json:"toolCalls,omitempty"`
	FinishReason       string         `json:"finishReason,omitempty"`
	Usage              *UsagePlan     `json:"usage,omitempty"`
	Stream             StreamProfile  `json:"stream,omitempty"`
	Fault              *FaultPlan     `json:"fault,omitempty"`
}

// ToolCallPlan 描述一个待展开的工具调用。
type ToolCallPlan struct {
	ID        string          `json:"id,omitempty"`        // 省略时自动按序生成确定性 ID
	Name      string          `json:"name"`                // 具体工具名，或 "$first_tool" / "$tool:<N>"
	Fallback  string          `json:"fallback,omitempty"`  // 动态选取失败时的兜底工具名
	Arguments json.RawMessage `json:"arguments,omitempty"` // JSON 对象；省略时默认 "{}"
}

// UsagePlan 描述一轮回复的用量。
type UsagePlan struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	CachedTokens int `json:"cachedTokens,omitempty"`
}

// StreamProfile 描述流式输出的节奏；数值均以毫秒或字符数计。
type StreamProfile struct {
	InitialDelayMs   int `json:"initialDelayMs,omitempty"`   // 首包前延迟毫秒
	ChunkSize        int `json:"chunkSize,omitempty"`        // 每次输出的分片字符数（<=0 时取默认值 12）
	ChunkDelayMs     int `json:"chunkDelayMs,omitempty"`     // 每片之间的延迟毫秒
	ToolArgChunkSize int `json:"toolArgChunkSize,omitempty"` // 工具参数 JSON 流式分片大小（<=0 时默认 16）
	HangAfterChunks  int `json:"hangAfterChunks,omitempty"`  // >0 时输出指定数量正文分片后阻塞等待 ctx.Done()
}

// FaultPlan 描述故障注入方案。
type FaultPlan struct {
	Mode         string `json:"mode"`                   // 见 Fault* 常量
	StatusCode   int    `json:"statusCode,omitempty"`   // http_error 时默认 500
	ErrorType    string `json:"errorType,omitempty"`    // 默认按状态码推导
	ErrorMessage string `json:"errorMessage,omitempty"` // 默认提供清晰描述
	AfterChunks  int    `json:"afterChunks,omitempty"`  // mid_stream_* 模式在故障前先发送的分片数（默认 2）
}

// Request 是协议层归一化后的请求。
type Request struct {
	Protocol        string
	Path            string
	Model           string
	Stream          bool
	IncludeUsage    bool
	System          string
	Messages        []Message
	Tools           []ToolDef
	ReasoningEffort string
	MaxTokens       *int
	Temperature     *float64
	Headers         map[string]string
	RawBody         []byte
}

// Message 是归一化后的对话消息。
type Message struct {
	Role        string // "system", "user", "assistant", "tool"
	Text        string
	ImageCount  int
	ToolCalls   []IncomingToolCall
	ToolResults []IncomingToolResult
}

// IncomingToolCall 是请求中携带的工具调用声明。
type IncomingToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// IncomingToolResult 是请求中携带的工具执行结果。
type IncomingToolResult struct {
	ToolCallID string
	Content    string
	IsError    bool
}

// ToolDef 是请求中声明的工具定义。
type ToolDef struct {
	Name        string
	Description string
}

// ResolvedTurn 是引擎解算出的单轮响应计划。
type ResolvedTurn struct {
	ScenarioID         string
	ScenarioName       string
	ToolRound          int
	Reasoning          string
	ReasoningSignature string
	RedactedThinking   string
	Content            string
	ToolCalls          []ResolvedToolCall
	FinishReason       string
	Usage              UsagePlan
	Stream             StreamProfile
	Fault              *FaultPlan
}

// ResolvedToolCall 是展开后的工具调用；Arguments 为合法紧凑 JSON 对象字符串。
type ResolvedToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ScenarioSummary 是场景的只读元数据，供 list CLI 与观测接口展示。
type ScenarioSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Priority    int      `json:"priority"`
	Triggers    []string `json:"triggers,omitempty"`
	Regex       string   `json:"regex,omitempty"`
	Models      []string `json:"models,omitempty"`
	Protocols   []string `json:"protocols,omitempty"`
	StepCount   int      `json:"stepCount"`
	Fallback    bool     `json:"fallback,omitempty"`
}

// CapturedRequest 是请求观测器记录的一次请求快照。
type CapturedRequest struct {
	Seq               int64             `json:"seq"`
	Timestamp         time.Time         `json:"timestamp"`
	Protocol          string            `json:"protocol"`
	Path              string            `json:"path"`
	Model             string            `json:"model"`
	Stream            bool              `json:"stream"`
	MatchedScenarioID string            `json:"matchedScenarioId,omitempty"`
	ToolRound         int               `json:"toolRound"`
	StatusCode        int               `json:"statusCode"`
	Cancelled         bool              `json:"cancelled"`
	DurationMs        int64             `json:"durationMs"`
	Headers           map[string]string `json:"headers,omitempty"`
	RawBody           string            `json:"rawBody,omitempty"`
}
