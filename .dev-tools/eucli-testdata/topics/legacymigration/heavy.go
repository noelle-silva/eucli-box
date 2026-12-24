package legacymigration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/unrelatedblobs"
)

const (
	heavyV130TopicName = "legacy-v130-heavy"

	maxExtraProviders    = 200
	maxModelsPerProvider = 10_000
)

// HeavyV130Topic 在输出目录根部直接铺设可引导的 v1.3.0 待升级数据区，
// 同时叠加海量无关目录文件与多 MB 二进制大文件，供重负载范围迁移与早闸门实测复用。
type HeavyV130Topic struct{}

// NewHeavyV130 创建 legacy-v130-heavy 原始落盘主题实例。
func NewHeavyV130() *HeavyV130Topic {
	return &HeavyV130Topic{}
}

func init() {
	engine.RegisterTopic(NewHeavyV130())
}

// Name 返回主题名。
func (*HeavyV130Topic) Name() string {
	return heavyV130TopicName
}

// Category 返回主题分类：冻结历史版本与异常样本。
func (*HeavyV130Topic) Category() engine.TopicCategory {
	return engine.CategoryLegacy
}

// Description 返回主题简介。
func (*HeavyV130Topic) Description() string {
	return "重负载 v1.3.0 待升级现场：缺失 connectionMode 的 1.3.0 数据区叠加 2,100+ 无关文件与多 MB 大文件"
}

// StandaloneRaw 表示直接写历史磁盘结构到 OutDir 根部，不走当前态 base 基底初始化。
func (*HeavyV130Topic) StandaloneRaw() bool {
	return true
}

type heavyV130Options struct {
	ExtraProviders    int `json:"extraProviders"`
	ModelsPerProvider int `json:"modelsPerProvider"`
}

func parseHeavyV130Options(raw []byte) (heavyV130Options, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return heavyV130Options{}, nil
	}
	var opts heavyV130Options
	if err := json.Unmarshal(trimmed, &opts); err != nil {
		return heavyV130Options{}, fmt.Errorf("解析 legacy-v130-heavy 定向参数失败：%w", err)
	}
	if opts.ExtraProviders < 0 || opts.ExtraProviders > maxExtraProviders {
		return heavyV130Options{}, fmt.Errorf("extraProviders=%d 超出允许范围 [0, %d]", opts.ExtraProviders, maxExtraProviders)
	}
	if opts.ModelsPerProvider < 0 || opts.ModelsPerProvider > maxModelsPerProvider {
		return heavyV130Options{}, fmt.Errorf("modelsPerProvider=%d 超出允许范围 [0, %d]", opts.ModelsPerProvider, maxModelsPerProvider)
	}
	return opts, nil
}

// Generate 向 bc.OutDir 根部直接写出完整可启动的 v1.3.0 数据区与重负载无关文件集。
func (*HeavyV130Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	extraOpts, err := parseHeavyV130Options(bc.CustomSpecRaw)
	if err != nil {
		return engine.TopicReport{}, err
	}
	blobSpec, err := unrelatedblobs.ParseSpec(unrelatedblobs.HeavyMigrationSpec(bc.Scale), bc.CustomSpecRaw)
	if err != nil {
		return engine.TopicReport{}, err
	}

	coreFiles := v130CleanDataFiles()
	if err := writeSceneFiles(ctx, bc.OutDir, coreFiles); err != nil {
		return engine.TopicReport{}, fmt.Errorf("写入 v1.3.0 核心数据文件失败：%w", err)
	}
	extraWritten, err := writeExtraLegacyProviders(ctx, bc.OutDir, extraOpts)
	if err != nil {
		return engine.TopicReport{}, err
	}
	blobSummary, err := unrelatedblobs.Populate(ctx, bc.OutDir, bc.Seed, bc.BatchPrefix, blobSpec)
	if err != nil {
		return engine.TopicReport{}, fmt.Errorf("生成重负载无关文件失败：%w", err)
	}

	return engine.TopicReport{
		Topic: heavyV130TopicName,
		Summary: fmt.Sprintf(
			"已写出可引导 v1.3.0 数据区（%d 个遗留供应商）与 %d 个无关文件（%d 字节）",
			2+extraWritten, blobSummary.Files, blobSummary.TotalBytes,
		),
		Counts: map[string]int{
			"legacyProviders": 2 + extraWritten,
			"coreFiles":       len(coreFiles) + extraWritten,
			"unrelatedFiles":  blobSummary.Files,
			"smallFiles":      blobSummary.SmallFiles,
			"blobs":           blobSummary.Blobs,
		},
		Notes: []string{
			"目标数据版本固定为 1.3.0，所有遗留供应商均缺失 connectionMode 字段",
			"无关目录覆盖：" + strings.Join(blobSummary.Directories, "、"),
		},
	}, nil
}

func writeExtraLegacyProviders(ctx context.Context, outDir string, opts heavyV130Options) (int, error) {
	if opts.ExtraProviders <= 0 {
		return 0, nil
	}
	ids := []string{"td-legacy-openai", "td-legacy-anthropic"}
	for index := 0; index < opts.ExtraProviders; index++ {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		id := fmt.Sprintf("td-legacy-bulk-%03d", index+1)
		ids = append(ids, id)
		payload, err := marshalLegacyBulkProvider(id, index+1, opts.ModelsPerProvider)
		if err != nil {
			return 0, err
		}
		target := filepath.Join(outDir, "providers", id, "data.json")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return 0, fmt.Errorf("创建遗留供应商目录 %s 失败：%w", id, err)
		}
		if err := os.WriteFile(target, payload, 0o644); err != nil {
			return 0, fmt.Errorf("写入遗留供应商 %s 失败：%w", id, err)
		}
	}
	orderPayload, err := json.MarshalIndent(map[string][]string{"ids": ids}, "", "  ")
	if err != nil {
		return 0, err
	}
	orderPayload = append(orderPayload, '\n')
	if err := os.WriteFile(filepath.Join(outDir, "providers", "order.json"), orderPayload, 0o644); err != nil {
		return 0, fmt.Errorf("更新遗留供应商顺序文件失败：%w", err)
	}
	return opts.ExtraProviders, nil
}

func marshalLegacyBulkProvider(id string, seq int, modelCount int) ([]byte, error) {
	models := make([]map[string]any, 0, modelCount)
	for i := 0; i < modelCount; i++ {
		models = append(models, map[string]any{
			"id":                     fmt.Sprintf("legacy-model-%03d-%04d", seq, i),
			"name":                   fmt.Sprintf("Legacy Model %03d-%04d", seq, i),
			"protocol":               "openai",
			"supportsReasoning":      i%2 == 0,
			"defaultReasoningEffort": "medium",
		})
	}
	doc := map[string]any{
		"id":             id,
		"name":           fmt.Sprintf("遗留 v1.3.0 批量供应商 %03d", seq),
		"baseUrl":        fmt.Sprintf("https://bulk-%03d.openai.example/v1", seq),
		"protocol":       "openai",
		"apiKeyStrategy": "sequential",
		"apiKeys": []map[string]any{{
			"id":        id + "-key",
			"name":      "批量占位密钥",
			"key":       fmt.Sprintf("sk-testdata-v130-bulk-%03d-placeholder", seq),
			"enabled":   true,
			"weight":    1,
			"createdAt": "2026-01-01T00:00:00Z",
			"updatedAt": "2026-01-01T00:00:00Z",
		}},
		"models": models,
		"registeredModels": []map[string]any{{
			"id":                     id + "-default",
			"sourceModelId":          "gpt-5.5",
			"protocol":               "openai",
			"supportsReasoning":      true,
			"defaultReasoningEffort": "medium",
			"createdAt":              "2026-01-01T00:00:00Z",
			"updatedAt":              "2026-01-01T00:00:00Z",
		}},
		"createdAt": "2026-01-01T00:00:00Z",
		"updatedAt": "2026-01-01T00:00:00Z",
	}
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码遗留供应商 %s 失败：%w", id, err)
	}
	return append(payload, '\n'), nil
}
