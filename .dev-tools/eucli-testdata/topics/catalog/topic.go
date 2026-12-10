// Package catalog 提供 eucli-testdata 的实体骨架主题：
// 多协议供应商、模型组、角色、群组、工作区与会话收藏夹/桌面组织。
package catalog

import "devtools/eucli-testdata/engine"

const topicName = "catalog"

// Topic 是实体骨架生成器。
type Topic struct{}

// New 创建实体骨架主题实例。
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
	return "实体骨架：多协议供应商、模型组、角色、群组、工作区与桌面组织"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}
