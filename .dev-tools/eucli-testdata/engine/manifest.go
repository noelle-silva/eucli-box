package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// ToolName 是写入批次清单的工具标识，也是 clean 的删除许可凭据。
	ToolName = "eucli-testdata"
	// ManifestFileName 是生成器批次清单文件名。
	ManifestFileName = ".testdata-manifest.json"
	manifestSchema   = 1
)

// BaseEntities 记录必备基底写入的权威实体标识。
type BaseEntities struct {
	ProviderID   string `json:"providerId"`
	ModelID      string `json:"modelId"`
	ModelGroupID string `json:"modelGroupId"`
	RoleID       string `json:"roleId"`
	AccessKeyID  string `json:"accessKeyId"`
}

// ManifestBatch 是一批生成的元信息。
type ManifestBatch struct {
	BatchIndex  int            `json:"batchIndex"`
	BatchPrefix string         `json:"batchPrefix"`
	Mode        string         `json:"mode"`
	Seed        int64          `json:"seed"`
	Preset      string         `json:"preset"`
	Topics      []string       `json:"topics"`
	Counts      map[string]int `json:"counts"`
}

// Manifest 是 <outDir>/.testdata-manifest.json 的完整结构。
type Manifest struct {
	Tool          string          `json:"tool"`
	SchemaVersion int             `json:"schemaVersion"`
	DataVersion   string          `json:"dataVersion"`
	Batches       []ManifestBatch `json:"batches"`
	BaseEntities  BaseEntities    `json:"baseEntities"`
}

// ManifestPath 返回目标目录内的批次清单路径。
func ManifestPath(outDir string) string {
	return filepath.Join(outDir, ManifestFileName)
}

// ReadManifest 读取批次清单。第二个返回值表示清单文件是否存在；
// 文件存在但格式无效时返回错误。
func ReadManifest(outDir string) (Manifest, bool, error) {
	payload, err := os.ReadFile(ManifestPath(outDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{}, false, nil
		}
		return Manifest{}, false, fmt.Errorf("读取批次清单失败：%w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return Manifest{}, true, fmt.Errorf("批次清单格式无效：%w", err)
	}
	return manifest, true, nil
}

// WriteManifest 以临时文件加原子替换的方式写入批次清单。
func WriteManifest(outDir string, manifest Manifest) error {
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("编码批次清单失败：%w", err)
	}
	payload = append(payload, '\n')
	temporary, err := os.CreateTemp(outDir, ".testdata-manifest-*.tmp")
	if err != nil {
		return fmt.Errorf("创建批次清单临时文件失败：%w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if _, err := temporary.Write(payload); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("写入批次清单临时文件失败：%w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("刷新批次清单临时文件失败：%w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("关闭批次清单临时文件失败：%w", err)
	}
	if err := os.Rename(temporaryPath, ManifestPath(outDir)); err != nil {
		return fmt.Errorf("原子替换批次清单失败：%w", err)
	}
	return nil
}

// Validate 校验清单身份与结构；用于 reset/append 等需要“合法清单”的场景。
func (manifest Manifest) Validate() error {
	if manifest.Tool != ToolName {
		return fmt.Errorf("批次清单 tool 字段必须为 %q，实际为 %q", ToolName, manifest.Tool)
	}
	if manifest.SchemaVersion != manifestSchema {
		return fmt.Errorf("不支持的批次清单 schemaVersion：%d", manifest.SchemaVersion)
	}
	if strings.TrimSpace(manifest.DataVersion) == "" {
		return errors.New("批次清单缺少 dataVersion")
	}
	if len(manifest.Batches) == 0 {
		return errors.New("批次清单缺少批次记录")
	}
	return nil
}
