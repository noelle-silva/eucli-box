// Package prompts 提供 eucli-testdata 的提示词与配置生态主题：
// 提示词库与收藏夹、Hook 提示词预设、占位符库、任务树、贴纸库与请求记录。
package prompts

import "devtools/eucli-testdata/engine"

const topicName = "prompts-and-knowledge"

// Topic 是提示词与配置生态生成器。
type Topic struct{}

// New 创建提示词与配置生态主题实例。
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
	return "提示词与配置生态：提示词库、Hook 预设、占位符、任务树、贴纸与请求记录"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}
