package types

import "time"

const (
	// ToolParallelLimitDefault 是单批工具并行执行的默认同时运行上限。
	ToolParallelLimitDefault = 14
	// ToolParallelLimitMin 是允许配置的最小同时运行数；最大不设限。
	ToolParallelLimitMin = 1
)

// ToolParallelLimitConfig 是工具并行调用同时运行上限的全局配置。
type ToolParallelLimitConfig struct {
	// MaxParallelTools 是单批允许同时执行的最大工具数（>= 1，最大不设限）。
	MaxParallelTools int       `json:"maxParallelTools"`
	UpdatedAt        time.Time `json:"updatedAt,omitempty"`
}

// DefaultToolParallelLimitConfig 返回默认配置：单批最多同时运行 14 个工具。
func DefaultToolParallelLimitConfig() ToolParallelLimitConfig {
	return ToolParallelLimitConfig{MaxParallelTools: ToolParallelLimitDefault}
}

// NormalizeToolParallelLimitConfig 保持已读值原样返回：
// 既不悄悄改写非法值，也不对大数值做人为截断，由上层按单一校验口径快速失败。
func NormalizeToolParallelLimitConfig(config ToolParallelLimitConfig) ToolParallelLimitConfig {
	return config
}

// ToolParallelLimitValid 判定同时运行上限是否合法（>= 1 的正整数，最大不设限）。
func ToolParallelLimitValid(limit int) bool {
	return limit >= ToolParallelLimitMin
}
