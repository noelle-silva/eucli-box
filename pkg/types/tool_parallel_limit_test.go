package types

import (
	"math"
	"testing"
)

func TestToolParallelLimitDefaultsAndValidation(t *testing.T) {
	if ToolParallelLimitDefault != 14 {
		t.Fatalf("ToolParallelLimitDefault = %d, want 14", ToolParallelLimitDefault)
	}
	if ToolParallelLimitMin != 1 {
		t.Fatalf("ToolParallelLimitMin = %d, want 1", ToolParallelLimitMin)
	}

	def := DefaultToolParallelLimitConfig()
	if def.MaxParallelTools != 14 {
		t.Fatalf("DefaultToolParallelLimitConfig() = %#v, want MaxParallelTools=14", def)
	}

	for _, invalid := range []int{math.MinInt32, -100, -1, 0} {
		if ToolParallelLimitValid(invalid) {
			t.Fatalf("ToolParallelLimitValid(%d) = true, want false", invalid)
		}
	}

	// 最大不设限：任意 >= 1 的正整数均合法。
	for _, valid := range []int{1, 2, 4, 14, 64, 1000, 1000000, math.MaxInt32} {
		if !ToolParallelLimitValid(valid) {
			t.Fatalf("ToolParallelLimitValid(%d) = false, want true", valid)
		}
	}

	// 归一化绝不悄悄篡改非法值，也不对大数值做人为封顶截断。
	for _, preserved := range []int{-5, 0, 1, 14, 500, 1000000} {
		got := NormalizeToolParallelLimitConfig(ToolParallelLimitConfig{MaxParallelTools: preserved})
		if got.MaxParallelTools != preserved {
			t.Fatalf("NormalizeToolParallelLimitConfig(%d) = %d, want unchanged", preserved, got.MaxParallelTools)
		}
	}
}
