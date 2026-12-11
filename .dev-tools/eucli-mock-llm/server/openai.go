package server

import "net/http"

// handleOpenAIListModels 是 GET /openai/v1/models 的占位实现，
// 由 T03b 替换为完整的 OpenAI 协议实现。
func (s *Server) handleOpenAIListModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"error": "openai models endpoint not implemented",
	})
}

// handleOpenAIChatCompletions 是 OpenAI Chat Completions 端点的占位实现，
// 由 T03b 替换为完整的 OpenAI 协议实现。
func (s *Server) handleOpenAIChatCompletions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"error": "openai chat completions endpoint not implemented",
	})
}
