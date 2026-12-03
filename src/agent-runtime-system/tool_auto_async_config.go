package agentruntime

import (
	"context"

	"eucli-box/pkg/types"
)

// LoadToolAutoAsyncConfig 读取「同步工具自动转异步」配置：缺省取默认值。
func (s *system) LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error) {
	config, err := s.storage.LoadToolAutoAsyncConfig(ctx)
	if err != nil {
		return types.ToolAutoAsyncConfig{}, runtimeStorageFailed("failed to load tool auto async config", err)
	}
	return types.NormalizeToolAutoAsyncConfig(config), nil
}

// SaveToolAutoAsyncConfig 保存「同步工具自动转异步」配置：
// 未指定的上限补默认值，显式写下的越界值直接拒绝。
func (s *system) SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error) {
	if config.TimeoutMs != 0 && !types.ToolAutoAsyncTimeoutMsValid(config.TimeoutMs) {
		return types.ToolAutoAsyncConfig{}, runtimeInvalid("tool auto async timeout is out of range", nil)
	}
	saved, err := s.storage.SaveToolAutoAsyncConfig(ctx, types.NormalizeToolAutoAsyncConfig(config))
	if err != nil {
		return types.ToolAutoAsyncConfig{}, runtimeStorageFailed("failed to save tool auto async config", err)
	}
	return saved, nil
}
