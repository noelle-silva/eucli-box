package catalog

import (
	"context"
	"errors"
	"fmt"

	"devtools/eucli-testdata/engine"
)

// Generate 生成一批实体骨架，并把权威实体 ID 登记到批次共享状态。
func (*Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := ctx.Err(); err != nil {
		return engine.TopicReport{}, fmt.Errorf("生成已取消：%w", err)
	}
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	if bc.State == nil {
		return engine.TopicReport{}, errors.New("批次共享状态不能为空")
	}
	if bc.Storage == nil {
		return engine.TopicReport{}, errors.New("批次上下文缺少数据存储系统")
	}
	plan, err := buildBlueprint(bc)
	if err != nil {
		return engine.TopicReport{}, fmt.Errorf("构造实体骨架失败：%w", err)
	}
	if err := persistBlueprint(ctx, bc, plan); err != nil {
		return engine.TopicReport{}, err
	}
	registerState(bc.State, plan)
	return engine.TopicReport{
		Topic:   topicName,
		Summary: "已写入实体骨架：供应商、模型组、角色、群组、工作区与会话组织",
		Counts: map[string]int{
			"providers":       len(plan.providers),
			"modelGroups":     len(plan.modelGroups),
			"roles":           len(plan.roles),
			"roleAvatars":     len(plan.roleAvatars),
			"groups":          len(plan.groups),
			"groupAvatars":    len(plan.groupAvatars),
			"workspaces":      len(plan.workspaces),
			"workspaceIcons":  len(plan.workspaceIcons),
			"favoriteFolders": len(plan.favorites.Folders),
			"deskGroups":      len(plan.desks.Items),
		},
		Notes: []string{
			"实体 ID 均携带批次前缀 " + bc.BatchPrefix + "，--append 不覆盖前序批次",
			"群组模式采用存储层认的 roundRobin 与 random 取值",
			"会话收藏夹与桌面分组为结构骨架，真实会话由会话主题写入",
		},
	}, nil
}

// registerState 把本批次写入的权威实体 ID 追加到共享状态，供同批次后续主题消费。
func registerState(state *engine.SharedState, plan *blueprint) {
	for _, provider := range plan.providers {
		state.ProviderIDs = append(state.ProviderIDs, provider.ID)
	}
	for _, group := range plan.modelGroups {
		state.ModelGroupIDs = append(state.ModelGroupIDs, group.ID)
	}
	for _, role := range plan.roles {
		state.RoleIDs = append(state.RoleIDs, role.ID)
	}
	for _, group := range plan.groups {
		state.GroupIDs = append(state.GroupIDs, group.ID)
	}
	for _, workspace := range plan.workspaces {
		state.WorkspaceIDs = append(state.WorkspaceIDs, workspace.ID)
	}
}
