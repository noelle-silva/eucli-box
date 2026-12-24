package modelprovider

import (
	"context"
	"net/url"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

func (s *system) SaveProvider(ctx context.Context, provider types.Provider) error {
	provider = normalizeProvider(provider)
	var err error
	if provider.ConnectionMode == types.ProviderConnectionModePlugin {
		provider, err = s.preparePluginProvider(ctx, provider)
		if err != nil {
			return err
		}
	}
	if err := validateProvider(provider); err != nil {
		return err
	}
	providers, err := s.storage.ListProviders(ctx)
	if err != nil {
		return providerStorageFailed("failed to list providers for name uniqueness check", err)
	}
	for _, p := range providers {
		if p.Name == provider.Name && p.ID != provider.ID {
			return providerInvalid("provider name already exists", nil)
		}
	}
	now := time.Now().UTC()
	if provider.CreatedAt.IsZero() {
		provider.CreatedAt = now
	}
	provider.UpdatedAt = now
	if err := s.storage.SaveProvider(ctx, provider); err != nil {
		return providerStorageFailed("failed to save provider", err)
	}
	return nil
}

func (s *system) LoadProvider(ctx context.Context, providerID string) (types.Provider, error) {
	if strings.TrimSpace(providerID) == "" {
		return types.Provider{}, providerInvalid("provider id is required", nil)
	}
	provider, err := s.storage.LoadProvider(ctx, providerID)
	if err != nil {
		return types.Provider{}, providerNotFound("failed to load provider", err)
	}
	return normalizeProvider(provider), nil
}

func (s *system) ListProviders(ctx context.Context) ([]types.ProviderSummary, error) {
	providers, err := s.storage.ListProviders(ctx)
	if err != nil {
		return nil, providerStorageFailed("failed to list providers", err)
	}
	return providers, nil
}

func (s *system) ReorderProviders(ctx context.Context, providerIDs []string) error {
	if err := s.storage.ReorderProviders(ctx, providerIDs); err != nil {
		return providerStorageFailed("failed to reorder providers", err)
	}
	return nil
}

func (s *system) DeleteProvider(ctx context.Context, providerID string) error {
	if strings.TrimSpace(providerID) == "" {
		return providerInvalid("provider id is required", nil)
	}
	var existing types.Provider
	var loaded bool
	if loadedProvider, err := s.storage.LoadProvider(ctx, providerID); err == nil {
		existing = loadedProvider
		loaded = true
	}
	if err := s.storage.DeleteProvider(ctx, providerID); err != nil {
		return providerStorageFailed("failed to delete provider", err)
	}
	if loaded && existing.ConnectionMode == types.ProviderConnectionModePlugin && s.plugins != nil && strings.TrimSpace(existing.PluginID) != "" {
		_ = s.plugins.CleanupInstanceData(ctx, existing.PluginID, existing.ID)
	}
	return nil
}

func (s *system) preparePluginProvider(ctx context.Context, provider types.Provider) (types.Provider, error) {
	if s.plugins == nil {
		return provider, providerInvalid("provider plugin system is not configured", nil)
	}
	if strings.TrimSpace(provider.PluginID) == "" {
		return provider, providerInvalid("provider pluginId is required", nil)
	}
	pluginView, err := s.plugins.LoadPlugin(ctx, provider.PluginID)
	if err != nil {
		return provider, providerInvalid("provider plugin was not found", err)
	}
	if pluginView.Status != types.ProviderPluginStatusActive {
		return provider, providerInvalid("provider plugin is unavailable", nil)
	}
	if err := s.plugins.ValidateInstanceConfig(ctx, provider.PluginID, provider.PluginConfig); err != nil {
		return provider, providerInvalid("provider plugin config is invalid", err)
	}
	if provider.Protocol == "" {
		provider.Protocol = pluginView.DefaultProtocol
	}
	return provider, nil
}

func validateProvider(provider types.Provider) error {
	if strings.TrimSpace(provider.ID) == "" {
		return providerInvalid("provider id is required", nil)
	}
	if strings.TrimSpace(provider.Name) == "" {
		return providerInvalid("provider name is required", nil)
	}
	switch provider.ConnectionMode {
	case types.ProviderConnectionModeAPI:
		if err := validateAPIProvider(provider); err != nil {
			return err
		}
	case types.ProviderConnectionModePlugin:
		if err := validatePluginProvider(provider); err != nil {
			return err
		}
	default:
		return providerInvalid("provider connectionMode must be api or provider_plugin", nil)
	}
	return validateRegisteredModels(provider.RegisteredModels)
}

func validateAPIProvider(provider types.Provider) error {
	if strings.TrimSpace(provider.PluginID) != "" {
		return providerInvalid("api provider cannot declare pluginId", nil)
	}
	if strings.TrimSpace(provider.BaseURL) == "" {
		return providerInvalid("provider base url is required", nil)
	}
	parsed, err := url.ParseRequestURI(provider.BaseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return providerInvalid("provider base url is invalid", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return providerInvalid("provider base url must use http or https", nil)
	}
	if _, err := adapterFor(provider.Protocol); err != nil {
		return err
	}
	return validateProviderAPIKeys(provider.APIKeys)
}

func validateProviderAPIKeys(keys []types.ProviderAPIKey) error {
	if len(keys) == 0 {
		return providerInvalid("provider api key is required", nil)
	}
	seenKeyIDs := make(map[string]struct{}, len(keys))
	seenKeyNames := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if strings.TrimSpace(key.ID) == "" {
			return providerInvalid("provider api key id is required", nil)
		}
		if strings.TrimSpace(key.Name) == "" {
			return providerInvalid("provider api key name is required", nil)
		}
		if strings.TrimSpace(key.Key) == "" {
			return providerInvalid("provider api key value is required", nil)
		}
		if _, ok := seenKeyIDs[key.ID]; ok {
			return providerInvalid("provider api key id must be unique", nil)
		}
		if _, ok := seenKeyNames[key.Name]; ok {
			return providerInvalid("provider api key name must be unique", nil)
		}
		seenKeyIDs[key.ID] = struct{}{}
		seenKeyNames[key.Name] = struct{}{}
	}
	return nil
}

func validatePluginProvider(provider types.Provider) error {
	if strings.TrimSpace(provider.PluginID) == "" {
		return providerInvalid("provider pluginId is required", nil)
	}
	if provider.Protocol == "" {
		return nil
	}
	_, err := adapterFor(provider.Protocol)
	return err
}

func validateRegisteredModels(models []types.ProviderRegisteredModel) error {
	seenModelIDs := make(map[string]struct{}, len(models))
	for _, model := range models {
		if strings.TrimSpace(model.ID) == "" {
			return providerInvalid("registered model id is required", nil)
		}
		if strings.TrimSpace(model.SourceModelID) == "" {
			return providerInvalid("registered model sourceModelId is required", nil)
		}
		if _, ok := seenModelIDs[model.ID]; ok {
			return providerInvalid("registered model id must be unique", nil)
		}
		if model.Protocol != "" {
			if _, err := adapterFor(model.Protocol); err != nil {
				return err
			}
		}
		if model.SupportsReasoning && !types.IsReasoningEffort(model.DefaultReasoningEffort) {
			return providerInvalid("registered model defaultReasoningEffort is invalid", nil)
		}
		seenModelIDs[model.ID] = struct{}{}
	}
	return nil
}

func normalizeProvider(provider types.Provider) types.Provider {
	now := time.Now().UTC()
	provider.ID = strings.TrimSpace(provider.ID)
	provider.Name = strings.TrimSpace(provider.Name)
	provider.ConnectionMode = types.ProviderConnectionMode(strings.TrimSpace(string(provider.ConnectionMode)))
	provider.PluginID = strings.TrimSpace(provider.PluginID)
	provider.BaseURL = normalizeBaseURL(provider.BaseURL)
	provider.Key = strings.TrimSpace(provider.Key)

	if provider.ConnectionMode == types.ProviderConnectionModePlugin {
		provider = normalizePluginConnectionFields(provider)
	} else {
		provider = normalizeAPIConnectionFields(provider, now)
	}

	models := make([]types.ModelInfo, 0, len(provider.Models))
	for _, model := range provider.Models {
		model.ID = strings.TrimSpace(model.ID)
		model.Name = strings.TrimSpace(model.Name)
		model.Protocol = types.ProviderProtocol(strings.TrimSpace(string(model.Protocol)))
		if model.ID == "" {
			continue
		}
		if model.Name == "" {
			model.Name = model.ID
		}
		models = append(models, model)
	}
	provider.Models = models

	registered := make([]types.ProviderRegisteredModel, 0, len(provider.RegisteredModels))
	for _, model := range provider.RegisteredModels {
		model.ID = strings.TrimSpace(model.ID)
		model.SourceModelID = strings.TrimSpace(model.SourceModelID)
		model.Protocol = types.ProviderProtocol(strings.TrimSpace(string(model.Protocol)))
		if model.SupportsReasoning {
			model.DefaultReasoningEffort = types.NormalizeReasoningEffort(model.DefaultReasoningEffort, types.DefaultReasoningEffort)
		} else {
			model.DefaultReasoningEffort = ""
		}
		if model.CreatedAt.IsZero() {
			model.CreatedAt = now
		}
		if model.UpdatedAt.IsZero() {
			model.UpdatedAt = model.CreatedAt
		}
		registered = append(registered, model)
	}
	provider.RegisteredModels = registered
	return provider
}

func normalizePluginConnectionFields(provider types.Provider) types.Provider {
	provider.BaseURL = ""
	provider.Key = ""
	provider.APIKeyStrategy = ""
	provider.APIKeys = nil
	if len(provider.PluginConfig) == 0 {
		provider.PluginConfig = nil
		return provider
	}
	copied := make(map[string]any, len(provider.PluginConfig))
	for k, v := range provider.PluginConfig {
		copied[k] = v
	}
	provider.PluginConfig = copied
	return provider
}

func normalizeAPIConnectionFields(provider types.Provider, now time.Time) types.Provider {
	provider.PluginID = ""
	provider.PluginConfig = nil
	provider.APIKeyStrategy = normalizeRotationStrategy(provider.APIKeyStrategy)
	apiKeys := make([]types.ProviderAPIKey, 0, len(provider.APIKeys)+1)
	if len(provider.APIKeys) == 0 && provider.Key != "" {
		apiKeys = append(apiKeys, types.ProviderAPIKey{ID: "legacy", Name: "默认 Key", Key: provider.Key, Enabled: true, Weight: 1, CreatedAt: now, UpdatedAt: now})
	}
	for _, key := range provider.APIKeys {
		key.ID = strings.TrimSpace(key.ID)
		key.Name = strings.TrimSpace(key.Name)
		key.Key = strings.TrimSpace(key.Key)
		key.Weight = positiveWeight(key.Weight)
		if key.CreatedAt.IsZero() {
			key.CreatedAt = now
		}
		if key.UpdatedAt.IsZero() {
			key.UpdatedAt = key.CreatedAt
		}
		apiKeys = append(apiKeys, key)
	}
	provider.APIKeys = apiKeys
	provider.Key = ""
	return provider
}

func (s *system) providerWithSelectedKey(provider types.Provider) (types.Provider, error) {
	provider = normalizeProvider(provider)
	candidates := make([]types.ProviderAPIKey, 0, len(provider.APIKeys))
	weights := make([]int, 0, len(provider.APIKeys))
	for _, key := range provider.APIKeys {
		if !key.Enabled {
			continue
		}
		if strings.TrimSpace(key.Key) == "" {
			return types.Provider{}, providerInvalid("enabled provider api key is empty", nil)
		}
		candidates = append(candidates, key)
		weights = append(weights, key.Weight)
	}
	if len(candidates) == 0 {
		return types.Provider{}, providerInvalid("provider has no enabled api key", nil)
	}
	index, err := s.pickProviderKeyIndex(provider.ID, provider.APIKeyStrategy, weights)
	if err != nil {
		return types.Provider{}, err
	}
	provider.Key = candidates[index].Key
	return provider, nil
}
