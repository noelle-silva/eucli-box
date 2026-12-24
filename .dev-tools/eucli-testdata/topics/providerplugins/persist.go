package providerplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
)

type pluginStateDocument struct {
	Enabled bool `json:"enabled"`
}

func persistBlueprint(ctx context.Context, bc *engine.BatchContext, plan *blueprint) (int, error) {
	for _, provider := range plan.providers {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		if err := bc.Storage.SaveProvider(ctx, provider); err != nil {
			return 0, fmt.Errorf("写入双模供应商 %s 失败：%w", provider.ID, err)
		}
	}
	if err := persistModelGroups(ctx, bc, plan.modelGroups); err != nil {
		return 0, err
	}
	return persistPluginRegistry(ctx, bc.OutDir, plan.plugins)
}

func persistModelGroups(ctx context.Context, bc *engine.BatchContext, additions []types.ModelGroup) error {
	previous, err := bc.Storage.LoadModelGroups(ctx)
	if err != nil {
		return fmt.Errorf("读取既有模型组失败：%w", err)
	}
	merged := append([]types.ModelGroup{}, previous...)
	seen := make(map[string]struct{}, len(previous))
	for _, group := range previous {
		seen[group.ID] = struct{}{}
	}
	for _, group := range additions {
		if _, exists := seen[group.ID]; exists {
			continue
		}
		seen[group.ID] = struct{}{}
		merged = append(merged, group)
	}
	if _, err := bc.Storage.SaveModelGroups(ctx, merged); err != nil {
		return fmt.Errorf("写入双模模型组失败：%w", err)
	}
	return nil
}

func persistPluginRegistry(ctx context.Context, outDir string, entries []pluginRegistryEntry) (int, error) {
	pluginsDataRoot := datapaths.ProviderPluginsDataDir(outDir)
	instanceCount := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		pluginDir := filepath.Join(pluginsDataRoot, entry.PluginID)
		if err := writeJSONFile(filepath.Join(pluginDir, "state.json"), pluginStateDocument{Enabled: entry.Enabled}); err != nil {
			return 0, fmt.Errorf("写入插件 %s 状态文件失败：%w", entry.PluginID, err)
		}
		if err := writeJSONFile(filepath.Join(pluginDir, "manifest.json"), entry.Manifest); err != nil {
			return 0, fmt.Errorf("写入插件 %s 清单登记项失败：%w", entry.PluginID, err)
		}
		for _, instance := range entry.Instances {
			target := filepath.Join(pluginDir, "instances", instance.ProviderID, "profile.json")
			if err := writeJSONFile(target, instance); err != nil {
				return 0, fmt.Errorf("写入插件实例 %s/%s 资料失败：%w", entry.PluginID, instance.ProviderID, err)
			}
			instanceCount++
		}
	}
	return instanceCount, nil
}

func writeJSONFile(target string, value any) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	return os.WriteFile(target, payload, 0o644)
}
