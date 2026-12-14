package datastorage

import (
	"context"
	"time"

	"eucli-box/pkg/types"
)

func (s *system) LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	return loadMetaConfig(ctx, s.paths.toolParallelLimitConfigFile(), types.DefaultToolParallelLimitConfig(), types.NormalizeToolParallelLimitConfig)
}

func (s *system) SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	config = types.NormalizeToolParallelLimitConfig(config)
	config.UpdatedAt = time.Now().UTC()
	if err := writeJSON(ctx, s.paths.toolParallelLimitConfigFile(), config); err != nil {
		return types.ToolParallelLimitConfig{}, err
	}
	return config, nil
}
