// Package custominject 提供参数化定向手调注入主题：
// 调用方通过 --custom-file 或 --custom-json 传入简洁 JSON 规格，
// 零改代码即可向隔离目录注入定制会话、消息与分支结构。
package custominject

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"devtools/eucli-testdata/engine"
)

const topicName = "custom-inject"

// Topic 是参数化定向注入主题。
type Topic struct{}

// New 创建定向注入主题实例。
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

// Category 返回主题分类：参数化定向手调数据。
func (*Topic) Category() engine.TopicCategory {
	return engine.CategoryCustom
}

// Description 返回主题简介。
func (*Topic) Description() string {
	return "参数化定向注入：按 JSON 规格向指定隔离目录写入定制会话、消息与分支"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}

// Generate 解析 JSON 规格并逐个会话落盘。
func (topic *Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := requireBatchContext(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	parsed, err := parseSpec(bc.CustomSpecRaw)
	if err != nil {
		return engine.TopicReport{}, err
	}
	roleID, err := resolveRoleID(ctx, bc, parsed.RoleID)
	if err != nil {
		return engine.TopicReport{}, err
	}
	summary, err := injectSessions(ctx, bc, roleID, parsed.Sessions)
	if err != nil {
		return engine.TopicReport{}, err
	}
	return engine.TopicReport{
		Summary: fmt.Sprintf("已按 JSON 规格向角色 %s 注入 %d 个定制会话", roleID, len(parsed.Sessions)),
		Counts: map[string]int{
			"sessions": summary.sessions,
			"messages": summary.messages,
			"branches": summary.branches,
			"errors":   summary.errors,
		},
		Notes: []string{"规格来源：--custom-file 或 --custom-json"},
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
	return nil
}

// resolveRoleID 优先使用规格显式指定的角色，缺省时回落到批次共享的默认角色。
func resolveRoleID(ctx context.Context, bc *engine.BatchContext, requested string) (string, error) {
	roleID := strings.TrimSpace(requested)
	if roleID == "" {
		roleID = strings.TrimSpace(bc.State.DefaultRoleID)
	}
	if roleID == "" {
		return "", errors.New("custom-inject 未指定 roleId，且共享状态缺少默认角色；请在规格中提供 roleId")
	}
	if _, err := bc.Storage.LoadRole(ctx, roleID); err != nil {
		return "", fmt.Errorf("custom-inject 指定的角色 %s 不存在或不可读：%w", roleID, err)
	}
	return roleID, nil
}
