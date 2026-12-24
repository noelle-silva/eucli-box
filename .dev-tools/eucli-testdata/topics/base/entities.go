package base

import (
	"time"

	"eucli-box/pkg/types"
)

func baseProvider(now time.Time) types.Provider {
	return types.Provider{
		ID:             providerID,
		Name:           "测试基底供应商",
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        "http://127.0.0.1:18080/v1",
		Protocol:       types.ProviderProtocolOpenAI,
		APIKeyStrategy: types.RotationStrategySequential,
		APIKeys: []types.ProviderAPIKey{{
			ID:        apiKeyID,
			Name:      "测试占位密钥",
			Key:       "sk-testdata-placeholder",
			Enabled:   true,
			Weight:    1,
			CreatedAt: now,
			UpdatedAt: now,
		}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:            modelID,
			SourceModelID: modelID,
			CreatedAt:     now,
			UpdatedAt:     now,
		}},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func baseModelGroup(now time.Time) types.ModelGroup {
	return types.ModelGroup{
		ID:   modelGroupID,
		Name: "测试默认模型组",
		Models: []types.ModelGroupModel{{
			ID:       modelID,
			Strategy: types.RotationStrategySequential,
			Members: []types.ModelGroupMember{{
				ProviderID: providerID,
				ModelID:    modelID,
				Weight:     1,
			}},
			CreatedAt: now,
			UpdatedAt: now,
		}},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func baseRole(now time.Time) types.Role {
	coordinate := types.ModelCoordinate{
		Kind:       types.ModelCoordinateKindProvider,
		ProviderID: providerID,
		ModelID:    modelID,
	}
	candidateID := types.ModelCandidateKey(coordinate)
	temperatureEnabled := true
	return types.Role{
		ID:          roleID,
		Name:        "测试基底角色",
		Description: "eucli-testdata 必备基底角色，用于验证最小可启动态。",
		Prompts: []types.PromptMessage{{
			ID:        promptID,
			Role:      "system",
			Content:   "你是 eucli-box 的测试基底角色，请用简洁中文回答。",
			Order:     0,
			CreatedAt: now,
			UpdatedAt: now,
		}},
		ModelConfig: types.ModelConfig{
			Candidates: []types.RoleModelCandidate{{
				ID:         candidateID,
				Coordinate: coordinate,
			}},
			DefaultCandidateID: candidateID,
			Temperature:        0.7,
			TemperatureEnabled: &temperatureEnabled,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
}
