package gateway

import (
	"context"
	"net/http"
	"strings"
)

// relayProtocol 标识一条中转路由按哪份协议渲染鉴权错误。
// auto 用于 /v1/models：按 anthropic-version 请求头自动判定客户端风格。
const (
	relayProtocolAuto      = "auto"
	relayProtocolOpenAI    = "openai"
	relayProtocolAnthropic = "anthropic"
)

const (
	relayAuthMismatchMessage   = "eucli-box relay key mismatch"
	relayUnavailableMessage    = "eucli-box relay access system is unavailable"
	relayUnavailableCode       = "service_unavailable"
	relayAuthenticationType    = "authentication_error"
	relayProtocolErrorType     = "api_error"
	anthropicVersionHeaderName = "anthropic-version"
)

// registerRelayRoutes 注册 API 中转端点：
// 仅在装配了中转子系统时注册，每条路由都由 relayAuthWrap 使用中转专用 Key 鉴权。
func (s *system) registerRelayRoutes() {
	if s.relay == nil {
		return
	}
	s.mux.HandleFunc("GET /v1/models", s.relayAuthWrap(relayProtocolAuto, s.relay.HandleListModels))
	s.mux.HandleFunc("POST /v1/chat/completions", s.relayAuthWrap(relayProtocolOpenAI, s.relay.HandleOpenAIChatCompletions))
	s.mux.HandleFunc("POST /v1/messages", s.relayAuthWrap(relayProtocolAnthropic, s.relay.HandleAnthropicMessages))
}

// relayAuthWrap 是 API 中转端点唯一的身份边界：
// 只接受有效的中转专用 Key，绝不降级接受直连固定 Key 或业务长期 Key，
// 也不存在"未配置身份时免鉴权"的豁免。
// 核对通过后派生可取消的请求上下文，并登记到中转密钥的持续连接表：
// 密钥被停用或删除时，正在进行的请求与 SSE 流会被立即取消。
func (s *system) relayAuthWrap(protocol string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		anthropicStyle := relayAnthropicStyle(protocol, r)
		if s.access == nil || s.relay == nil {
			writeRelayUnavailableError(w, anthropicStyle)
			return
		}
		result := s.access.VerifyRelayKey(r.Context(), extractRelayKey(r))
		if !result.Valid {
			writeRelayAuthError(w, anthropicStyle)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		closer := &relayCancelCloser{cancel: cancel}
		s.access.RegisterRelayConnection(result.KeyID, closer)
		defer s.access.UnregisterRelayConnection(result.KeyID, closer)
		next(w, r.WithContext(ctx))
	}
}

// relayAnthropicStyle 判定鉴权错误的渲染风格：
// anthropic 路由固定使用 Anthropic 风格；auto 路由（/v1/models）以 anthropic-version 请求头为准。
func relayAnthropicStyle(protocol string, r *http.Request) bool {
	if protocol == relayProtocolAnthropic {
		return true
	}
	return protocol == relayProtocolAuto && strings.TrimSpace(r.Header.Get(anthropicVersionHeaderName)) != ""
}

// relayCancelCloser 把"密钥已不可用"的通知落成请求上下文的取消信号。
type relayCancelCloser struct {
	cancel context.CancelFunc
}

func (c *relayCancelCloser) Close() error {
	c.cancel()
	return nil
}

type relayOpenAIErrorBody struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Code    *string `json:"code"`
}

type relayOpenAIErrorResponse struct {
	Error relayOpenAIErrorBody `json:"error"`
}

type relayAnthropicErrorBody struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type relayAnthropicErrorResponse struct {
	Type  string                  `json:"type"`
	Error relayAnthropicErrorBody `json:"error"`
}

// writeRelayAuthError 按协议风格输出 401 鉴权失败；
// 中转端点的错误体与协议客户端完全一致，不掺入网关内部错误结构。
func writeRelayAuthError(w http.ResponseWriter, anthropicStyle bool) {
	if anthropicStyle {
		writeJSON(w, http.StatusUnauthorized, relayAnthropicErrorResponse{
			Type:  "error",
			Error: relayAnthropicErrorBody{Type: relayAuthenticationType, Message: relayAuthMismatchMessage},
		})
		return
	}
	code := "invalid_api_key"
	writeJSON(w, http.StatusUnauthorized, relayOpenAIErrorResponse{
		Error: relayOpenAIErrorBody{Message: relayAuthMismatchMessage, Type: relayAuthenticationType, Code: &code},
	})
}

// writeRelayUnavailableError 在访问系统未装配时按协议风格明确拒绝请求。
func writeRelayUnavailableError(w http.ResponseWriter, anthropicStyle bool) {
	if anthropicStyle {
		writeJSON(w, http.StatusServiceUnavailable, relayAnthropicErrorResponse{
			Type:  "error",
			Error: relayAnthropicErrorBody{Type: relayProtocolErrorType, Message: relayUnavailableMessage},
		})
		return
	}
	code := relayUnavailableCode
	writeJSON(w, http.StatusServiceUnavailable, relayOpenAIErrorResponse{
		Error: relayOpenAIErrorBody{Message: relayUnavailableMessage, Type: relayProtocolErrorType, Code: &code},
	})
}
