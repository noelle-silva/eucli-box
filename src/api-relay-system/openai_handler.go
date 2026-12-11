package apirelay

import "net/http"

// HandleOpenAIChatCompletions 是 OpenAI 兼容对话端点的占位实现，
// 由后续任务替换为完整的请求转换与响应组装。
func (s *system) HandleOpenAIChatCompletions(w http.ResponseWriter, _ *http.Request) {
	writeOpenAIError(w, newRelayUpstreamError(
		http.StatusNotImplemented,
		"api_error",
		"not_implemented",
		"OpenAI chat completions endpoint is not implemented yet",
	))
}
