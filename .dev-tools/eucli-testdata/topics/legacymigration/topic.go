// Package legacymigration 提供冻结历史版本与损坏备份样本主题。
//
// 本主题直接写出历史/异常磁盘结构，属于 engine.CategoryLegacy 的原始落盘原子：
// 它不依赖常规 base 基底初始化，也不调用当前版本的 datastorage.System，
// 产出内容刻意冻结在 1.0.0 现场，专门为跨版本数据升级迁移与故障恢复演练
// 提供确定性输入样本。
package legacymigration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/eucli-testdata/engine"
)

const (
	topicName = "legacy-migration"

	variantV1Clean        = "v1-clean"
	variantCorruptVersion = "corrupt-version"
	variantCorruptBackup  = "corrupt-backup"
	variantV130Clean      = "v130-clean"
	variantAll            = "all-variants"
)

// legalVariantNames 返回全部合法变体名，用于未知变体错误信息。
func legalVariantNames() []string {
	return []string{variantV1Clean, variantCorruptVersion, variantCorruptBackup, variantV130Clean, variantAll}
}

// Topic 是冻结历史版本与坏备份快照生成器。
type Topic struct{}

// New 创建 legacy-migration 主题实例。
func New() *Topic {
	return &Topic{}
}

func init() {
	engine.RegisterTopic(New())
}

// Name 返回主题名。
func (*Topic) Name() string {
	return topicName
}

// Category 返回主题分类：冻结历史版本与异常样本。
func (*Topic) Category() engine.TopicCategory {
	return engine.CategoryLegacy
}

// Description 返回主题简介。
func (*Topic) Description() string {
	return "冻结历史迁移样本：1.0.0 干净数据区、损坏版本文件与中断的损坏备份现场"
}

// StandaloneRaw 表示该主题直接写出历史/异常磁盘结构，不走常规 base 基底初始化。
func (*Topic) StandaloneRaw() bool {
	return true
}

// Generate 按定向参数写出一个或多个隔离变体目录。
// 未传定向参数或未声明 variant 时，默认写出全部冻结变体；
// 每个变体固定落在 <OutDir>/<variant>/，corrupt-backup 的迁移工作区
// 按真实迁移系统契约落在其兄弟目录 <OutDir>/corrupt-backup.migration/。
func (*Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	selection, err := parseVariant(bc.CustomSpecRaw)
	if err != nil {
		return engine.TopicReport{}, err
	}
	variants, err := resolveVariants(selection)
	if err != nil {
		return engine.TopicReport{}, err
	}
	fileCount := 0
	for _, variant := range variants {
		written, err := writeVariant(ctx, filepath.Join(bc.OutDir, variant), variant)
		if err != nil {
			return engine.TopicReport{}, fmt.Errorf("写出 %s 样本失败：%w", variant, err)
		}
		fileCount += written
	}
	return engine.TopicReport{
		Summary: "已冻结历史迁移样本：" + strings.Join(variants, "、"),
		Counts: map[string]int{
			"variants": len(variants),
			"files":    fileCount,
		},
		Notes: []string{"冻结版本固定为 1.0.0；样本字节严禁随当前 schema 演进修改"},
	}, nil
}

// parseVariant 解析可选的定向参数；空参数与空 variant 都落到全部变体。
func parseVariant(raw []byte) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return variantAll, nil
	}
	var spec struct {
		Variant string `json:"variant"`
	}
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return "", fmt.Errorf("解析 legacy-migration 定向参数失败：%w", err)
	}
	selected := strings.TrimSpace(spec.Variant)
	if selected == "" {
		return variantAll, nil
	}
	return selected, nil
}

// resolveVariants 把变体选择展开为本次要写出的变体清单。
func resolveVariants(selection string) ([]string, error) {
	switch selection {
	case variantV1Clean, variantCorruptVersion, variantCorruptBackup, variantV130Clean:
		return []string{selection}, nil
	case variantAll:
		return []string{variantV1Clean, variantCorruptVersion, variantCorruptBackup}, nil
	default:
		return nil, fmt.Errorf(
			"未知的 legacy-migration 样本变体 %q；合法变体：%s",
			selection, strings.Join(legalVariantNames(), "、"),
		)
	}
}

// writeVariant 写出单个隔离变体，返回写出的文件数量。
func writeVariant(ctx context.Context, dataDir string, variant string) (int, error) {
	scene, err := buildScene(variant)
	if err != nil {
		return 0, err
	}
	if err := writeSceneFiles(ctx, dataDir, scene.dataFiles); err != nil {
		return 0, fmt.Errorf("写入数据目录失败：%w", err)
	}
	written := len(scene.dataFiles)
	if len(scene.workspaceFiles) == 0 {
		return written, nil
	}
	workspaceDir := migrationWorkspaceDir(dataDir)
	if err := writeSceneFiles(ctx, workspaceDir, scene.workspaceFiles); err != nil {
		return 0, fmt.Errorf("写入迁移工作区失败：%w", err)
	}
	return written + len(scene.workspaceFiles), nil
}

// migrationWorkspaceDir 复用真实迁移系统的命名契约：
// 工作区固定为数据目录的兄弟目录 <数据目录名>.migration。
func migrationWorkspaceDir(dataDir string) string {
	clean := filepath.Clean(dataDir)
	return filepath.Join(filepath.Dir(clean), filepath.Base(clean)+frozenDataMigrationDir)
}

// writeSceneFiles 按冻结场景逐文件落盘；相对路径统一以 / 分隔声明。
func writeSceneFiles(ctx context.Context, root string, files []sceneFile) error {
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("生成已取消：%w", err)
		}
		target := filepath.Join(root, filepath.FromSlash(file.path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("创建目录 %s 失败：%w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, []byte(file.content), 0o644); err != nil {
			return fmt.Errorf("写入文件 %s 失败：%w", file.path, err)
		}
	}
	return nil
}
