package migrations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
)

const (
	stepIDV110ToV120   = "1.1.0-to-1.2.0"
	providerFileName   = "provider.json"
	connectionModeKey  = "connectionMode"
)

// stepV110ToV120 是 eucli-box 正式数据迁移步骤（1.1.0 -> 1.2.0）：
//   - 变更原因：供应商引入双接入模式（api / provider_plugin），业务与存储层只认最新结构。
//   - 迁移规则：将全部已有且未声明 connectionMode 的 providers/<id>/provider.json
//     原子补齐为 connectionMode: "api"，原 BaseURL、Protocol、APIKeys 与模型配置原样保留。
//   - 自治边界：仅处理 Box 自管的 providers/ 目录，绝不触碰工具或任何插件私有数据。
func stepV110ToV120() datamigration.Step {
	return datamigration.Step{
		ID:          stepIDV110ToV120,
		FromVersion: "1.1.0",
		ToVersion:   "1.2.0",
		Scope:       []string{datapaths.RelProvidersDir},
		Precheck:    precheckV110ToV120,
		Apply:       applyV110ToV120,
		Verify:      verifyV110ToV120,
	}
}

func precheckV110ToV120(ctx context.Context, dataDir string) error {
	files, err := collectProviderFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := readJSONObject(path); err != nil {
			return fmt.Errorf("provider precheck failed (%s): %w", path, err)
		}
	}
	return nil
}

func applyV110ToV120(ctx context.Context, dataDir string) error {
	files, err := collectProviderFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := readJSONObject(path)
		if err != nil {
			return fmt.Errorf("read provider (%s): %w", path, err)
		}
		if mode, ok := doc[connectionModeKey].(string); ok && strings.TrimSpace(mode) != "" {
			continue
		}
		doc[connectionModeKey] = string(types.ProviderConnectionModeAPI)
		if err := writeJSONObjectAtomic(path, doc); err != nil {
			return fmt.Errorf("write migrated provider (%s): %w", path, err)
		}
	}
	return nil
}

func verifyV110ToV120(ctx context.Context, dataDir string) error {
	files, err := collectProviderFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := readJSONObject(path)
		if err != nil {
			return fmt.Errorf("verify migrated provider (%s): %w", path, err)
		}
		rawMode, ok := doc[connectionModeKey].(string)
		if !ok {
			return fmt.Errorf("migrated provider missing %s in %s", connectionModeKey, path)
		}
		mode := types.ProviderConnectionMode(strings.TrimSpace(rawMode))
		if mode != types.ProviderConnectionModeAPI && mode != types.ProviderConnectionModePlugin {
			return fmt.Errorf("migrated provider has invalid %s=%q in %s", connectionModeKey, rawMode, path)
		}
	}
	return nil
}

func collectProviderFiles(ctx context.Context, dataDir string) ([]string, error) {
	providersRoot := datapaths.Join(dataDir, datapaths.RelProvidersDir)
	entries, err := os.ReadDir(providersRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read providers directory: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(providersRoot, entry.Name(), providerFileName)
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("inspect %s: %w", candidate, statErr)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%s is a directory, expected provider file", candidate)
		}
		files = append(files, candidate)
	}
	return files, nil
}
