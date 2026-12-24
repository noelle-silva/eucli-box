package modelprovider

import (
	"context"
	"time"

	"eucli-box/pkg/types"
)

func (s *system) RefreshModels(ctx context.Context, providerID string) ([]types.ModelInfo, error) {
	provider, err := s.LoadProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	requestConfig, err := s.modelRequestConfig(ctx)
	if err != nil {
		return nil, err
	}
	timeout := timeoutFromMs(requestConfig.ListModelsTimeoutMs)

	var models []types.ModelInfo
	switch provider.ConnectionMode {
	case types.ProviderConnectionModeAPI:
		requestProvider, err := s.providerWithSelectedKey(provider)
		if err != nil {
			return nil, err
		}
		adapter, err := adapterFor(provider.Protocol)
		if err != nil {
			return nil, err
		}
		req, err := adapter.BuildListModelsRequest(requestProvider, int64(timeout))
		if err != nil {
			return nil, err
		}
		response, err := s.network.Do(ctx, req)
		if err != nil {
			return nil, providerNetworkFailed("failed to request provider model list", err)
		}
		models, err = adapter.ParseListModelsResponse(response)
		if err != nil {
			return nil, err
		}
	case types.ProviderConnectionModePlugin:
		if s.plugins == nil {
			return nil, providerInvalid("provider plugin system is not configured", nil)
		}
		models, err = s.plugins.ListModels(ctx, provider.PluginID, provider.ID, provider.PluginConfig, timeout)
		if err != nil {
			return nil, providerNetworkFailed("failed to request provider plugin model list", err)
		}
	default:
		return nil, providerInvalid("provider connectionMode must be api or provider_plugin", nil)
	}

	provider.Models = models
	provider.UpdatedAt = time.Now().UTC()
	if err := s.storage.SaveProvider(ctx, provider); err != nil {
		return nil, providerStorageFailed("failed to save refreshed model list", err)
	}
	return models, nil
}
