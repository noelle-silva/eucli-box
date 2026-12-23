// Package acpsystem 实现 eucli-box 的 Agent Client Protocol (ACP v1) 兼容子系统：
// 提供协议数据结构、双向 JSON-RPC 2.0 传输与调度、可插拔扩展底座，以及与盒子核心系统的会话/运行/权限桥接。
package acpsystem

import (
	"encoding/json"
)

// ProtocolVersionV1 是当前支持的 ACP 稳定协议版本。
const ProtocolVersionV1 = 1

// ACP / JSON-RPC 2.0 标准错误码（对齐 agentclientprotocol v1 schema）。
const (
	ErrCodeParseError       = -32700
	ErrCodeInvalidRequest   = -32600
	ErrCodeMethodNotFound   = -32601
	ErrCodeInvalidParams    = -32602
	ErrCodeInternalError    = -32603
	ErrCodeRequestCancelled = -32800
	ErrCodeAuthRequired     = -32000
	ErrCodeResourceNotFound = -32002
)

// 标准 ACP v1 方法名。
const (
	MethodInitialize             = "initialize"
	MethodSessionNew             = "session/new"
	MethodSessionLoad            = "session/load"
	MethodSessionResume          = "session/resume"
	MethodSessionList            = "session/list"
	MethodSessionDelete          = "session/delete"
	MethodSessionClose           = "session/close"
	MethodSessionSetTitle        = "session/set_title"
	MethodSessionOptions         = "session/options"
	MethodSessionSetMode         = "session/set_mode"
	MethodSessionSetConfigOption = "session/set_config_option"
	MethodSessionPrompt          = "session/prompt"
	MethodSessionCancel          = "session/cancel"
	MethodSessionUpdate          = "session/update"
	MethodSessionRequestPerm     = "session/request_permission"
	MethodProtocolCancelRequest  = "$/cancel_request"
)

// 标准 StopReason 枚举值。
const (
	StopReasonEndTurn         = "end_turn"
	StopReasonMaxTokens       = "max_tokens"
	StopReasonMaxTurnRequests = "max_turn_requests"
	StopReasonRefusal         = "refusal"
	StopReasonCancelled       = "cancelled"
)

// 标准 ToolKind 枚举值。
type ToolKind string

const (
	ToolKindRead       ToolKind = "read"
	ToolKindEdit       ToolKind = "edit"
	ToolKindDelete     ToolKind = "delete"
	ToolKindMove       ToolKind = "move"
	ToolKindSearch     ToolKind = "search"
	ToolKindExecute    ToolKind = "execute"
	ToolKindThink      ToolKind = "think"
	ToolKindFetch      ToolKind = "fetch"
	ToolKindSwitchMode ToolKind = "switch_mode"
	ToolKindOther      ToolKind = "other"
)

// 标准 ToolCallStatus 枚举值。
type ToolCallStatus string

const (
	ToolCallStatusPending    ToolCallStatus = "pending"
	ToolCallStatusInProgress ToolCallStatus = "in_progress"
	ToolCallStatusCompleted  ToolCallStatus = "completed"
	ToolCallStatusFailed     ToolCallStatus = "failed"
)

// 标准 PermissionOptionKind 枚举值。
type PermissionOptionKind string

const (
	PermissionOptionAllowOnce    PermissionOptionKind = "allow_once"
	PermissionOptionAllowAlways  PermissionOptionKind = "allow_always"
	PermissionOptionRejectOnce   PermissionOptionKind = "reject_once"
	PermissionOptionRejectAlways PermissionOptionKind = "reject_always"
)

// 盒子标准会话配置项 ID。
const (
	ConfigIDRole         = "role"
	ConfigIDModel        = "model"
	ConfigIDThoughtLevel = "thought_level"
	ConfigIDStream       = "stream"

	ConfigCategoryMode         = "mode"
	ConfigCategoryModel        = "model"
	ConfigCategoryThoughtLevel = "thought_level"
	ConfigCategoryModelConfig  = "model_config"

	ModelValueDefault = "default"
	StreamValueOn     = "on"
	StreamValueOff    = "off"
)

// RPCError 表示 JSON-RPC 2.0 错误对象。
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// RPCMessage 是通用 JSON-RPC 2.0 信封，兼容请求、响应和通知。
type RPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Implementation 描述客户端或 Agent 实现信息。
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// InitializeRequest 是 initialize 请求参数。
type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities,omitempty"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
	Meta               map[string]any     `json:"_meta,omitempty"`
}

// ClientCapabilities 描述客户端声明的能力。
type ClientCapabilities struct {
	Session *ClientSessionCapabilities `json:"session,omitempty"`
	Meta    map[string]any             `json:"_meta,omitempty"`
}

// ClientSessionCapabilities 描述客户端会话能力。
type ClientSessionCapabilities struct {
	ConfigOptions *ClientConfigOptionsCapabilities `json:"configOptions,omitempty"`
	Meta          map[string]any                   `json:"_meta,omitempty"`
}

// ClientConfigOptionsCapabilities 描述客户端支持的会话配置项形态。
type ClientConfigOptionsCapabilities struct {
	Boolean *EmptyCapability `json:"boolean,omitempty"`
	Meta    map[string]any   `json:"_meta,omitempty"`
}

// EmptyCapability 是 ACP v1 能力对象标记（序列化为 `{}`）。
type EmptyCapability struct {
	Meta map[string]any `json:"_meta,omitempty"`
}

// InitializeResponse 是 initialize 响应体。
type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities,omitempty"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	Meta              map[string]any    `json:"_meta,omitempty"`
}

// AgentCapabilities 声明盒子在 ACP v1 下支持的能力面。
type AgentCapabilities struct {
	LoadSession         bool                 `json:"loadSession,omitempty"`
	PromptCapabilities  *PromptCapabilities  `json:"promptCapabilities,omitempty"`
	SessionCapabilities *SessionCapabilities `json:"sessionCapabilities,omitempty"`
	Meta                map[string]any       `json:"_meta,omitempty"`
}

// PromptCapabilities 声明提示词内容块支持能力。
type PromptCapabilities struct {
	Image           bool           `json:"image,omitempty"`
	Audio           bool           `json:"audio,omitempty"`
	EmbeddedContext bool           `json:"embeddedContext,omitempty"`
	Meta            map[string]any `json:"_meta,omitempty"`
}

// SessionCapabilities 声明可选会话生命周期能力。
type SessionCapabilities struct {
	List    *EmptyCapability `json:"list,omitempty"`
	Delete  *EmptyCapability `json:"delete,omitempty"`
	Options *EmptyCapability `json:"options,omitempty"`
	Title   *EmptyCapability `json:"title,omitempty"`
	Resume  *EmptyCapability `json:"resume,omitempty"`
	Close   *EmptyCapability `json:"close,omitempty"`
	Meta    map[string]any   `json:"_meta,omitempty"`
}

// InitialConfigOptionValue 表示 session/new、session/load、session/resume 时附带的初始配置值。
type InitialConfigOptionValue struct {
	ConfigID string `json:"configId"`
	Type     string `json:"type,omitempty"`
	Value    any    `json:"value"`
}

// NewSessionRequest 是 session/new 请求参数。
type NewSessionRequest struct {
	CWD           string                     `json:"cwd"`
	MCPServers    []json.RawMessage          `json:"mcpServers"`
	ConfigOptions []InitialConfigOptionValue `json:"configOptions,omitempty"`
	Meta          map[string]any             `json:"_meta,omitempty"`
}

// NewSessionResponse 是 session/new 响应体。
type NewSessionResponse struct {
	SessionID     string                `json:"sessionId"`
	Modes         *SessionModeState     `json:"modes,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	Meta          map[string]any        `json:"_meta,omitempty"`
}

// LoadSessionRequest 是 session/load 请求参数。
type LoadSessionRequest struct {
	SessionID     string                     `json:"sessionId"`
	CWD           string                     `json:"cwd"`
	MCPServers    []json.RawMessage          `json:"mcpServers"`
	ConfigOptions []InitialConfigOptionValue `json:"configOptions,omitempty"`
	Meta          map[string]any             `json:"_meta,omitempty"`
}

// LoadSessionResponse 是 session/load 响应体。
type LoadSessionResponse struct {
	Modes         *SessionModeState     `json:"modes,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	Meta          map[string]any        `json:"_meta,omitempty"`
}

// ResumeSessionRequest 是 session/resume 请求参数。
type ResumeSessionRequest struct {
	SessionID     string                     `json:"sessionId"`
	CWD           string                     `json:"cwd"`
	MCPServers    []json.RawMessage          `json:"mcpServers,omitempty"`
	ConfigOptions []InitialConfigOptionValue `json:"configOptions,omitempty"`
	Meta          map[string]any             `json:"_meta,omitempty"`
}

// ResumeSessionResponse 是 session/resume 响应体。
type ResumeSessionResponse struct {
	Modes         *SessionModeState     `json:"modes,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	Meta          map[string]any        `json:"_meta,omitempty"`
}

// ListSessionsRequest 是 session/list 请求参数。
type ListSessionsRequest struct {
	CWD    string         `json:"cwd,omitempty"`
	Cursor string         `json:"cursor,omitempty"`
	Meta   map[string]any `json:"_meta,omitempty"`
}

// SessionInfo 描述 session/list 返回的一条会话摘要。
type SessionInfo struct {
	SessionID string         `json:"sessionId"`
	CWD       string         `json:"cwd"`
	Title     string         `json:"title,omitempty"`
	UpdatedAt string         `json:"updatedAt,omitempty"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// ListSessionsResponse 是 session/list 响应体。
type ListSessionsResponse struct {
	Sessions   []SessionInfo  `json:"sessions"`
	NextCursor *string        `json:"nextCursor,omitempty"`
	Meta       map[string]any `json:"_meta,omitempty"`
}

// DeleteSessionRequest 是 session/delete 请求参数。
type DeleteSessionRequest struct {
	SessionID string         `json:"sessionId"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// DeleteSessionResponse 是 session/delete 响应体。
type DeleteSessionResponse struct {
	Meta map[string]any `json:"_meta,omitempty"`
}

// CloseSessionRequest 是 session/close 请求参数。
type CloseSessionRequest struct {
	SessionID string         `json:"sessionId"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// CloseSessionResponse 是 session/close 响应体。
type CloseSessionResponse struct {
	Meta map[string]any `json:"_meta,omitempty"`
}

// SetSessionTitleRequest 是 session/set_title 请求参数。
type SetSessionTitleRequest struct {
	SessionID string         `json:"sessionId"`
	Title     string         `json:"title"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// SetSessionTitleResponse 是 session/set_title 响应体。
type SetSessionTitleResponse struct {
	Title string         `json:"title"`
	Meta  map[string]any `json:"_meta,omitempty"`
}

// SessionOptionsRequest 是 session/options 请求参数。
type SessionOptionsRequest struct {
	CWD       string         `json:"cwd"`
	SessionID string         `json:"sessionId,omitempty"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// SessionOptionsResponse 是 session/options 响应体。
type SessionOptionsResponse struct {
	Modes         *SessionModeState     `json:"modes,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	Meta          map[string]any        `json:"_meta,omitempty"`
}

// SessionModeState 表示兼容 v1 旧版 modes 视图（映射角色选择）。
type SessionModeState struct {
	CurrentModeID  string         `json:"currentModeId"`
	AvailableModes []SessionMode  `json:"availableModes"`
	Meta           map[string]any `json:"_meta,omitempty"`
}

// SessionMode 表示一个可选模式条目。
type SessionMode struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Meta        map[string]any `json:"_meta,omitempty"`
}

// SetSessionModeRequest 是 session/set_mode 请求参数。
type SetSessionModeRequest struct {
	SessionID string         `json:"sessionId"`
	ModeID    string         `json:"modeId"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// SetSessionModeResponse 是 session/set_mode 响应体。
type SetSessionModeResponse struct {
	Meta map[string]any `json:"_meta,omitempty"`
}

// SessionConfigOption 描述一个会话级配置项（select 或 boolean）。
type SessionConfigOption struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name"`
	Description  string                      `json:"description,omitempty"`
	Category     string                      `json:"category,omitempty"`
	Type         string                      `json:"type"`
	CurrentValue any                         `json:"currentValue"`
	Options      []SessionConfigSelectOption `json:"options,omitempty"`
	Meta         map[string]any              `json:"_meta,omitempty"`
}

// SessionConfigSelectOption 表示 select 配置项的可选值。
type SessionConfigSelectOption struct {
	Value       string         `json:"value"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Meta        map[string]any `json:"_meta,omitempty"`
}

// SetSessionConfigOptionRequest 是 session/set_config_option 请求参数。
type SetSessionConfigOptionRequest struct {
	SessionID string          `json:"sessionId"`
	ConfigID  string          `json:"configId"`
	Type      string          `json:"type,omitempty"`
	Value     json.RawMessage `json:"value"`
	Meta      map[string]any  `json:"_meta,omitempty"`
}

// SetSessionConfigOptionResponse 是 session/set_config_option 响应体。
type SetSessionConfigOptionResponse struct {
	ConfigOptions []SessionConfigOption `json:"configOptions"`
	Meta          map[string]any        `json:"_meta,omitempty"`
}

// ContentBlock 表示 ACP 内容块（text / image / resource_link / resource）。
type ContentBlock struct {
	Type        string            `json:"type"`
	Text        string            `json:"text,omitempty"`
	Data        string            `json:"data,omitempty"`
	MimeType    string            `json:"mimeType,omitempty"`
	URI         string            `json:"uri,omitempty"`
	Name        string            `json:"name,omitempty"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Resource    *EmbeddedResource `json:"resource,omitempty"`
	Meta        map[string]any    `json:"_meta,omitempty"`
}

// EmbeddedResource 描述内嵌资源块内容。
type EmbeddedResource struct {
	URI      string         `json:"uri"`
	MimeType string         `json:"mimeType,omitempty"`
	Text     string         `json:"text,omitempty"`
	Blob     string         `json:"blob,omitempty"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

// PromptRequest 是 session/prompt 请求参数。
type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// PromptUsage 表示一轮对话的用量统计（兼容调度器读取习惯）。
type PromptUsage struct {
	InputTokens      *int `json:"inputTokens,omitempty"`
	OutputTokens     *int `json:"outputTokens,omitempty"`
	CachedReadTokens *int `json:"cachedReadTokens,omitempty"`
	TotalTokens      *int `json:"totalTokens,omitempty"`
}

// PromptResponse 是 session/prompt 响应体。
type PromptResponse struct {
	StopReason string         `json:"stopReason"`
	Usage      *PromptUsage   `json:"usage,omitempty"`
	Meta       map[string]any `json:"_meta,omitempty"`
}

// CancelNotification 是 session/cancel 通知参数。
type CancelNotification struct {
	SessionID string         `json:"sessionId"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// CancelRequestParams 是 $/cancel_request 通知参数。
type CancelRequestParams struct {
	RequestID json.RawMessage `json:"requestId"`
}

// SessionNotification 是 Agent 发往客户端的 session/update 通知载体。
type SessionNotification struct {
	SessionID string         `json:"sessionId"`
	Update    map[string]any `json:"update"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// ToolCallLocation 描述工具调用关联的文件路径与行号。
type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// ToolCallContent 描述工具调用的展示内容块。
type ToolCallContent struct {
	Type    string         `json:"type"`
	Content *ContentBlock  `json:"content,omitempty"`
	Meta    map[string]any `json:"_meta,omitempty"`
}

// ToolCallPayload 描述 tool_call / request_permission 里的工具信息。
type ToolCallPayload struct {
	ToolCallID string             `json:"toolCallId"`
	Title      string             `json:"title,omitempty"`
	Name       string             `json:"name,omitempty"`
	Kind       ToolKind           `json:"kind,omitempty"`
	Status     ToolCallStatus     `json:"status,omitempty"`
	Content    []ToolCallContent  `json:"content,omitempty"`
	Locations  []ToolCallLocation `json:"locations,omitempty"`
	RawInput   any                `json:"rawInput,omitempty"`
	RawOutput  any                `json:"rawOutput,omitempty"`
	Meta       map[string]any     `json:"_meta,omitempty"`
}

// PermissionOption 描述权限询问中的一个可选项。
type PermissionOption struct {
	OptionID string               `json:"optionId"`
	Name     string               `json:"name"`
	Kind     PermissionOptionKind `json:"kind"`
	Meta     map[string]any       `json:"_meta,omitempty"`
}

// RequestPermissionRequest 是 Agent 发往客户端的 session/request_permission 请求参数。
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallPayload    `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      map[string]any     `json:"_meta,omitempty"`
}

// RequestPermissionOutcome 表示客户端对权限询问的裁决结果。
type RequestPermissionOutcome struct {
	Outcome  string         `json:"outcome"`
	OptionID string         `json:"optionId,omitempty"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

// RequestPermissionResponse 是客户端对 session/request_permission 的响应体。
type RequestPermissionResponse struct {
	Outcome RequestPermissionOutcome `json:"outcome"`
	Meta    map[string]any           `json:"_meta,omitempty"`
}

// AvailableCommand 描述一个可用斜杠指令。
type AvailableCommand struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Meta        map[string]any `json:"_meta,omitempty"`
}
