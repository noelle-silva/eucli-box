// Package providerplugins 提供 v1.4.0 双模供应商与供应商插件登记项测试数据主题：
// 生成合法的 API 模式 + 供应商插件模式双模供应商、双模混合兜底模型组，
// 以及符合 provider-plugin-system 契约的插件启停状态、清单快照与实例隔离目录。
package providerplugins

import (
	"context"
	"errors"
	"fmt"

	"devtools/eucli-testdata/engine"
)

const topicName = "provider-plugins"

// Topic 是 v1.4.0 双模供应商与插件状态主题。
type Topic struct{}

// New 创建 provider-plugins 主题实例。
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

// Category 返回主题分类：高质量固化用例。
func (*Topic) Category() engine.TopicCategory {
	return engine.CategoryCurated
}

// Description 返回主题简介。
func (*Topic) Description() string {
	return "双模供应商与插件登记集：合法 v1.4.0 API/插件双模供应商、混合兜底模型组与插件启停状态登记项"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}

// Generate 写入双模供应商、混合模型组及插件状态登记项，并把权威 ID 注册到批次共享状态。
func (*Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := ctx.Err(); err != nil {
		return engine.TopicReport{}, fmt.Errorf("生成已取消：%w", err)
	}
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	if bc.Storage == nil {
		return engine.TopicReport{}, errors.New("批次上下文缺少数据存储系统")
	}
	if bc.State == nil {
		return engine.TopicReport{}, errors.New("批次共享状态不能为空")
	}

	plan := buildBlueprint(bc)
	instanceCount, err := persistBlueprint(ctx, bc, plan)
	if err != nil {
		return engine.TopicReport{}, err
	}
	for _, provider := range plan.providers {
		bc.State.ProviderIDs = append(bc.State.ProviderIDs, provider.ID)
	}
	for _, group := range plan.modelGroups {
		bc.State.ModelGroupIDs = append(bc.State.ModelGroupIDs, group.ID)
	}

	return engine.TopicReport{
		Topic:   topicName,
		Summary: fmt.Sprintf("已写入 %d 个双模供应商、%d 个混合模型组与 %d 个插件登记项", len(plan.providers), len(plan.modelGroups), len(plan.plugins)),
		Counts: map[string]int{
			"providers":       len(plan.providers),
			"modelGroups":     len(plan.modelGroups),
			"pluginEntries":   len(plan.plugins),
			"pluginInstances": instanceCount,
		},
		Notes: []string{
			"覆盖 api 与 provider_plugin 双接入模式及多协议模型登记",
			"插件状态与实例目录位于 provider-plugins-data/，符合 provider-plugin-system 契约",
		},
	}, nil
}
