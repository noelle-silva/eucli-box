package agentruntime

import (
	"context"

	"eucli-box/pkg/types"
)

// LoadToolParallelLimitConfig 读取「工具并行调用上限」配置：
// 缺省由存储层返回默认值 14；落盘值小于 1 时直接拒绝，绝不静默篡改。
func (s *system) LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error) {
	config, err := s.storage.LoadToolParallelLimitConfig(ctx)
	if err != nil {
		return types.ToolParallelLimitConfig{}, runtimeStorageFailed("failed to load tool parallel limit config", err)
	}
	config = types.NormalizeToolParallelLimitConfig(config)
	if !types.ToolParallelLimitValid(config.MaxParallelTools) {
		return types.ToolParallelLimitConfig{}, runtimeInvalid("max parallel tools must be at least 1", nil)
	}
	return config, nil
}

// SaveToolParallelLimitConfig 保存「工具并行调用上限」配置：
// 仅接受 >= 1 的正整数（最大不设限），非法值直接拒绝且不覆写磁盘旧值。
func (s *system) SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error) {
	if !types.ToolParallelLimitValid(config.MaxParallelTools) {
		return types.ToolParallelLimitConfig{}, runtimeInvalid("max parallel tools must be at least 1", nil)
	}
	saved, err := s.storage.SaveToolParallelLimitConfig(ctx, types.NormalizeToolParallelLimitConfig(config))
	if err != nil {
		return types.ToolParallelLimitConfig{}, runtimeStorageFailed("failed to save tool parallel limit config", err)
	}
	return saved, nil
}

// loadToolParallelLimit 为单批工具执行读取当前生效的并发上限。
func (s *system) loadToolParallelLimit(ctx context.Context) (int, error) {
	config, err := s.LoadToolParallelLimitConfig(ctx)
	if err != nil {
		return 0, err
	}
	return config.MaxParallelTools, nil
}
