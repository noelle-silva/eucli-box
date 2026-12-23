package websearch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	providerKindTavily    = "tavily"
	providerKindAnySearch = "anysearch"
	providerKindZhihu     = "zhihu"

	zhihuSearchTypeSite   = "zhihu_search"
	zhihuSearchTypeGlobal = "global_search"
)

type Config struct {
	DefaultProvider             string           `json:"defaultProvider"`
	AllowModelProviderSelection bool             `json:"allowModelProviderSelection"`
	Providers                   []ProviderConfig `json:"providers"`
	Limits                      LimitsConfig     `json:"limits"`
}

type ProviderConfig struct {
	ID                   string            `json:"id"`
	Kind                 string            `json:"kind"`
	Enabled              bool              `json:"enabled"`
	Endpoint             string            `json:"endpoint"`
	Endpoints            map[string]string `json:"endpoints,omitempty"`
	APIKeyEnv            string            `json:"apiKeyEnv,omitempty"`
	APIKeyUserConfig     string            `json:"apiKeyUserConfig,omitempty"`
	AnonymousAllowed     bool              `json:"anonymousAllowed,omitempty"`
	MaxResults           int               `json:"maxResults"`
	SearchTypeMaxResults map[string]int    `json:"searchTypeMaxResults,omitempty"`
}

type LimitsConfig struct {
	DefaultMaxResults int `json:"defaultMaxResults"`
	MaxResults        int `json:"maxResults"`
	MaxOutputChars    int `json:"maxOutputChars"`
}

func loadConfig(toolDirectory string) (Config, error) {
	if strings.TrimSpace(toolDirectory) == "" {
		return Config{}, fmt.Errorf("toolDirectory is required")
	}
	payload, err := os.ReadFile(filepath.Join(toolDirectory, "config.json"))
	if err != nil {
		return Config{}, fmt.Errorf("read config.json: %w", err)
	}
	var config Config
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("decode config.json: %w", err)
	}
	return normalizeConfig(config)
}

func normalizeConfig(config Config) (Config, error) {
	defaultProvider := strings.TrimSpace(config.DefaultProvider)
	if defaultProvider == "" {
		return Config{}, fmt.Errorf("defaultProvider is required")
	}
	if err := validateLimitsConfig(config.Limits); err != nil {
		return Config{}, err
	}
	seen := map[string]struct{}{}
	defaultEnabled := false
	for index := range config.Providers {
		provider := &config.Providers[index]
		if err := normalizeProviderConfig(provider, config.Limits, seen); err != nil {
			return Config{}, err
		}
		if provider.ID == defaultProvider && provider.Enabled {
			defaultEnabled = true
		}
	}
	if !defaultEnabled {
		return Config{}, fmt.Errorf("defaultProvider %q must exist and be enabled", defaultProvider)
	}
	return config, nil
}

func validateLimitsConfig(limits LimitsConfig) error {
	if limits.DefaultMaxResults <= 0 {
		return fmt.Errorf("limits.defaultMaxResults must be greater than zero")
	}
	if limits.MaxResults < limits.DefaultMaxResults {
		return fmt.Errorf("limits.maxResults must be greater than or equal to limits.defaultMaxResults")
	}
	if limits.MaxOutputChars <= 0 {
		return fmt.Errorf("limits.maxOutputChars must be greater than zero")
	}
	return nil
}

func normalizeProviderConfig(provider *ProviderConfig, limits LimitsConfig, seen map[string]struct{}) error {
	provider.ID = strings.TrimSpace(provider.ID)
	provider.Kind = strings.TrimSpace(provider.Kind)
	provider.Endpoint = strings.TrimSpace(provider.Endpoint)
	if provider.ID == "" {
		return fmt.Errorf("provider id is required")
	}
	if _, ok := seen[provider.ID]; ok {
		return fmt.Errorf("duplicate provider id %q", provider.ID)
	}
	seen[provider.ID] = struct{}{}
	if !isSupportedProviderKind(provider.Kind) {
		return fmt.Errorf("provider %q kind %q is unsupported", provider.ID, provider.Kind)
	}
	if err := validateEndpoint(provider.ID, provider.Endpoint); err != nil {
		return err
	}
	if provider.MaxResults <= 0 {
		provider.MaxResults = limits.MaxResults
	}
	if provider.MaxResults > limits.MaxResults {
		return fmt.Errorf("provider %q maxResults exceeds limits.maxResults", provider.ID)
	}
	if requiresAPIKeySource(provider.Kind) && strings.TrimSpace(provider.APIKeyEnv) == "" && strings.TrimSpace(provider.APIKeyUserConfig) == "" {
		return fmt.Errorf("provider %q must declare an API key source", provider.ID)
	}
	if provider.Kind == providerKindZhihu {
		return normalizeZhihuProvider(provider)
	}
	return nil
}

func isSupportedProviderKind(kind string) bool {
	return kind == providerKindTavily || kind == providerKindAnySearch || kind == providerKindZhihu
}

func requiresAPIKeySource(kind string) bool {
	return kind == providerKindTavily || kind == providerKindZhihu
}

func normalizeZhihuProvider(provider *ProviderConfig) error {
	if provider.Endpoints == nil {
		return fmt.Errorf("provider %q endpoints are required", provider.ID)
	}
	for _, searchType := range []string{zhihuSearchTypeSite, zhihuSearchTypeGlobal} {
		endpoint := strings.TrimSpace(provider.Endpoints[searchType])
		if endpoint == "" {
			return fmt.Errorf("provider %q endpoint %q is required", provider.ID, searchType)
		}
		if err := validateZhihuEndpoint(provider.ID, searchType, endpoint); err != nil {
			return err
		}
		provider.Endpoints[searchType] = endpoint
	}
	if provider.SearchTypeMaxResults == nil {
		provider.SearchTypeMaxResults = map[string]int{}
	}
	defaults := map[string]int{
		zhihuSearchTypeSite:   minInt(10, provider.MaxResults),
		zhihuSearchTypeGlobal: minInt(20, provider.MaxResults),
	}
	for searchType, fallback := range defaults {
		limit := provider.SearchTypeMaxResults[searchType]
		if limit == 0 {
			limit = fallback
		}
		if limit <= 0 || limit > provider.MaxResults {
			return fmt.Errorf("provider %q searchTypeMaxResults[%q] must be between 1 and %d", provider.ID, searchType, provider.MaxResults)
		}
		provider.SearchTypeMaxResults[searchType] = limit
	}
	return nil
}

func validateZhihuEndpoint(providerID string, searchType string, endpoint string) error {
	if isAbsoluteURL(endpoint) {
		return validateEndpoint(providerID+" "+searchType, endpoint)
	}
	if !strings.HasPrefix(endpoint, "/") {
		return fmt.Errorf("provider %q endpoint %q must be absolute URL or absolute path", providerID, searchType)
	}
	return nil
}

func isAbsoluteURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme != "" && parsed.Host != ""
}

func minInt(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

func validateEndpoint(providerID string, endpoint string) error {
	if endpoint == "" {
		return fmt.Errorf("provider %q endpoint is required", providerID)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("provider %q endpoint must be an absolute URL", providerID)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("provider %q endpoint must use http or https", providerID)
	}
	return nil
}

func selectProvider(config Config, requestedProvider string) (ProviderConfig, error) {
	providerID := strings.TrimSpace(requestedProvider)
	if providerID == "" {
		providerID = strings.TrimSpace(config.DefaultProvider)
	} else if !config.AllowModelProviderSelection && providerID != strings.TrimSpace(config.DefaultProvider) {
		return ProviderConfig{}, fmt.Errorf("provider selection is disabled")
	}
	for _, provider := range config.Providers {
		if provider.ID != providerID {
			continue
		}
		if !provider.Enabled {
			return ProviderConfig{}, fmt.Errorf("provider %q is disabled", providerID)
		}
		return provider, nil
	}
	return ProviderConfig{}, fmt.Errorf("provider %q is not configured", providerID)
}

func effectiveProviderName(config Config, requestedProvider string) string {
	requestedProvider = strings.TrimSpace(requestedProvider)
	if requestedProvider != "" {
		return requestedProvider
	}
	return config.DefaultProvider
}
