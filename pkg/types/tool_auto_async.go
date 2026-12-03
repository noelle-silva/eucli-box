package types

import "time"

const (
	// ToolAutoAsyncTimeoutMsDefault 是「同步工具自动转异步」的默认时长上限：
	// 同步执行的工具跑过这个时长还没结束，就转后台继续跑。
	ToolAutoAsyncTimeoutMsDefault int64 = 15 * 1000
	// ToolAutoAsyncTimeoutMsMin / ToolAutoAsyncTimeoutMsMax 是允许配置的边界：1 秒 ~ 1 小时。
	ToolAutoAsyncTimeoutMsMin int64 = 1000
	ToolAutoAsyncTimeoutMsMax int64 = 60 * 60 * 1000
)

// ToolAutoAsyncConfig 是「同步工具自动转异步」的全局配置。
// 关闭时同步工具的表现在与没有这项机制时完全一致。
type ToolAutoAsyncConfig struct {
	// Enabled 控制同步执行是否在超过上限后转后台。
	Enabled bool `json:"enabled"`
	// TimeoutMs 是时长上限的毫秒值；零值表示未指定，读取时取默认值。
	TimeoutMs int64     `json:"timeoutMs"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// DefaultToolAutoAsyncConfig 返回默认配置：开启，上限 15 秒。
func DefaultToolAutoAsyncConfig() ToolAutoAsyncConfig {
	return ToolAutoAsyncConfig{Enabled: true, TimeoutMs: ToolAutoAsyncTimeoutMsDefault}
}

// NormalizeToolAutoAsyncConfig 归一化读到的配置：上限未指定（0）取默认值。
// 它只补缺省、不改写越界值：越界是非法配置，由写入接口拒绝，
// 读取时如实交出去让上层快速失败，而不是悄悄夹到边界继续跑。
func NormalizeToolAutoAsyncConfig(config ToolAutoAsyncConfig) ToolAutoAsyncConfig {
	if config.TimeoutMs == 0 {
		config.TimeoutMs = ToolAutoAsyncTimeoutMsDefault
	}
	return config
}

// ToolAutoAsyncTimeoutMsValid 判定时长上限是否落在允许区间内。
func ToolAutoAsyncTimeoutMsValid(timeoutMs int64) bool {
	return timeoutMs >= ToolAutoAsyncTimeoutMsMin && timeoutMs <= ToolAutoAsyncTimeoutMsMax
}
