// Package providerplugin 定义供应商插件控制通道的线协议：
// 主机与独立单体供应商插件进程共用同一套消息类型、流式代理帧与版本约束，
// 是供应商插件协议事实的唯一来源。通道默认承载于子进程标准输入输出（按行 JSON）。
package providerplugin

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ProtocolVersion 是当前供应商插件控制通道协议版本；协议换代不做旧版兼容。
const ProtocolVersion = 1

const (
	MessageHello        = "hello"
	MessageReady        = "ready"
	MessagePing         = "ping"
	MessagePong         = "pong"
	MessageStop         = "stop"
	MessageCancel       = "cancel"
	MessageListModels   = "list_models"
	MessageModelsResult = "models_result"
	MessageHTTPRequest  = "http_request"
	MessageHTTPResponse = "http_response"
	MessageHTTPHead     = "http_head"
	MessageHTTPChunk    = "http_chunk"
	MessageHTTPEnd      = "http_end"
	MessageAuthStart    = "auth_start"
	MessageAuthPoll     = "auth_poll"
	MessageAuthStatus   = "auth_status"
	MessageAuthLogout   = "auth_logout"
	MessageAuthResult   = "auth_result"
	MessageEvent        = "event"
)

const (
	StatusSuccess = "success"
	StatusError   = "error"
)

// ModelEntry 是供应商插件向宿主回报的单条模型元数据。
type ModelEntry struct {
	ID                     string `json:"id"`
	Name                   string `json:"name,omitempty"`
	Protocol               string `json:"protocol,omitempty"`
	SupportsReasoning      bool   `json:"supportsReasoning,omitempty"`
	DefaultReasoningEffort string `json:"defaultReasoningEffort,omitempty"`
}

// AuthResult 是交互认证或状态查询的结构化结果；真实凭据仅由插件保存在实例目录，绝不上报。
type AuthResult struct {
	Status          string `json:"status,omitempty"`
	AuthSessionID   string `json:"authSessionId,omitempty"`
	MethodID        string `json:"methodId,omitempty"`
	VerificationURL string `json:"verificationUrl,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	Instructions    string `json:"instructions,omitempty"`
	Authenticated   bool   `json:"authenticated,omitempty"`
	AccountLabel    string `json:"accountLabel,omitempty"`
	ExpiresAt       string `json:"expiresAt,omitempty"`
	NeedsReauth     bool   `json:"needsReauth,omitempty"`
	Message         string `json:"message,omitempty"`
}

// Message 是供应商插件控制通道上的统一消息；未使用字段按类型省略。
//   - 宿主 -> 插件：hello、ping、stop、cancel、list_models、http_request、auth_start、auth_poll、auth_status、auth_logout
//   - 插件 -> 宿主：ready、pong、models_result、http_response、http_head、http_chunk、http_end、auth_result、event
type Message struct {
	ProtocolVersion int                 `json:"protocolVersion"`
	Type            string              `json:"type"`
	RequestID       string              `json:"requestId,omitempty"`
	Sequence        uint64              `json:"sequence,omitempty"`
	PluginID        string              `json:"pluginId,omitempty"`
	HostVersion     string              `json:"hostVersion,omitempty"`
	DataDirectory   string              `json:"dataDirectory,omitempty"`
	DefaultConfig   map[string]any      `json:"defaultConfig,omitempty"`
	Protocols       []string            `json:"protocols,omitempty"`
	InstanceID      string              `json:"instanceId,omitempty"`
	InstanceDataDir string              `json:"instanceDataDir,omitempty"`
	InstanceConfig  map[string]any      `json:"instanceConfig,omitempty"`
	TimeoutMs       int64               `json:"timeoutMs,omitempty"`
	ModelID         string              `json:"modelId,omitempty"`
	Protocol        string              `json:"protocol,omitempty"`
	Stream          bool                `json:"stream,omitempty"`
	Method          string              `json:"method,omitempty"`
	Path            string              `json:"path,omitempty"`
	Headers         map[string]string   `json:"headers,omitempty"`
	BodyBase64      string              `json:"bodyBase64,omitempty"`
	StatusCode      int                 `json:"statusCode,omitempty"`
	ResponseHeaders map[string][]string `json:"responseHeaders,omitempty"`
	DataBase64      string              `json:"dataBase64,omitempty"`
	Status          string              `json:"status,omitempty"`
	Error           string              `json:"error,omitempty"`
	Models          []ModelEntry        `json:"models,omitempty"`
	MethodID        string              `json:"methodId,omitempty"`
	AuthSessionID   string              `json:"authSessionId,omitempty"`
	AuthInput       map[string]any      `json:"authInput,omitempty"`
	Auth            *AuthResult         `json:"auth,omitempty"`
	Event           string              `json:"event,omitempty"`
	Payload         map[string]any      `json:"payload,omitempty"`
}

// NewMessage 返回带当前协议版本的消息。
func NewMessage(messageType string) Message {
	return Message{ProtocolVersion: ProtocolVersion, Type: messageType}
}

// Write 把消息按行写入通道。
func Write(encoder *json.Encoder, message Message) error {
	if encoder == nil {
		return fmt.Errorf("provider plugin control channel writer is not available")
	}
	if message.ProtocolVersion == 0 {
		message.ProtocolVersion = ProtocolVersion
	}
	return encoder.Encode(message)
}

// Read 从通道读取一条消息。
func Read(decoder *json.Decoder) (Message, error) {
	var message Message
	if err := decoder.Decode(&message); err != nil {
		return Message{}, err
	}
	return message, nil
}

// ValidateReady 校验供应商插件握手应答：版本一致、类型一致、身份一致。
func ValidateReady(message Message, pluginID string) error {
	if message.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("provider plugin control protocol version mismatch: plugin %d, host %d", message.ProtocolVersion, ProtocolVersion)
	}
	if message.Type != MessageReady {
		return fmt.Errorf("provider plugin handshake expected %q, got %q", MessageReady, message.Type)
	}
	if strings.TrimSpace(message.PluginID) != strings.TrimSpace(pluginID) {
		return fmt.Errorf("provider plugin handshake identity mismatch: plugin %q, expected %q", message.PluginID, pluginID)
	}
	return nil
}
