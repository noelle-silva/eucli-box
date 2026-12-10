package prompts

import (
	"context"
	"fmt"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// buildTaskNodes 构造覆盖四态、含两层子任务与复制高亮的任务树。
func buildTaskNodes(prefix string) []types.TaskNode {
	return []types.TaskNode{
		{
			ID:          prefix + "-task-design",
			Name:        "测试数据生成器阶段二",
			Description: "实体骨架与提示词生态主题的落地任务",
			Content:     "1. 实现 catalog 主题\n2. 实现 prompts-and-knowledge 主题\n3. 通过真实存储读回验证",
			Status:      types.TaskStatusDoing,
			Children: []types.TaskNode{
				{
					ID:      prefix + "-task-design-scope",
					Name:    "梳理主题规格",
					Content: "阅读任务文档并列出允许改动范围。",
					Status:  types.TaskStatusDone,
				},
				{
					ID:      prefix + "-task-design-catalog",
					Name:    "实现实体骨架原子",
					Content: "按真实存储接口写入供应商、模型组、角色与工作区。",
					Status:  types.TaskStatusDoing,
					Children: []types.TaskNode{{
						ID:      prefix + "-task-design-readback",
						Name:    "验证真实系统读回",
						Content: "用 datastorage 与 placeholdersystem 完整读回并核对计数。",
						Status:  types.TaskStatusTodo,
					}},
				},
			},
		},
		{
			ID:          prefix + "-task-legacy",
			Name:        "旧版结构样本归档",
			Description: "冻结历史版本样本，避免被当前结构覆盖",
			Content:     "将旧版迁移样本归档到独立目录，只保留读取验证。",
			Status:      types.TaskStatusArchived,
			Children: []types.TaskNode{{
				ID:      prefix + "-task-legacy-audit",
				Name:    "归档旧结构样本",
				Content: "核对旧结构文件并记录迁移前后差异。",
				Status:  types.TaskStatusArchived,
			}},
		},
		{
			ID:            prefix + "-task-docs",
			Name:          "补齐主题使用文档",
			Description:   "说明主题边界与 append 行为",
			Content:       "在主题 README 中补充主题职责、验证命令与追加规则。",
			Status:        types.TaskStatusDone,
			CopyHighlight: true,
			Children: []types.TaskNode{{
				ID:      prefix + "-task-docs-note",
				Name:    "补充主题说明",
				Content: "记录 catalog 与 prompts-and-knowledge 的消费关系。",
				Status:  types.TaskStatusDone,
			}},
		},
	}
}

// saveTaskTree 先读旧树、按节点 ID 合并根级，再整树写回。
func saveTaskTree(ctx context.Context, bc *engine.BatchContext, ownerID string, additions []types.TaskNode) (int, error) {
	previous, err := bc.Storage.LoadTaskTree(ctx, types.TaskScopeRole, ownerID)
	if err != nil {
		return 0, fmt.Errorf("读取既有任务树失败：%w", err)
	}
	merged := mergeTaskNodes(previous.Tasks, additions)
	if _, err := bc.Storage.SaveTaskTree(ctx, types.TaskScopeRole, ownerID, types.TaskTree{Tasks: merged}); err != nil {
		return 0, fmt.Errorf("写入任务树失败：%w", err)
	}
	return countTaskNodes(additions), nil
}

func mergeTaskNodes(previous []types.TaskNode, additions []types.TaskNode) []types.TaskNode {
	tasks := append([]types.TaskNode{}, previous...)
	seen := make(map[string]struct{}, len(previous))
	for _, node := range previous {
		seen[node.ID] = struct{}{}
	}
	for _, node := range additions {
		if _, exists := seen[node.ID]; exists {
			continue
		}
		seen[node.ID] = struct{}{}
		tasks = append(tasks, node)
	}
	return tasks
}

func countTaskNodes(nodes []types.TaskNode) int {
	count := len(nodes)
	for _, node := range nodes {
		count += countTaskNodes(node.Children)
	}
	return count
}
