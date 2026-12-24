package catalog

import (
	"context"
	"fmt"
	"os"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// persistBlueprint 按实体域依次落盘：每个域独立完成读旧、合并、写新，
// 任何一步失败都立即返回，不留下继续写入的中间态。
func persistBlueprint(ctx context.Context, bc *engine.BatchContext, plan *blueprint) error {
	if err := persistProviders(ctx, bc, plan.providers); err != nil {
		return err
	}
	if err := persistModelGroups(ctx, bc, plan.modelGroups); err != nil {
		return err
	}
	if err := persistRoles(ctx, bc, plan.roles); err != nil {
		return err
	}
	if err := persistRoleAvatars(ctx, bc, plan.roleAvatars); err != nil {
		return err
	}
	if err := persistWorkspaces(ctx, bc, plan.workspaces); err != nil {
		return err
	}
	if err := persistWorkspaceIcons(ctx, bc, plan.workspaceIcons); err != nil {
		return err
	}
	if err := persistSessionFavorites(ctx, bc, plan.favorites); err != nil {
		return err
	}
	return persistSessionDesks(ctx, bc, plan.desks)
}

func persistProviders(ctx context.Context, bc *engine.BatchContext, providers []types.Provider) error {
	for _, provider := range providers {
		if err := bc.Storage.SaveProvider(ctx, provider); err != nil {
			return fmt.Errorf("写入供应商 %s 失败：%w", provider.ID, err)
		}
	}
	return nil
}

func persistModelGroups(ctx context.Context, bc *engine.BatchContext, additions []types.ModelGroup) error {
	previous, err := bc.Storage.LoadModelGroups(ctx)
	if err != nil {
		return fmt.Errorf("读取既有模型组失败：%w", err)
	}
	merged := mergeModelGroups(previous, additions)
	if _, err := bc.Storage.SaveModelGroups(ctx, merged); err != nil {
		return fmt.Errorf("写入模型组失败：%w", err)
	}
	return nil
}

func mergeModelGroups(previous []types.ModelGroup, additions []types.ModelGroup) []types.ModelGroup {
	merged := append([]types.ModelGroup{}, previous...)
	seen := make(map[string]struct{}, len(previous))
	for _, group := range previous {
		seen[group.ID] = struct{}{}
	}
	for _, group := range additions {
		if _, exists := seen[group.ID]; exists {
			continue
		}
		seen[group.ID] = struct{}{}
		merged = append(merged, group)
	}
	return merged
}

func persistRoles(ctx context.Context, bc *engine.BatchContext, roles []types.Role) error {
	for _, role := range roles {
		if err := bc.Storage.SaveRole(ctx, role); err != nil {
			return fmt.Errorf("写入角色 %s 失败：%w", role.ID, err)
		}
	}
	return nil
}

func persistRoleAvatars(ctx context.Context, bc *engine.BatchContext, avatars []assetRef) error {
	for _, avatar := range avatars {
		if err := bc.Storage.SaveRoleAvatar(ctx, avatar.ownerID, avatar.dataURL); err != nil {
			return fmt.Errorf("写入角色 %s 头像失败：%w", avatar.ownerID, err)
		}
	}
	return nil
}

// persistWorkspaces 先确保登记的沙箱目录真实存在，再写入工作区实体，
// 让 WorkspaceHealth 探测呈健康态。
func persistWorkspaces(ctx context.Context, bc *engine.BatchContext, workspaces []types.Workspace) error {
	for _, workspace := range workspaces {
		for _, directory := range workspace.Directories {
			if err := os.MkdirAll(directory.Path, 0o755); err != nil {
				return fmt.Errorf("创建沙箱目录 %s 失败：%w", directory.Path, err)
			}
		}
		if err := bc.Storage.SaveWorkspace(ctx, workspace); err != nil {
			return fmt.Errorf("写入工作区 %s 失败：%w", workspace.ID, err)
		}
	}
	return nil
}

func persistWorkspaceIcons(ctx context.Context, bc *engine.BatchContext, icons []iconAsset) error {
	for _, icon := range icons {
		if err := bc.Storage.SaveWorkspaceIcon(ctx, icon.workspaceID, icon.content); err != nil {
			return fmt.Errorf("写入工作区 %s 图标失败：%w", icon.workspaceID, err)
		}
	}
	return nil
}

func persistSessionFavorites(ctx context.Context, bc *engine.BatchContext, additions types.SessionFavorites) error {
	previous, err := bc.Storage.LoadSessionFavorites(ctx)
	if err != nil {
		return fmt.Errorf("读取既有会话收藏夹失败：%w", err)
	}
	merged := mergeSessionFavorites(previous, additions)
	if _, err := bc.Storage.SaveSessionFavorites(ctx, merged); err != nil {
		return fmt.Errorf("写入会话收藏夹失败：%w", err)
	}
	return nil
}

func mergeSessionFavorites(previous types.SessionFavorites, additions types.SessionFavorites) types.SessionFavorites {
	folders := append([]types.SessionFavoriteFolder{}, previous.Folders...)
	seen := make(map[string]struct{}, len(previous.Folders))
	for _, folder := range previous.Folders {
		seen[folder.ID] = struct{}{}
	}
	for _, folder := range additions.Folders {
		if _, exists := seen[folder.ID]; exists {
			continue
		}
		seen[folder.ID] = struct{}{}
		folders = append(folders, folder)
	}
	refs := make(map[string][]types.SessionFavoriteChatRef, len(previous.ChatRefsByFolderID)+len(additions.ChatRefsByFolderID))
	for folderID, items := range previous.ChatRefsByFolderID {
		refs[folderID] = items
	}
	for folderID, items := range additions.ChatRefsByFolderID {
		if _, exists := refs[folderID]; exists {
			continue
		}
		refs[folderID] = items
	}
	return types.SessionFavorites{Folders: folders, ChatRefsByFolderID: refs}
}

func persistSessionDesks(ctx context.Context, bc *engine.BatchContext, additions types.SessionDesks) error {
	previous, err := bc.Storage.LoadSessionDesks(ctx)
	if err != nil {
		return fmt.Errorf("读取既有会话桌面失败：%w", err)
	}
	merged := mergeSessionDesks(previous, additions)
	if _, err := bc.Storage.SaveSessionDesks(ctx, merged); err != nil {
		return fmt.Errorf("写入会话桌面失败：%w", err)
	}
	return nil
}

func mergeSessionDesks(previous types.SessionDesks, additions types.SessionDesks) types.SessionDesks {
	desks := append([]types.SessionDesk{}, previous.Desks...)
	deskIndexByID := make(map[string]int, len(desks))
	seenGroups := map[string]struct{}{}
	for i, desk := range desks {
		deskIndexByID[desk.ID] = i
		for _, item := range desk.Items {
			if item.Group != nil {
				seenGroups[item.Group.ID] = struct{}{}
			}
		}
	}
	for _, addition := range additions.Desks {
		if idx, exists := deskIndexByID[addition.ID]; exists {
			mergedItems := append([]types.SessionDeskItem{}, desks[idx].Items...)
			for _, item := range addition.Items {
				if item.Group != nil {
					if _, dup := seenGroups[item.Group.ID]; dup {
						continue
					}
					seenGroups[item.Group.ID] = struct{}{}
				}
				mergedItems = append(mergedItems, item)
			}
			desks[idx].Items = mergedItems
			if addition.UpdatedAt > desks[idx].UpdatedAt {
				desks[idx].UpdatedAt = addition.UpdatedAt
			}
			continue
		}
		filtered := make([]types.SessionDeskItem, 0, len(addition.Items))
		for _, item := range addition.Items {
			if item.Group != nil {
				if _, dup := seenGroups[item.Group.ID]; dup {
					continue
				}
				seenGroups[item.Group.ID] = struct{}{}
			}
			filtered = append(filtered, item)
		}
		addition.Items = filtered
		deskIndexByID[addition.ID] = len(desks)
		desks = append(desks, addition)
	}
	return types.SessionDesks{Desks: desks}
}

func countDeskItems(desks types.SessionDesks) int {
	total := 0
	for _, desk := range desks.Desks {
		total += len(desk.Items)
	}
	return total
}
