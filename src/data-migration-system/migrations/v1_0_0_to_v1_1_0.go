package migrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"eucli-box/pkg/datapaths"
	datamigration "eucli-box/src/data-migration-system"
)

const (
	stepIDV100ToV110          = "1.0.0-to-1.1.0"
	legacyCapabilityGrantsKey = "capabilityGrants"
	toolSettingsFileName      = "settings.json"
)

// stepV100ToV110 是 eucli-box 首条正式数据迁移步骤（1.0.0 -> 1.1.0）：
//   - 变更原因：工具能力权限模型从「默认关闭、记录正向授权 capabilityGrants」升级为
//     「默认全开、记录显式禁用项 disabledCapabilities」，注入型与索取型能力统一受控。
//   - 自治边界：仅处理 Box 宿主托管的 tool-data/<toolID>/settings.json，绝不读取或修改
//     工具自管的 config/、.meta/version.json 或任意私有业务数据文件。
func stepV100ToV110() datamigration.Step {
	return datamigration.Step{
		ID:          stepIDV100ToV110,
		FromVersion: "1.0.0",
		ToVersion:   "1.1.0",
		Scope:       []string{datapaths.RelToolDataDir},
		Precheck:    precheckV100ToV110,
		Apply:       applyV100ToV110,
		Verify:      verifyV100ToV110,
	}
}

func precheckV100ToV110(ctx context.Context, dataDir string) error {
	files, err := collectHostToolSettingsFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := readJSONObject(path); err != nil {
			return fmt.Errorf("tool settings precheck failed (%s): %w", path, err)
		}
	}
	return nil
}

func applyV100ToV110(ctx context.Context, dataDir string) error {
	files, err := collectHostToolSettingsFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := readJSONObject(path)
		if err != nil {
			return fmt.Errorf("read tool settings (%s): %w", path, err)
		}
		if _, hasLegacy := doc[legacyCapabilityGrantsKey]; !hasLegacy {
			continue
		}
		delete(doc, legacyCapabilityGrantsKey)
		if err := writeJSONObjectAtomic(path, doc); err != nil {
			return fmt.Errorf("write migrated tool settings (%s): %w", path, err)
		}
	}
	return nil
}

func verifyV100ToV110(ctx context.Context, dataDir string) error {
	files, err := collectHostToolSettingsFiles(ctx, dataDir)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := readJSONObject(path)
		if err != nil {
			return fmt.Errorf("verify migrated tool settings (%s): %w", path, err)
		}
		if _, hasLegacy := doc[legacyCapabilityGrantsKey]; hasLegacy {
			return fmt.Errorf("legacy %s still present in %s", legacyCapabilityGrantsKey, path)
		}
	}
	return nil
}

// collectHostToolSettingsFiles 仅枚举 Box 宿主在 tool-data/<toolID>/ 下托管的 settings.json，
// 不遍历子目录内容，确保绝不触碰工具自治数据。
func collectHostToolSettingsFiles(ctx context.Context, dataDir string) ([]string, error) {
	toolDataRoot := datapaths.ToolDataDir(dataDir)
	entries, err := os.ReadDir(toolDataRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read tool-data directory: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(toolDataRoot, entry.Name(), toolSettingsFileName)
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("inspect %s: %w", candidate, statErr)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%s is a directory, expected settings file", candidate)
		}
		files = append(files, candidate)
	}
	return files, nil
}

func readJSONObject(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, errors.New("json root must be an object")
	}
	return doc, nil
}

func writeJSONObjectAtomic(path string, doc map[string]any) error {
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-migrate-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
