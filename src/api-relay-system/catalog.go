package apirelay

import (
	"context"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

// ExposedModel 是模型目录里的一条对外可引用模型：
// ID 是客户端请求中使用的完整暴露身份，Coordinate 是发往内核的精确定位坐标。
type ExposedModel struct {
	ID         string
	OwnedBy    string
	Kind       string // types.ModelCoordinateKindGroup 或 types.ModelCoordinateKindProvider
	Coordinate types.ModelCoordinate
	CreatedAt  time.Time
}

// ListModels 返回完整暴露目录：模型组模型在前，供应商已登记模型在后。
func (s *system) ListModels(ctx context.Context) ([]ExposedModel, error) {
	groups, err := s.providers.LoadModelGroups(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]ExposedModel, 0)
	for _, group := range groups {
		models = append(models, s.exposedGroupModels(group)...)
	}
	summaries, err := s.providers.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, summary := range summaries {
		provider, err := s.providers.LoadProvider(ctx, summary.ID)
		if err != nil {
			return nil, err
		}
		models = append(models, s.exposedProviderModels(provider)...)
	}
	return models, nil
}

// ResolveModel 按精确字符串在当前目录中匹配暴露模型。
// 禁止按 "/" 切分：注册模型 ID 本身可能包含 "/" 或 ":"。
func (s *system) ResolveModel(ctx context.Context, modelID string) (ExposedModel, error) {
	target := strings.TrimSpace(modelID)
	if target == "" {
		return ExposedModel{}, newRelayInvalidError("model is required", "invalid_request_error", "missing_model")
	}
	models, err := s.ListModels(ctx)
	if err != nil {
		return ExposedModel{}, err
	}
	for _, model := range models {
		if model.ID == target {
			return model, nil
		}
	}
	return ExposedModel{}, newRelayNotFoundError("model not found: "+target, "model_not_found")
}

// exposedGroupModels 把单个模型组展开成目录条目；空名称组与空成员模型不暴露。
func (s *system) exposedGroupModels(group types.ModelGroup) []ExposedModel {
	groupName := strings.TrimSpace(group.Name)
	if groupName == "" {
		return nil
	}
	models := make([]ExposedModel, 0, len(group.Models))
	for _, model := range group.Models {
		modelID := strings.TrimSpace(model.ID)
		if modelID == "" || len(model.Members) == 0 {
			continue
		}
		models = append(models, ExposedModel{
			ID:      "group/" + groupName + "/" + modelID,
			OwnedBy: "group:" + groupName,
			Kind:    types.ModelCoordinateKindGroup,
			Coordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: group.ID,
				ModelID: model.ID,
			},
			CreatedAt: s.firstNonZeroTime(model.CreatedAt, group.CreatedAt),
		})
	}
	return models
}

// exposedProviderModels 把单个供应商的已登记模型展开成目录条目。
// 只暴露 RegisteredModels：未登记的原始刷新列表不是对外引用身份。
func (s *system) exposedProviderModels(provider types.Provider) []ExposedModel {
	providerName := strings.TrimSpace(provider.Name)
	if providerName == "" {
		return nil
	}
	models := make([]ExposedModel, 0, len(provider.RegisteredModels))
	for _, registered := range provider.RegisteredModels {
		modelID := strings.TrimSpace(registered.ID)
		if modelID == "" || strings.TrimSpace(registered.SourceModelID) == "" {
			continue
		}
		models = append(models, ExposedModel{
			ID:      "provider/" + providerName + "/" + modelID,
			OwnedBy: "provider:" + providerName,
			Kind:    types.ModelCoordinateKindProvider,
			Coordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   provider.ID,
				ProviderName: provider.Name,
				ModelID:      registered.ID,
			},
			CreatedAt: s.firstNonZeroTime(registered.CreatedAt, provider.CreatedAt),
		})
	}
	return models
}

// firstNonZeroTime 依次取第一个非零时间；全部为零时回退到系统当前时间。
func (s *system) firstNonZeroTime(candidates ...time.Time) time.Time {
	for _, candidate := range candidates {
		if !candidate.IsZero() {
			return candidate
		}
	}
	return s.now()
}
