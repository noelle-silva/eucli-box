// Package bulksessions 提供受控随机的压测数据主题：
// 以确定性 PRNG 与规模系数批量生成角色、群组与工作区会话，
// 覆盖长对话与多分支消息树，供性能压测与探索测试使用。
package bulksessions

import (
	"context"
	"errors"
	"fmt"

	"devtools/eucli-testdata/engine"
)

const topicName = "bulk-sessions"

// Topic 是受控随机压测数据主题。
type Topic struct{}

// New 创建压测数据主题实例。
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
	return "受控随机压测集：固定种子批量生成多角色/群组/工作区会话、长对话与分支树"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}

// Generate 按规模系数生成压测会话，并在报告中给出准确计数。
func (topic *Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := requireBatchContext(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	targets, err := resolveTargets(ctx, bc)
	if err != nil {
		return engine.TopicReport{}, err
	}
	scale := bc.Scale
	if scale < 1 {
		scale = 1
	}
	summary, err := generateAll(ctx, bc, targets, scale)
	if err != nil {
		return engine.TopicReport{}, err
	}
	return engine.TopicReport{
		Summary: fmt.Sprintf("按 scale=%d 生成 %d 个压测会话、%d 条消息与 %d 个分支节点", scale, summary.sessions, summary.messages, summary.branches),
		Counts: map[string]int{
			"sessions": summary.sessions,
			"messages": summary.messages,
			"branches": summary.branches,
		},
		Notes: []string{
			fmt.Sprintf("角色会话 %d 个，群组会话 %d 个，工作区会话 %d 个", summary.roleSessions, summary.groupSessions, summary.workspaceSessions),
		},
	}, nil
}

func requireBatchContext(ctx context.Context, bc *engine.BatchContext) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("生成已取消：%w", err)
	}
	if bc == nil {
		return errors.New("批次上下文不能为空")
	}
	if bc.Storage == nil {
		return errors.New("批次上下文缺少存储系统")
	}
	if bc.State == nil {
		return errors.New("批次共享状态不能为空")
	}
	if bc.RNG == nil {
		return errors.New("批次上下文缺少确定性随机源")
	}
	if bc.BaseTime.IsZero() {
		return errors.New("批次上下文缺少确定性基准时间")
	}
	return nil
}
