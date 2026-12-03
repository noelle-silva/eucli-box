package datastorage

import (
	"context"
	"time"

	"eucli-box/pkg/types"
)

func (s *system) LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error) {
	return loadMetaConfig(ctx, s.paths.toolAutoAsyncConfigFile(), types.DefaultToolAutoAsyncConfig(), normalizeToolAutoAsyncConfigForStorage)
}

func (s *system) SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error) {
	config = normalizeToolAutoAsyncConfigForStorage(config)
	config.UpdatedAt = time.Now().UTC()
	if err := writeJSON(ctx, s.paths.toolAutoAsyncConfigFile(), config); err != nil {
		return types.ToolAutoAsyncConfig{}, err
	}
	return config, nil
}

// normalizeToolAutoAsyncConfigForStorage 归一化落盘配置：上限缺省补默认值，
// 不改变开关语义；越界值不在这一层夹取，由运行时校验拒绝。
func normalizeToolAutoAsyncConfigForStorage(config types.ToolAutoAsyncConfig) types.ToolAutoAsyncConfig {
	return types.NormalizeToolAutoAsyncConfig(config)
}
