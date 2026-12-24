package types

import (
	"time"
)

const (
	ProviderPluginStartBoot = "boot"
	ProviderPluginStartLazy = "lazy"

	ProviderPluginRestartOnFailure = "on-failure"
	ProviderPluginRestartNever     = "never"

	ProviderPluginStatusActive      = "active"
	ProviderPluginStatusUnavailable = "unavailable"

	ProviderPluginAuthTypeBrowser = "browser"
	ProviderPluginAuthTypeManual  = "manual"

	ProviderPluginAuthStateCompleted = "completed"
	ProviderPluginAuthStatePending   = "pending"
	ProviderPluginAuthStateFailed    = "failed"
	ProviderPluginAuthStateExpired   = "expired"
)

type ProviderPluginBinary struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	Path   string `json:"path"`
}

type ProviderPluginHosting struct {
	Start         string `json:"start"`
	Resident      bool   `json:"resident"`
	Restart       string `json:"restart"`
	StopTimeoutMs int64  `json:"stopTimeoutMs"`
}

// ProviderPluginAuthMethod 声明供应商插件支持的一种交互式认证方式。
type ProviderPluginAuthMethod struct {
	ID          string         `json:"id"`
	Type        string         `json:"type"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
}

type ProviderPluginManifest struct {
	ProtocolVersion       int                        `json:"protocolVersion"`
	ID                    string                     `json:"id"`
	Name                  string                     `json:"name"`
	Description           string                     `json:"description"`
	Version               string                     `json:"version"`
	EucliBoxCompatibility EucliBoxCompatibility      `json:"eucliBoxCompatibility"`
	Hosting               ProviderPluginHosting      `json:"hosting"`
	Binaries              []ProviderPluginBinary     `json:"binaries"`
	DefaultProtocol       ProviderProtocol           `json:"defaultProtocol"`
	ConfigSchema          map[string]any             `json:"configSchema,omitempty"`
	AuthMethods           []ProviderPluginAuthMethod `json:"authMethods,omitempty"`
}

type ProviderPluginSummary struct {
	ID                    string                     `json:"id"`
	SourceID              string                     `json:"sourceId"`
	Name                  string                     `json:"name"`
	Description           string                     `json:"description"`
	Version               string                     `json:"version"`
	EucliBoxCompatibility EucliBoxCompatibility      `json:"eucliBoxCompatibility"`
	Compatibility         CompatibilityStatus        `json:"compatibility"`
	Hosting               ProviderPluginHosting      `json:"hosting"`
	DefaultProtocol       ProviderProtocol           `json:"defaultProtocol,omitempty"`
	AuthMethods           []ProviderPluginAuthMethod `json:"authMethods,omitempty"`
	Status                string                     `json:"status"`
	StatusMessage         string                     `json:"statusMessage,omitempty"`
	Installed             bool                       `json:"installed,omitempty"`
	CurrentVersion        string                     `json:"currentVersion,omitempty"`
	InstallStatus         string                     `json:"installStatus,omitempty"`
	InstallPhase          string                     `json:"installPhase,omitempty"`
	OperationID           string                     `json:"operationId,omitempty"`
	Active                bool                       `json:"active,omitempty"`
	Enabled               bool                       `json:"enabled"`
}

type ProviderPluginView struct {
	ID                    string                     `json:"id"`
	SourceID              string                     `json:"sourceId"`
	Name                  string                     `json:"name"`
	Description           string                     `json:"description"`
	Version               string                     `json:"version"`
	EucliBoxCompatibility EucliBoxCompatibility      `json:"eucliBoxCompatibility"`
	Compatibility         CompatibilityStatus        `json:"compatibility"`
	Hosting               ProviderPluginHosting      `json:"hosting"`
	DefaultProtocol       ProviderProtocol           `json:"defaultProtocol,omitempty"`
	AuthMethods           []ProviderPluginAuthMethod `json:"authMethods,omitempty"`
	Status                string                     `json:"status"`
	StatusMessage         string                     `json:"statusMessage,omitempty"`
	Installed             bool                       `json:"installed,omitempty"`
	CurrentVersion        string                     `json:"currentVersion,omitempty"`
	InstallStatus         string                     `json:"installStatus,omitempty"`
	InstallPhase          string                     `json:"installPhase,omitempty"`
	OperationID           string                     `json:"operationId,omitempty"`
	Active                bool                       `json:"active,omitempty"`
	Enabled               bool                       `json:"enabled"`
	DefaultConfig         map[string]any             `json:"defaultConfig,omitempty"`
	ConfigSchema          map[string]any             `json:"configSchema,omitempty"`
}

type ProviderPluginAuthStartRequest struct {
	MethodID string         `json:"methodId"`
	Input    map[string]any `json:"input,omitempty"`
}

type ProviderPluginAuthPollRequest struct {
	AuthSessionID string `json:"authSessionId"`
}

type ProviderPluginAuthResult struct {
	Status          string `json:"status"`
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

type ProviderPluginAuthStatus struct {
	Authenticated bool   `json:"authenticated"`
	AccountLabel  string `json:"accountLabel,omitempty"`
	MethodID      string `json:"methodId,omitempty"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	NeedsReauth   bool   `json:"needsReauth,omitempty"`
	Message       string `json:"message,omitempty"`
}

// ProviderPluginHTTPRequest 是调度层委托供应商插件代理执行的标准协议请求。
type ProviderPluginHTTPRequest struct {
	ModelID  string
	Protocol ProviderProtocol
	Stream   bool
	Method   string
	Path     string
	Headers  map[string]string
	Body     []byte
	Timeout  time.Duration
}
