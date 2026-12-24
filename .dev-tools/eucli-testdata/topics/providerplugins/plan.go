package providerplugins

import (
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

const (
	pluginIDZen      = "td-plugin-zen"
	pluginIDDual     = "td-plugin-dual"
	pluginIDDisabled = "td-plugin-disabled"

	suffixProviderAPI        = "provider-dual-api"
	suffixProviderPluginZen  = "provider-plugin-zen"
	suffixProviderPluginDual = "provider-plugin-dual"

	suffixModelAPI        = "model-dual-api-gpt"
	suffixModelZen        = "model-plugin-zen-flash"
	suffixModelDualOpenAI = "model-plugin-dual-deepseek"
	suffixModelDualClaude = "model-plugin-dual-claude"
	suffixGroupDualMode   = "model-group-dual-mode"
)

type pluginRegistryEntry struct {
	PluginID  string
	Enabled   bool
	Manifest  types.ProviderPluginManifest
	Instances []pluginInstanceEntry
}

type pluginInstanceEntry struct {
	ProviderID    string `json:"providerId"`
	PluginID      string `json:"pluginId"`
	Region        string `json:"region"`
	Authenticated bool   `json:"authenticated"`
	AccountLabel  string `json:"accountLabel"`
	UpdatedAt     string `json:"updatedAt"`
}

type blueprint struct {
	providers   []types.Provider
	modelGroups []types.ModelGroup
	plugins     []pluginRegistryEntry
}

func buildBlueprint(bc *engine.BatchContext) *blueprint {
	prefix := "td-" + bc.BatchPrefix
	providers := buildDualModeProviders(prefix, bc.BatchPrefix, bc.BaseTime)
	modelGroups := buildDualModeModelGroups(prefix, bc.BatchPrefix, bc.BaseTime)
	plugins := buildPluginRegistryEntries(prefix, bc.BaseTime)
	return &blueprint{
		providers:   providers,
		modelGroups: modelGroups,
		plugins:     plugins,
	}
}

func stampAt(base time.Time, minutes int) time.Time {
	return base.Add(time.Duration(minutes) * time.Minute)
}

func buildDualModeProviders(prefix string, batchPrefix string, base time.Time) []types.Provider {
	apiAt := stampAt(base, 40)
	zenAt := stampAt(base, 41)
	dualAt := stampAt(base, 42)

	apiProvider := types.Provider{
		ID:             prefix + "-" + suffixProviderAPI,
		Name:           "双模基线 API 供应商 (" + batchPrefix + ")",
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        "https://api.dual-mode.example/v1",
		Protocol:       types.ProviderProtocolOpenAI,
		APIKeyStrategy: types.RotationStrategySequential,
		APIKeys: []types.ProviderAPIKey{{
			ID:        prefix + "-key-dual-api",
			Name:      "双模 API 占位密钥",
			Key:       "sk-testdata-dual-api-placeholder",
			Enabled:   true,
			Weight:    1,
			CreatedAt: apiAt,
			UpdatedAt: apiAt,
		}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:                     prefix + "-" + suffixModelAPI,
			SourceModelID:          "gpt-5.5-mini",
			Protocol:               types.ProviderProtocolOpenAI,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
			CreatedAt:              apiAt,
			UpdatedAt:              apiAt,
		}},
		CreatedAt: apiAt,
		UpdatedAt: apiAt,
	}

	zenProvider := types.Provider{
		ID:             prefix + "-" + suffixProviderPluginZen,
		Name:           "插件模式 OpenAI 供应商 (" + batchPrefix + ")",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       pluginIDZen,
		PluginConfig: map[string]any{
			"region": "cn",
			"tier":   "free",
		},
		Protocol: types.ProviderProtocolOpenAI,
		Models: []types.ModelInfo{{
			ID:                     "zen-flash-free",
			Name:                   "Zen Flash Free",
			Protocol:               types.ProviderProtocolOpenAI,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
		}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:                     prefix + "-" + suffixModelZen,
			SourceModelID:          "zen-flash-free",
			Protocol:               types.ProviderProtocolOpenAI,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
			CreatedAt:              zenAt,
			UpdatedAt:              zenAt,
		}},
		CreatedAt: zenAt,
		UpdatedAt: zenAt,
	}

	dualProvider := types.Provider{
		ID:             prefix + "-" + suffixProviderPluginDual,
		Name:           "插件模式双协议供应商 (" + batchPrefix + ")",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       pluginIDDual,
		PluginConfig: map[string]any{
			"edition":  "china",
			"freeOnly": false,
		},
		Protocol: types.ProviderProtocolOpenAI,
		Models: []types.ModelInfo{
			{
				ID:                     "dual-deepseek-v4",
				Name:                   "Dual DeepSeek V4",
				Protocol:               types.ProviderProtocolOpenAI,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
			},
			{
				ID:                     "dual-claude-sonnet",
				Name:                   "Dual Claude Sonnet",
				Protocol:               types.ProviderProtocolAnthropicLatest,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortHigh,
			},
		},
		RegisteredModels: []types.ProviderRegisteredModel{
			{
				ID:                     prefix + "-" + suffixModelDualOpenAI,
				SourceModelID:          "dual-deepseek-v4",
				Protocol:               types.ProviderProtocolOpenAI,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
				CreatedAt:              dualAt,
				UpdatedAt:              dualAt,
			},
			{
				ID:                     prefix + "-" + suffixModelDualClaude,
				SourceModelID:          "dual-claude-sonnet",
				Protocol:               types.ProviderProtocolAnthropicLatest,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortHigh,
				CreatedAt:              dualAt,
				UpdatedAt:              dualAt,
			},
		},
		CreatedAt: dualAt,
		UpdatedAt: dualAt,
	}

	return []types.Provider{apiProvider, zenProvider, dualProvider}
}

func buildDualModeModelGroups(prefix string, batchPrefix string, base time.Time) []types.ModelGroup {
	at := stampAt(base, 45)
	return []types.ModelGroup{{
		ID:   prefix + "-" + suffixGroupDualMode,
		Name: "双模混合兜底模型组 (" + batchPrefix + ")",
		Models: []types.ModelGroupModel{{
			ID:                     prefix + "-model-entry-dual-fallback",
			Strategy:               types.RotationStrategyFallback,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
			Members: []types.ModelGroupMember{
				{
					ProviderID: prefix + "-" + suffixProviderPluginZen,
					ModelID:    prefix + "-" + suffixModelZen,
					Weight:     1,
				},
				{
					ProviderID: prefix + "-" + suffixProviderAPI,
					ModelID:    prefix + "-" + suffixModelAPI,
					Weight:     1,
				},
			},
			CreatedAt: at,
			UpdatedAt: at,
		}},
		CreatedAt: at,
		UpdatedAt: at,
	}}
}

func buildPluginRegistryEntries(prefix string, base time.Time) []pluginRegistryEntry {
	stamp := stampAt(base, 45).UTC().Format(time.RFC3339)
	compat := types.EucliBoxCompatibility{
		MinimumVersion:          "0.1.41",
		MaximumVersionExclusive: "0.99.0",
	}
	return []pluginRegistryEntry{
		{
			PluginID: pluginIDZen,
			Enabled:  true,
			Manifest: types.ProviderPluginManifest{
				ProtocolVersion:       1,
				ID:                    pluginIDZen,
				Name:                  "Testdata Zen Plugin",
				Description:           "测试数据生成的免登录 OpenAI 协议供应商插件登记项",
				Version:               "1.0.0",
				EucliBoxCompatibility: compat,
				Hosting: types.ProviderPluginHosting{
					Start:         types.ProviderPluginStartLazy,
					Resident:      false,
					Restart:       types.ProviderPluginRestartNever,
					StopTimeoutMs: 3000,
				},
				Binaries: []types.ProviderPluginBinary{
					{GOOS: "windows", GOARCH: "amd64", Path: "bin/td-plugin-zen.exe"},
					{GOOS: "linux", GOARCH: "amd64", Path: "bin/td-plugin-zen"},
				},
				DefaultProtocol: types.ProviderProtocolOpenAI,
				ConfigSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"region": map[string]any{"type": "string", "enum": []string{"cn", "intl"}},
					},
				},
			},
			Instances: []pluginInstanceEntry{{
				ProviderID:    prefix + "-" + suffixProviderPluginZen,
				PluginID:      pluginIDZen,
				Region:        "cn",
				Authenticated: true,
				AccountLabel:  "zen-anonymous@testdata",
				UpdatedAt:     stamp,
			}},
		},
		{
			PluginID: pluginIDDual,
			Enabled:  true,
			Manifest: types.ProviderPluginManifest{
				ProtocolVersion:       1,
				ID:                    pluginIDDual,
				Name:                  "Testdata Dual-Protocol Plugin",
				Description:           "测试数据生成的双协议与浏览器登录供应商插件登记项",
				Version:               "1.2.0",
				EucliBoxCompatibility: compat,
				Hosting: types.ProviderPluginHosting{
					Start:         types.ProviderPluginStartBoot,
					Resident:      true,
					Restart:       types.ProviderPluginRestartOnFailure,
					StopTimeoutMs: 3000,
				},
				Binaries: []types.ProviderPluginBinary{
					{GOOS: "windows", GOARCH: "amd64", Path: "bin/td-plugin-dual.exe"},
					{GOOS: "linux", GOARCH: "amd64", Path: "bin/td-plugin-dual"},
				},
				DefaultProtocol: types.ProviderProtocolOpenAI,
				ConfigSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"edition": map[string]any{"type": "string", "enum": []string{"china", "intl"}},
					},
				},
				AuthMethods: []types.ProviderPluginAuthMethod{{
					ID:          "browser",
					Type:        types.ProviderPluginAuthTypeBrowser,
					Label:       "浏览器授权登录",
					Description: "打开浏览器完成测试账号授权",
				}},
			},
			Instances: []pluginInstanceEntry{{
				ProviderID:    prefix + "-" + suffixProviderPluginDual,
				PluginID:      pluginIDDual,
				Region:        "china",
				Authenticated: true,
				AccountLabel:  "dual-tester@testdata",
				UpdatedAt:     stamp,
			}},
		},
		{
			PluginID: pluginIDDisabled,
			Enabled:  false,
			Manifest: types.ProviderPluginManifest{
				ProtocolVersion:       1,
				ID:                    pluginIDDisabled,
				Name:                  "Testdata Disabled Plugin",
				Description:           "测试数据生成的已停用供应商插件状态样本",
				Version:               "1.0.0",
				EucliBoxCompatibility: compat,
				Hosting: types.ProviderPluginHosting{
					Start:         types.ProviderPluginStartLazy,
					Resident:      false,
					Restart:       types.ProviderPluginRestartNever,
					StopTimeoutMs: 2000,
				},
				Binaries: []types.ProviderPluginBinary{
					{GOOS: "windows", GOARCH: "amd64", Path: "bin/td-plugin-disabled.exe"},
					{GOOS: "linux", GOARCH: "amd64", Path: "bin/td-plugin-disabled"},
				},
				DefaultProtocol: types.ProviderProtocolOpenAI,
			},
		},
	}
}
