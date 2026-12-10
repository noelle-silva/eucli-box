package datastorage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"eucli-box/pkg/types"
)

func (s *system) LoadSessionFavorites(ctx context.Context) (types.SessionFavorites, error) {
	target := s.paths.sessionFavoritesFile()
	if !dataFileExists(target) {
		return defaultSessionFavorites(), nil
	}
	favorites, err := readJSON[types.SessionFavorites](ctx, target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultSessionFavorites(), nil
		}
		return types.SessionFavorites{}, err
	}
	return normalizeSessionFavorites(favorites)
}

func (s *system) SaveSessionFavorites(ctx context.Context, favorites types.SessionFavorites) (types.SessionFavorites, error) {
	normalized, err := normalizeSessionFavorites(favorites)
	if err != nil {
		return types.SessionFavorites{}, err
	}
	if err := writeJSON(ctx, s.paths.sessionFavoritesFile(), normalized); err != nil {
		return types.SessionFavorites{}, err
	}
	return normalized, nil
}

func (s *system) ensureSessionFavoritesFile(ctx context.Context) error {
	if dataFileExists(s.paths.sessionFavoritesFile()) {
		return nil
	}
	if err := writeJSON(ctx, s.paths.sessionFavoritesFile(), defaultSessionFavorites()); err != nil {
		return storageInitFailed("failed to write session favorites", err)
	}
	return nil
}

func defaultSessionFavorites() types.SessionFavorites {
	return types.SessionFavorites{Folders: []types.SessionFavoriteFolder{}, ChatRefsByFolderID: map[string][]types.SessionFavoriteChatRef{}}
}

func normalizeSessionFavorites(favorites types.SessionFavorites) (types.SessionFavorites, error) {
	if len(favorites.Folders) > 1000 {
		return types.SessionFavorites{}, storageInvalid("too many favorite folders", nil)
	}
	out := defaultSessionFavorites()
	out.Folders = make([]types.SessionFavoriteFolder, 0, len(favorites.Folders))
	folderIDs := map[string]struct{}{}
	parentByID := map[string]string{}
	for _, folder := range favorites.Folders {
		normalized, err := normalizeSessionFavoriteFolder(folder, folderIDs, parentByID)
		if err != nil {
			return types.SessionFavorites{}, err
		}
		out.Folders = append(out.Folders, normalized)
	}
	if err := validateSessionFavoriteParents(out.Folders, folderIDs); err != nil {
		return types.SessionFavorites{}, err
	}
	if err := validateSessionFavoriteCycles(out.Folders, parentByID); err != nil {
		return types.SessionFavorites{}, err
	}
	if err := normalizeSessionFavoriteRefs(&out, favorites.ChatRefsByFolderID, folderIDs); err != nil {
		return types.SessionFavorites{}, err
	}
	return out, nil
}

// normalizeSessionFavoriteFolder 归一化单个收藏夹并登记其 id 与父级关系。
func normalizeSessionFavoriteFolder(folder types.SessionFavoriteFolder, folderIDs map[string]struct{}, parentByID map[string]string) (types.SessionFavoriteFolder, error) {
	id, err := cleanID(folder.ID)
	if err != nil {
		return types.SessionFavoriteFolder{}, storageInvalid("favorite folder id is invalid", err)
	}
	if _, exists := folderIDs[id]; exists {
		return types.SessionFavoriteFolder{}, storageInvalid("favorite folder id is duplicated", nil)
	}
	name := strings.Join(strings.Fields(folder.Name), " ")
	if err := validateSessionFavoriteFolderName(name); err != nil {
		return types.SessionFavoriteFolder{}, err
	}
	if folder.CreatedAt <= 0 || folder.UpdatedAt <= 0 {
		return types.SessionFavoriteFolder{}, storageInvalid("favorite folder timestamps are required", nil)
	}
	parentID, err := normalizeSessionFavoriteParentID(folder.ParentID, id)
	if err != nil {
		return types.SessionFavoriteFolder{}, err
	}
	folderIDs[id] = struct{}{}
	parentByID[id] = parentID
	return types.SessionFavoriteFolder{ID: id, Name: name, ParentID: parentID, CreatedAt: folder.CreatedAt, UpdatedAt: folder.UpdatedAt}, nil
}

// normalizeSessionFavoriteParentID 归一化父收藏夹 id，并拒绝自指。
func normalizeSessionFavoriteParentID(rawParentID string, id string) (string, error) {
	parentID := strings.TrimSpace(rawParentID)
	if parentID == "" {
		return "", nil
	}
	parentID, err := cleanID(parentID)
	if err != nil {
		return "", storageInvalid("favorite folder parent id is invalid", err)
	}
	if parentID == id {
		return "", storageInvalid("favorite folder cannot parent itself", nil)
	}
	return parentID, nil
}

// validateSessionFavoriteParents 校验每个父收藏夹 id 都指向已存在的收藏夹。
func validateSessionFavoriteParents(folders []types.SessionFavoriteFolder, folderIDs map[string]struct{}) error {
	for _, folder := range folders {
		if folder.ParentID == "" {
			continue
		}
		if _, exists := folderIDs[folder.ParentID]; !exists {
			return storageInvalid("favorite folder parent does not exist", nil)
		}
	}
	return nil
}

// validateSessionFavoriteCycles 沿父级链检测收藏夹层级中的环。
func validateSessionFavoriteCycles(folders []types.SessionFavoriteFolder, parentByID map[string]string) error {
	for _, folder := range folders {
		seen := map[string]struct{}{folder.ID: {}}
		for cur := parentByID[folder.ID]; cur != ""; cur = parentByID[cur] {
			if _, exists := seen[cur]; exists {
				return storageInvalid("favorite folder parent cycle detected", nil)
			}
			seen[cur] = struct{}{}
		}
	}
	return nil
}

// normalizeSessionFavoriteRefs 校验会话收藏引用并归一化到对应收藏夹。
func normalizeSessionFavoriteRefs(out *types.SessionFavorites, refsByFolderID map[string][]types.SessionFavoriteChatRef, folderIDs map[string]struct{}) error {
	if refsByFolderID == nil {
		refsByFolderID = map[string][]types.SessionFavoriteChatRef{}
	}
	for folderID := range refsByFolderID {
		if _, exists := folderIDs[folderID]; !exists {
			return storageInvalid("favorite chat refs reference unknown folder", nil)
		}
	}
	for _, folder := range out.Folders {
		refs, err := normalizeSessionFavoriteChatRefs(refsByFolderID[folder.ID])
		if err != nil {
			return err
		}
		out.ChatRefsByFolderID[folder.ID] = refs
	}
	return nil
}

func validateSessionFavoriteFolderName(name string) error {
	if name == "" {
		return storageInvalid("favorite folder name is required", nil)
	}
	if len([]rune(name)) > 60 {
		return storageInvalid("favorite folder name is too long", nil)
	}
	if strings.ContainsAny(name, "/\\\n\r") {
		return storageInvalid("favorite folder name contains unsupported characters", nil)
	}
	return nil
}

func normalizeSessionFavoriteChatRefs(refs []types.SessionFavoriteChatRef) ([]types.SessionFavoriteChatRef, error) {
	if len(refs) > 5000 {
		return nil, storageInvalid("too many favorite chat refs", nil)
	}
	out := make([]types.SessionFavoriteChatRef, 0, len(refs))
	seen := map[string]struct{}{}
	for _, ref := range refs {
		kind := strings.TrimSpace(ref.TargetKind)
		if kind != "role" && kind != "group" && kind != "workspace" {
			return nil, storageInvalid("favorite chat target kind is invalid", nil)
		}
		targetID, err := cleanID(ref.TargetID)
		if err != nil {
			return nil, storageInvalid("favorite chat target id is invalid", err)
		}
		chatID, err := cleanID(ref.ChatID)
		if err != nil {
			return nil, storageInvalid("favorite chat id is invalid", err)
		}
		roleID := strings.TrimSpace(ref.RoleID)
		if kind == "workspace" {
			if roleID == "" {
				return nil, storageInvalid("favorite chat role id is required", nil)
			}
			if roleID, err = cleanID(roleID); err != nil {
				return nil, storageInvalid("favorite chat role id is invalid", err)
			}
		} else if roleID != "" {
			return nil, storageInvalid("favorite chat role id is only allowed for workspace", nil)
		}
		if ref.AddedAt <= 0 {
			return nil, storageInvalid("favorite chat added timestamp is required", nil)
		}
		key := fmt.Sprintf("%s::%s::%s::%s", kind, targetID, roleID, chatID)
		if _, exists := seen[key]; exists {
			return nil, storageInvalid("favorite chat ref is duplicated", nil)
		}
		seen[key] = struct{}{}
		out = append(out, types.SessionFavoriteChatRef{TargetKind: kind, TargetID: targetID, RoleID: roleID, ChatID: chatID, AddedAt: ref.AddedAt})
	}
	return out, nil
}
