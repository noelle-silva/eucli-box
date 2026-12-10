// Package base 提供 eucli-testdata 的必备基底主题：
// 写入最小可启动的数据版本、供应商、模型组、角色与长期访问 Key。
package base

import "devtools/eucli-testdata/engine"

const (
	providerID    = "td-base-provider"
	modelID       = "td-base-model"
	apiKeyID      = "td-base-api-key"
	modelGroupID  = "td-base-model-group"
	roleID        = "td-base-role"
	promptID      = "td-base-prompt"
	accessKeyName = "testdata-default-key"
)

// Topic 是必备基底生成器。
type Topic struct{}

// New 创建必备基底主题实例。
func New() *Topic {
	return &Topic{}
}

func init() {
	engine.RegisterTopic(New())
}

// Name 返回主题名。
func (*Topic) Name() string {
	return "base"
}

// Category 返回主题分类：必备基底。
func (*Topic) Category() engine.TopicCategory {
	return engine.CategoryBase
}

// Description 返回主题简介。
func (*Topic) Description() string {
	return "必备基底：数据版本、供应商、模型组、角色与长期访问 Key"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}
