package bulksessions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"devtools/eucli-testdata/engine"
)

type targets struct {
	roleIDs      []string
	groupIDs     []string
	workspaceIDs []string
}

// resolveTargets 按「批次共享 > 存储实况」的顺序解析可写入的角色、群组与工作区。
// 共享切片为空时回落读取存储，确保 --append 批次能发现前批创建的实体。
func resolveTargets(ctx context.Context, bc *engine.BatchContext) (targets, error) {
	roleIDs, err := resolveRoleIDs(ctx, bc)
	if err != nil {
		return targets{}, err
	}
	groupIDs, err := resolveGroupIDs(ctx, bc)
	if err != nil {
		return targets{}, err
	}
	workspaceIDs, err := resolveWorkspaceIDs(ctx, bc)
	if err != nil {
		return targets{}, err
	}
	return targets{roleIDs: roleIDs, groupIDs: groupIDs, workspaceIDs: workspaceIDs}, nil
}

func resolveRoleIDs(ctx context.Context, bc *engine.BatchContext) ([]string, error) {
	ids := mergeUniqueIDs(bc.State.RoleIDs)
	if len(ids) == 0 {
		roles, err := bc.Storage.ListRoles(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取角色列表失败：%w", err)
		}
		for _, role := range roles {
			ids = appendUniqueID(ids, role.ID)
		}
	}
	ids = appendUniqueID(ids, bc.State.DefaultRoleID)
	if len(ids) == 0 {
		return nil, errors.New("bulk-sessions 需要至少一个角色；请先运行 base 或 catalog 主题")
	}
	return ids, nil
}

func resolveGroupIDs(ctx context.Context, bc *engine.BatchContext) ([]string, error) {
	ids := mergeUniqueIDs(bc.State.GroupIDs)
	if len(ids) > 0 {
		return ids, nil
	}
	groups, err := bc.Storage.ListChatGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取群组列表失败：%w", err)
	}
	for _, group := range groups {
		ids = appendUniqueID(ids, group.ID)
	}
	return ids, nil
}

func resolveWorkspaceIDs(ctx context.Context, bc *engine.BatchContext) ([]string, error) {
	ids := mergeUniqueIDs(bc.State.WorkspaceIDs)
	if len(ids) > 0 {
		return ids, nil
	}
	workspaces, err := bc.Storage.ListWorkspaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取工作区列表失败：%w", err)
	}
	for _, workspace := range workspaces {
		ids = appendUniqueID(ids, workspace.ID)
	}
	return ids, nil
}

func mergeUniqueIDs(values []string) []string {
	ids := make([]string, 0, len(values))
	for _, value := range values {
		ids = appendUniqueID(ids, value)
	}
	return ids
}

func appendUniqueID(ids []string, rawID string) []string {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return ids
	}
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}
