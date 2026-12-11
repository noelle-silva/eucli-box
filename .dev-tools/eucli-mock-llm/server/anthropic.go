package server

import "net/http"

// handleAnthropicListModels 是 GET /anthropic/v1/models 的占位实现，
// 由 T03c 替换为完整的 Anthropic 协议实现。
func (s *Server) handleAnthropicListModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"error": "anthropic models endpoint not implemented",
	})
}

// handleAnthropicMessages 是 Anthropic Messages 端点的占位实现，
// 由 T03c 替换为完整的 Anthropic 协议实现。
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"error": "anthropic messages endpoint not implemented",
	})
}
