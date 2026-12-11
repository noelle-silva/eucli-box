package apirelay

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

const (
	codeProviderInvalidRequest      = "provider.invalid_request"
	codeProviderUnsupportedProtocol = "provider.unsupported_protocol"
	codeProviderNotFound            = "provider.not_found"
	codeProviderModelNotFound       = "provider.model_not_found"
	codeProviderNetworkFailed       = "provider.network_failed"
	codeProviderParseFailed         = "provider.parse_failed"

	defaultInvalidRequestMessage = "invalid relay request"
	defaultNotFoundMessage       = "model not found"
	defaultUpstreamMessage       = "upstream provider request failed"
	defaultInternalMessage       = "internal relay error"
)

// relayError 是中转子系统的统一结构化错误：HTTP 状态、协议错误类型、
// 可选错误码与可直接展示给客户端的消息。
type relayError struct {
	HTTPStatus int
	ErrorType  string // 如 invalid_request_error / authentication_error / not_found_error / rate_limit_error / api_error
	Code       string // OpenAI error.code，可为空
	Message    string
}

func (e *relayError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Code) == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

func newRelayInvalidError(message string, errType string, code string) *relayError {
	if strings.TrimSpace(errType) == "" {
		errType = "invalid_request_error"
	}
	return &relayError{
		HTTPStatus: http.StatusBadRequest,
		ErrorType:  errType,
		Code:       code,
		Message:    message,
	}
}

func newRelayNotFoundError(message string, code string) *relayError {
	return &relayError{
		HTTPStatus: http.StatusNotFound,
		ErrorType:  "not_found_error",
		Code:       code,
		Message:    message,
	}
}

func newRelayUpstreamError(status int, errType string, code string, message string) *relayError {
	return &relayError{
		HTTPStatus: status,
		ErrorType:  errType,
		Code:       code,
		Message:    message,
	}
}

// classifyRelayError 把内核错误统一映射成协议可渲染的中转错误。
// 消息始终非空，且只使用错误负载自身的可读说明，不携带任何上游凭据。
func classifyRelayError(err error) *relayError {
	var existing *relayError
	if errors.As(err, &existing) {
		return existing
	}
	payload := apperrors.BuildErrorPayload(err)
	switch relayPayloadCode(payload) {
	case codeProviderInvalidRequest, codeProviderUnsupportedProtocol:
		return newRelayInvalidError(relayErrorMessage(payload, defaultInvalidRequestMessage), "invalid_request_error", "")
	case codeProviderNotFound, codeProviderModelNotFound:
		return newRelayNotFoundError(relayErrorMessage(payload, defaultNotFoundMessage), "model_not_found")
	case apperrors.CodeProviderServiceFailed, apperrors.CodeProviderModelGroupExhausted:
		return classifyUpstreamServiceFailure(payload)
	case codeProviderNetworkFailed, codeProviderParseFailed:
		return newRelayUpstreamError(http.StatusBadGateway, "api_error", "upstream_error", relayErrorMessage(payload, defaultUpstreamMessage))
	default:
		return newRelayUpstreamError(http.StatusInternalServerError, "api_error", "internal_error", relayErrorMessage(payload, defaultInternalMessage))
	}
}

// classifyUpstreamServiceFailure 依据上游 HTTP 状态码把服务失败映射为客户端可见语义。
func classifyUpstreamServiceFailure(payload *types.ErrorPayload) *relayError {
	message := relayErrorMessage(payload, defaultUpstreamMessage)
	status, ok := relayUpstreamStatusCode(payload)
	if !ok {
		return newRelayUpstreamError(http.StatusBadGateway, "api_error", "upstream_error", message)
	}
	switch status {
	case http.StatusTooManyRequests:
		return newRelayUpstreamError(http.StatusTooManyRequests, "rate_limit_error", "", message)
	case http.StatusBadRequest:
		return newRelayUpstreamError(http.StatusBadRequest, "invalid_request_error", "", message)
	default:
		return newRelayUpstreamError(http.StatusBadGateway, "api_error", "upstream_error", message)
	}
}

func relayPayloadCode(payload *types.ErrorPayload) string {
	if payload == nil {
		return ""
	}
	return strings.TrimSpace(payload.Code)
}

func relayErrorMessage(payload *types.ErrorPayload, fallback string) string {
	if payload != nil {
		if message := strings.TrimSpace(payload.Message); message != "" {
			return message
		}
	}
	return fallback
}

// relayUpstreamStatusCode 在错误负载树中查找上游 HTTP 状态码：
// provider.service_failed 自带 Details.statusCode，模型组兜底耗尽的并列原因里也可找到。
func relayUpstreamStatusCode(payload *types.ErrorPayload) (int, bool) {
	status := 0
	found := apperrors.Walk(payload, func(item *types.ErrorPayload) bool {
		value, ok := relayStatusCodeFromDetails(item.Details)
		if !ok {
			return false
		}
		status = value
		return true
	})
	return status, found
}

func relayStatusCodeFromDetails(details any) (int, bool) {
	fields, ok := details.(map[string]any)
	if !ok {
		return 0, false
	}
	switch value := fields["statusCode"].(type) {
	case int:
		return value, true
	case int64:
		return int(value), true
	case float64:
		return int(value), true
	case json.Number:
		parsed, err := strconv.Atoi(value.String())
		return parsed, err == nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		return parsed, err == nil
	default:
		return 0, false
	}
}

type openAIErrorBody struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Code    *string `json:"code"`
}

type openAIErrorResponse struct {
	Error openAIErrorBody `json:"error"`
}

type anthropicErrorBody struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type anthropicErrorResponse struct {
	Type  string             `json:"type"`
	Error anthropicErrorBody `json:"error"`
}

// writeOpenAIError 以 OpenAI 错误格式输出统一分类后的错误。
func writeOpenAIError(w http.ResponseWriter, err error) {
	re := classifyRelayError(err)
	writeRelayJSON(w, re.HTTPStatus, openAIErrorResponse{Error: openAIErrorBody{
		Message: re.Message,
		Type:    re.ErrorType,
		Code:    relayErrorCode(re.Code),
	}})
}

// writeAnthropicError 以 Anthropic 错误格式输出统一分类后的错误。
func writeAnthropicError(w http.ResponseWriter, err error) {
	re := classifyRelayError(err)
	writeRelayJSON(w, re.HTTPStatus, anthropicErrorResponse{
		Type: "error",
		Error: anthropicErrorBody{
			Type:    re.ErrorType,
			Message: re.Message,
		},
	})
}

// WriteOpenAIAuthError 输出 OpenAI 风格的 401 鉴权错误，供网关鉴权层复用。
func WriteOpenAIAuthError(w http.ResponseWriter, message string) {
	writeOpenAIError(w, newRelayUpstreamError(http.StatusUnauthorized, "authentication_error", "invalid_api_key", relayAuthMessage(message)))
}

// WriteAnthropicAuthError 输出 Anthropic 风格的 401 鉴权错误，供网关鉴权层复用。
func WriteAnthropicAuthError(w http.ResponseWriter, message string) {
	writeAnthropicError(w, newRelayUpstreamError(http.StatusUnauthorized, "authentication_error", "", relayAuthMessage(message)))
}

func relayAuthMessage(message string) string {
	if trimmed := strings.TrimSpace(message); trimmed != "" {
		return trimmed
	}
	return "authentication failed"
}

// writeRelayJSON 是中转子系统统一的 JSON 响应出口。
func writeRelayJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func relayErrorCode(code string) *string {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
