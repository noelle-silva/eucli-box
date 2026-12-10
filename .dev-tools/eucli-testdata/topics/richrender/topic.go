// Package richrender 提供高质量固化渲染用例主题：
// 以真实 datastorage 接口沉淀覆盖复杂 Markdown、数学公式与图表、
// 思考过程与原生工具链、多分支消息树的一整套精选会话。
package richrender

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

const (
	topicName    = "rich-render"
	mainBranchID = "main"
)

// Topic 是高质量固化渲染用例主题。
type Topic struct{}

// New 创建高质量固化渲染主题实例。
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
	return "高质量渲染全集：复杂 Markdown、数学公式与 Mermaid 图表、思考/工具/多模态、分支消息树"
}

// StandaloneRaw 表示该主题走常规当前态数据布局。
func (*Topic) StandaloneRaw() bool {
	return false
}

// buildRequest 是单个精选会话构建时的只读输入。
type buildRequest struct {
	ctx       context.Context
	batch     *engine.BatchContext
	roleID    string
	sessionID string
	prefix    string
	startedAt time.Time
}

// curatedSession 是单个精选会话的构建产物。
type curatedSession struct {
	messages    []types.Message
	metadata    map[string]string
	attachments int
	branches    int
}

type curatedBuilder struct {
	title string
	build func(request buildRequest) (curatedSession, error)
}

var curatedBuilders = []curatedBuilder{
	{title: "复杂 Markdown 与排版全集", build: buildMarkdownSession},
	{title: "数学公式与图表全集", build: buildDiagramSession},
	{title: "思考过程、原生工具链与多模态附件", build: buildTraceSession},
	{title: "多分支消息树样本", build: buildBranchSession},
}

// Generate 在目标角色下创建四类高质量固化渲染会话。
func (topic *Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := requireBatchContext(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	roleID, err := resolveTargetRoleID(ctx, bc)
	if err != nil {
		return engine.TopicReport{}, fmt.Errorf("rich-render 解析目标角色失败：%w", err)
	}
	counts := map[string]int{"sessions": 0, "messages": 0, "branches": 0, "attachments": 0}
	for index, builder := range curatedBuilders {
		sequence := index + 1
		title := fmt.Sprintf("%s %s", bc.BatchPrefix, builder.title)
		session, err := bc.Storage.CreateSession(ctx, roleID, title)
		if err != nil {
			return engine.TopicReport{}, fmt.Errorf("创建高质量渲染会话 %q 失败：%w", title, err)
		}
		startedAt := bc.BaseTime.Add(time.Duration(sequence) * time.Hour)
		payload, err := builder.build(buildRequest{
			ctx:       ctx,
			batch:     bc,
			roleID:    roleID,
			sessionID: session.ID,
			prefix:    fmt.Sprintf("td-%s-rich-%02d", bc.BatchPrefix, sequence),
			startedAt: startedAt,
		})
		if err != nil {
			return engine.TopicReport{}, fmt.Errorf("构建高质量渲染会话 %q 失败：%w", title, err)
		}
		session.Messages = payload.messages
		session.Metadata = payload.metadata
		session.Status = string(types.RunStatusCompleted)
		session.CreatedAt = startedAt
		session.UpdatedAt = messageEnd(startedAt, len(payload.messages))
		session.LastActive = session.UpdatedAt
		if err := bc.Storage.SaveSession(ctx, session); err != nil {
			return engine.TopicReport{}, fmt.Errorf("保存高质量渲染会话 %q 失败：%w", title, err)
		}
		counts["sessions"]++
		counts["messages"] += len(payload.messages)
		counts["branches"] += payload.branches
		counts["attachments"] += payload.attachments
	}
	return engine.TopicReport{
		Summary: "已生成 4 类高质量固化渲染会话：复杂 Markdown、数学与图表、思考/工具/多模态、分支消息树",
		Counts:  counts,
		Notes:   []string{"目标角色：" + roleID},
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

// resolveTargetRoleID 优先使用批次共享的默认角色，其次使用共享角色列表，
// 最后回落到存储中的首个真实角色。
func resolveTargetRoleID(ctx context.Context, bc *engine.BatchContext) (string, error) {
	if roleID := strings.TrimSpace(bc.State.DefaultRoleID); roleID != "" {
		return roleID, nil
	}
	for _, candidate := range bc.State.RoleIDs {
		if roleID := strings.TrimSpace(candidate); roleID != "" {
			return roleID, nil
		}
	}
	roles, err := bc.Storage.ListRoles(ctx)
	if err != nil {
		return "", fmt.Errorf("读取角色列表失败：%w", err)
	}
	for _, role := range roles {
		if roleID := strings.TrimSpace(role.ID); roleID != "" {
			return roleID, nil
		}
	}
	return "", errors.New("目标目录没有任何角色；请先运行 base 或 catalog 主题")
}

func messageEnd(start time.Time, count int) time.Time {
	return start.Add(time.Duration(count+1) * time.Minute)
}

func newTextMessage(id string, messageType string, content string, at time.Time) types.Message {
	return types.Message{
		ID:        id,
		Type:      messageType,
		Content:   content,
		BranchID:  mainBranchID,
		CreatedAt: at,
		UpdatedAt: at,
	}
}

func newUserMessage(id string, content string, at time.Time) types.Message {
	return newTextMessage(id, "user", content, at)
}

func newAssistantMessage(id string, content string, at time.Time) types.Message {
	return newTextMessage(id, "assistant", content, at)
}
