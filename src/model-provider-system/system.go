package modelprovider

import (
	"context"
	"strings"
	"sync"
	"time"

	"eucli-box/pkg/types"
)

type System interface {
	SaveProvider(ctx context.Context, provider types.Provider) error
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	ReorderProviders(ctx context.Context, providerIDs []string) error
	DeleteProvider(ctx context.Context, providerID string) error
	LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error)
	SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error)

	// RotationStrategies 返回模型组可选的轮询策略清单：静态事实，无 I/O、不会失败，
	// 顺序即客户端下拉的展示顺序；客户端提交的 value 必须能原样落回策略字段。
	RotationStrategies() []types.RotationStrategyOption

	// Capabilities 返回服务端对外声明的完整能力清单（协议与思考档位）：
	// 静态事实，无 I/O、不会失败，客户端据此渲染下拉项而不必复制任何枚举。
	Capabilities() types.Capabilities

	RefreshModels(ctx context.Context, providerID string) ([]types.ModelInfo, error)
	// ResolveModel 解析坐标并推进模型组轮询：只有真正要用模型时才调用。
	ResolveModel(ctx context.Context, coordinate types.ModelCoordinate) (types.Provider, types.ModelInfo, error)
	// ValidateCoordinate 只校验坐标是否可用，不推进轮询游标：配置校验一律走这里。
	ValidateCoordinate(ctx context.Context, coordinate types.ModelCoordinate) error
	Complete(ctx context.Context, request types.ModelRequest) (types.ModelResponse, error)
	CompleteStream(ctx context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error)
}

type NetworkSystem interface {
	Do(ctx context.Context, req types.HTTPRequest) (types.HTTPResponse, error)
	DoStream(ctx context.Context, req types.HTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error)
}

type StorageSystem interface {
	SaveProvider(ctx context.Context, provider types.Provider) error
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	ReorderProviders(ctx context.Context, providerIDs []string) error
	DeleteProvider(ctx context.Context, providerID string) error
	LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error)
	SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error)
}

// ProviderPluginSystem 是模型供应子系统对独立供应商插件子系统的窄依赖接口：
// 不导入 provider-plugin-system 包，保持子系统低耦合。
type ProviderPluginSystem interface {
	LoadPlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	ValidateInstanceConfig(ctx context.Context, pluginID string, instanceConfig map[string]any) error
	CleanupInstanceData(ctx context.Context, pluginID string, instanceID string) error
	ListModels(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, timeout time.Duration) ([]types.ModelInfo, error)
	ExecuteHTTP(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginHTTPRequest) (types.HTTPResponse, error)
	ExecuteHTTPStream(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginHTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error)
}

type Config struct {
	RequestTimeout  time.Duration
	ProviderPlugins ProviderPluginSystem
}

type system struct {
	config       Config
	network      NetworkSystem
	storage      StorageSystem
	plugins      ProviderPluginSystem
	rotationMu   sync.Mutex
	keyCursors   map[string]int
	modelCursors map[string]int
	breaker      *memberBreaker
}

func NewSystem(config Config, network NetworkSystem, storage StorageSystem) (System, error) {
	if network == nil {
		return nil, providerInvalid("network system dependency is required", nil)
	}
	if storage == nil {
		return nil, providerInvalid("storage system dependency is required", nil)
	}
	if config.RequestTimeout < 0 {
		return nil, providerInvalid("request timeout cannot be negative", nil)
	}
	if config.RequestTimeout == 0 {
		config.RequestTimeout = 60 * time.Second
	}
	return &system{
		config:       config,
		network:      network,
		storage:      storage,
		plugins:      config.ProviderPlugins,
		keyCursors:   map[string]int{},
		modelCursors: map[string]int{},
		breaker:      newMemberBreaker(),
	}, nil
}

func normalizeBaseURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/")
}
