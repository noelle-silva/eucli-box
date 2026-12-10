package prompts

import (
	"context"
	"fmt"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// buildHookPromptPresets 构造两条可用预设：评审守门与发布备注。
func buildHookPromptPresets(prefix string, base time.Time) []types.HookPromptPreset {
	at := base.Add(40 * time.Minute).Format(time.RFC3339)
	return []types.HookPromptPreset{
		{
			ID:   prefix + "-hook-review-gate",
			Name: "评审守门",
			Messages: []types.HookPromptMessage{
				{
					ID:        prefix + "-hook-review-system",
					Role:      types.HookPromptRoleSystem,
					Position:  types.HookPromptPositionSessionTop,
					Content:   "在开始评审前，先确认验收标准与已知限制。",
					Order:     0,
					CreatedAt: at,
					UpdatedAt: at,
				},
				{
					ID:        prefix + "-hook-review-user",
					Role:      types.HookPromptRoleUser,
					Position:  types.HookPromptPositionBeforeUser,
					Content:   "请先列出本次评审的检查项，再逐项给出结论。",
					Order:     1,
					CreatedAt: at,
					UpdatedAt: at,
				},
			},
			CreatedAt: at,
			UpdatedAt: at,
		},
		{
			ID:   prefix + "-hook-release-note",
			Name: "发布备注",
			Messages: []types.HookPromptMessage{
				{
					ID:        prefix + "-hook-release-system",
					Role:      types.HookPromptRoleSystem,
					Position:  types.HookPromptPositionSessionTop,
					Content:   "回答涉及发布时，附带版本、影响范围与回滚方式。",
					Order:     0,
					CreatedAt: at,
					UpdatedAt: at,
				},
				{
					ID:        prefix + "-hook-release-user",
					Role:      types.HookPromptRoleUser,
					Position:  types.HookPromptPositionAfterUser,
					Content:   "补充一条面向使用者的发布说明。",
					Order:     1,
					CreatedAt: at,
					UpdatedAt: at,
				},
			},
			CreatedAt: at,
			UpdatedAt: at,
		},
	}
}

// saveHookPromptPresets 先读旧库、按预设 ID 合并，再整库写回。
func saveHookPromptPresets(ctx context.Context, bc *engine.BatchContext, additions []types.HookPromptPreset) (int, error) {
	previous, err := bc.Storage.LoadHookPromptLibrary(ctx)
	if err != nil {
		return 0, fmt.Errorf("读取既有 Hook 提示词库失败：%w", err)
	}
	merged := mergeHookPromptPresets(previous.Presets, additions)
	if _, err := bc.Storage.SaveHookPromptLibrary(ctx, types.HookPromptLibrary{Presets: merged}); err != nil {
		return 0, fmt.Errorf("写入 Hook 提示词库失败：%w", err)
	}
	return len(additions), nil
}

func mergeHookPromptPresets(previous []types.HookPromptPreset, additions []types.HookPromptPreset) []types.HookPromptPreset {
	presets := append([]types.HookPromptPreset{}, previous...)
	seen := make(map[string]struct{}, len(previous))
	for _, preset := range previous {
		seen[preset.ID] = struct{}{}
	}
	for _, preset := range additions {
		if _, exists := seen[preset.ID]; exists {
			continue
		}
		seen[preset.ID] = struct{}{}
		presets = append(presets, preset)
	}
	return presets
}
