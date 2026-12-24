// Package unrelatedblobs 提供确定性、可配置的非核心无关目录与大文件生成主题：
// 在数据目录中铺设 uploads/、workspaces/unrelated-blobs/、cache/ 等范围外文件与多 MB 大文件，
// 专门用于压测范围迁移备份排除与耗时红线。
package unrelatedblobs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"devtools/eucli-testdata/engine"
)

const topicName = "unrelated-blobs"

// Topic 是非核心无关目录与大文件压测主题。
type Topic struct{}

// New 创建 unrelated-blobs 主题实例。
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

// Category 返回主题分类：受控随机与压测数据。
func (*Topic) Category() engine.TopicCategory {
	return engine.CategorySynthetic
}

// Description 返回主题简介。
func (*Topic) Description() string {
	return "非核心无关目录与大文件集：在 uploads/、workspaces/unrelated-blobs/、cache/ 生成受控小文件与多 MB 二进制块"
}

// StandaloneRaw 表示该主题可叠加于常规当前态布局上运行。
func (*Topic) StandaloneRaw() bool {
	return false
}

// Generate 按 scale 与可选定向参数生成无关目录文件与多 MB 大文件。
func (*Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	spec, err := ParseSpec(DefaultSpec(bc.Scale), bc.CustomSpecRaw)
	if err != nil {
		return engine.TopicReport{}, err
	}
	summary, err := Populate(ctx, bc.OutDir, bc.Seed, bc.BatchPrefix, spec)
	if err != nil {
		return engine.TopicReport{}, err
	}
	return engine.TopicReport{
		Topic: topicName,
		Summary: fmt.Sprintf(
			"已在 %s 生成 %d 个小文件与 %d 个大文件（共 %d 字节）",
			strings.Join(summary.Directories, "、"),
			summary.SmallFiles, summary.Blobs, summary.TotalBytes,
		),
		Counts: map[string]int{
			"files":       summary.Files,
			"smallFiles":  summary.SmallFiles,
			"blobs":       summary.Blobs,
			"directories": len(summary.Directories),
		},
		Notes: []string{
			fmt.Sprintf("总字节数：%d；批次目录前缀：%s", summary.TotalBytes, bc.BatchPrefix),
		},
	}, nil
}
