// Package apirelay 提供对外 API 中转的核心子系统：统一错误分类、
// 对外模型目录与精确坐标解析、双协议模型列表处理，以及协议端点入口。
package apirelay

import (
	"context"
	"errors"
	"net/http"
	"time"

	"eucli-box/pkg/types"
)

// ProviderSystem 是中转子系统依赖的模型供应能力面。
// 它与 modelprovider.System 的对应方法天然兼容，但不导入该包，
// 以保持子系统之间的低耦合。
type ProviderSystem interface {
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	Complete(ctx context.Context, request types.ModelRequest) (types.ModelResponse, error)
	CompleteStream(ctx context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error)
}

// System 是中转子系统对外暴露的能力面。
type System interface {
	ListModels(ctx context.Context) ([]ExposedModel, error)
	ResolveModel(ctx context.Context, modelID string) (ExposedModel, error)
	HandleListModels(w http.ResponseWriter, r *http.Request)
	HandleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request)
	HandleAnthropicMessages(w http.ResponseWriter, r *http.Request)
}

type system struct {
	providers ProviderSystem
	now       func() time.Time
}

// NewSystem 装配中转子系统；模型供应能力面是唯一必需依赖。
func NewSystem(providers ProviderSystem) (System, error) {
	if providers == nil {
		return nil, errors.New("api relay requires a provider system")
	}
	return &system{
		providers: providers,
		now:       func() time.Time { return time.Now().UTC() },
	}, nil
}
