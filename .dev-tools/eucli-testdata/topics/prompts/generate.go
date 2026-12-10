package prompts

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// ownerScopes 是本批次提示词与任务数据的归属作用域。
type ownerScopes struct {
	roleID      string
	workspaceID string
}

// Generate 写入提示词库、Hook 预设、占位符库、任务树、贴纸库与请求记录。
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
	if bc.Storage == nil || bc.Placeholders == nil {
		return engine.TopicReport{}, errors.New("批次上下文缺少数据存储或占位符系统")
	}
	scopes, notes, err := resolveScopes(ctx, bc)
	if err != nil {
		return engine.TopicReport{}, err
	}
	prefix := "td-" + bc.BatchPrefix
	counts := make(map[string]int)
	if err := saveScopePrompts(ctx, bc, scopes, prefix, counts, &notes); err != nil {
		return engine.TopicReport{}, err
	}
	hookCount, err := saveHookPromptPresets(ctx, bc, buildHookPromptPresets(prefix, bc.BaseTime))
	if err != nil {
		return engine.TopicReport{}, err
	}
	counts["hookPromptPresets"] = hookCount
	placeholderCount, err := savePlaceholders(ctx, bc, buildPlaceholderLibrary(prefix, bc.BaseTime))
	if err != nil {
		return engine.TopicReport{}, err
	}
	counts["placeholders"] = placeholderCount
	taskCount, err := saveTaskTree(ctx, bc, scopes.roleID, buildTaskNodes(prefix))
	if err != nil {
		return engine.TopicReport{}, err
	}
	counts["taskNodes"] = taskCount
	categoryCount, stickerCount, err := saveStickers(ctx, bc, prefix)
	if err != nil {
		return engine.TopicReport{}, err
	}
	counts["stickerCategories"] = categoryCount
	counts["stickers"] = stickerCount
	recordCount, err := saveRequestRecords(ctx, bc, buildRequestRecords(prefix, bc.BaseTime))
	if err != nil {
		return engine.TopicReport{}, err
	}
	counts["requestRecords"] = recordCount
	notes = append(notes, "占位符库校验通过：Problems = 0")
	return engine.TopicReport{
		Topic:   topicName,
		Summary: "已写入提示词与配置生态：提示词库、Hook 预设、占位符、任务树、贴纸与请求记录",
		Counts:  counts,
		Notes:   notes,
	}, nil
}

// resolveScopes 解析角色与工作区归属：
// 角色取批次默认角色；工作区优先取批次共享状态，其次回落到既有首个工作区。
func resolveScopes(ctx context.Context, bc *engine.BatchContext) (ownerScopes, []string, error) {
	roleID := strings.TrimSpace(bc.State.DefaultRoleID)
	if roleID == "" {
		return ownerScopes{}, nil, errors.New("批次共享状态缺少默认角色 ID，无法写入提示词生态；请先运行 base 主题")
	}
	for _, id := range bc.State.WorkspaceIDs {
		if workspaceID := strings.TrimSpace(id); workspaceID != "" {
			return ownerScopes{roleID: roleID, workspaceID: workspaceID}, nil, nil
		}
	}
	workspaces, err := bc.Storage.ListWorkspaces(ctx)
	if err != nil {
		return ownerScopes{}, nil, fmt.Errorf("读取既有工作区失败：%w", err)
	}
	workspaceID := ""
	for _, workspace := range workspaces {
		if id := strings.TrimSpace(workspace.ID); id != "" {
			workspaceID = id
			break
		}
	}
	notes := []string{}
	if workspaceID == "" {
		notes = append(notes, "工作区作用域为空：没有可挂接的既有工作区")
	}
	return ownerScopes{roleID: roleID, workspaceID: workspaceID}, notes, nil
}

// saveScopePrompts 写入角色作用域与（存在时）工作区作用域的提示词库与收藏夹。
func saveScopePrompts(ctx context.Context, bc *engine.BatchContext, scopes ownerScopes, prefix string, counts map[string]int, notes *[]string) error {
	roleData := buildRoleScopePrompts(prefix)
	if err := savePromptScope(ctx, bc, types.PromptScopeRole, scopes.roleID, roleData); err != nil {
		return err
	}
	counts["prompts"] += len(roleData.library.Prompts)
	counts["promptFolders"] += len(roleData.folders.Folders)
	if scopes.workspaceID == "" {
		*notes = append(*notes, "未发现工作区：本批次仅写入角色作用域提示词")
		return nil
	}
	workspaceData := buildWorkspaceScopePrompts(prefix)
	if err := savePromptScope(ctx, bc, types.PromptScopeWorkspace, scopes.workspaceID, workspaceData); err != nil {
		return err
	}
	counts["prompts"] += len(workspaceData.library.Prompts)
	counts["promptFolders"] += len(workspaceData.folders.Folders)
	return nil
}
