package apirelay

import (
	"net/http"
	"strings"
	"time"
)

// HandleListModels 提供 GET /v1/models：同一端点按请求头自动兼容
// OpenAI 与 Anthropic 两种列表格式。
func (s *system) HandleListModels(w http.ResponseWriter, r *http.Request) {
	anthropicStyle := isAnthropicModelsRequest(r)
	models, err := s.ListModels(r.Context())
	if err != nil {
		writeModelsError(w, anthropicStyle, err)
		return
	}
	if anthropicStyle {
		writeRelayJSON(w, http.StatusOK, anthropicModelsResponse(models))
		return
	}
	writeRelayJSON(w, http.StatusOK, openAIModelsResponse(models))
}

func writeModelsError(w http.ResponseWriter, anthropicStyle bool, err error) {
	if anthropicStyle {
		writeAnthropicError(w, err)
		return
	}
	writeOpenAIError(w, err)
}

// isAnthropicModelsRequest 以 anthropic-version 请求头判定客户端风格。
func isAnthropicModelsRequest(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("anthropic-version")) != ""
}

type openAIModelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type openAIModelsListResponse struct {
	Object string             `json:"object"`
	Data   []openAIModelEntry `json:"data"`
}

func openAIModelsResponse(models []ExposedModel) openAIModelsListResponse {
	data := make([]openAIModelEntry, 0, len(models))
	for _, model := range models {
		data = append(data, openAIModelEntry{
			ID:      model.ID,
			Object:  "model",
			Created: model.CreatedAt.Unix(),
			OwnedBy: model.OwnedBy,
		})
	}
	return openAIModelsListResponse{Object: "list", Data: data}
}

type anthropicModelEntry struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

type anthropicModelsListResponse struct {
	Data    []anthropicModelEntry `json:"data"`
	HasMore bool                  `json:"has_more"`
	FirstID *string               `json:"first_id"`
	LastID  *string               `json:"last_id"`
}

func anthropicModelsResponse(models []ExposedModel) anthropicModelsListResponse {
	data := make([]anthropicModelEntry, 0, len(models))
	for _, model := range models {
		data = append(data, anthropicModelEntry{
			ID:          model.ID,
			Type:        "model",
			DisplayName: model.ID,
			CreatedAt:   model.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	response := anthropicModelsListResponse{Data: data, HasMore: false}
	if len(data) > 0 {
		first := data[0].ID
		last := data[len(data)-1].ID
		response.FirstID = &first
		response.LastID = &last
	}
	return response
}
