package apirelay

import "net/http"

// HandleAnthropicMessages 是 Anthropic Messages 端点的占位实现，
// 由后续任务替换为完整的请求转换与响应组装。
func (s *system) HandleAnthropicMessages(w http.ResponseWriter, _ *http.Request) {
	writeAnthropicError(w, newRelayUpstreamError(
		http.StatusNotImplemented,
		"api_error",
		"not_implemented",
		"Anthropic messages endpoint is not implemented yet",
	))
}
