package datastorage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"eucli-box/pkg/types"
)

const (
	maxSessionDesks             = 100
	maxSessionDeskNameRunes     = 60
	maxSessionDeskItems         = 5000
	maxSessionDeskGroups        = 1000
	maxSessionDeskGroupChats    = 5000
	maxSessionDeskGroupRunes    = 60
	maxSessionDeskColorBytes    = 40
	defaultSessionDeskTimestamp = 1
)

// 桌面与分组共用受限样式颜色标记：十六进制或 css 颜色函数，不接受任意字符串。
var sessionDeskColorPattern = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|(hsl|hsla|rgb|rgba)\(\s*[0-9.,%\s]+\))$`)

func (s *system) LoadSessionDesks(ctx context.Context) (types.SessionDesks, error) {
	target := s.paths.sessionDesksFile()
	if !dataFileExists(target) {
		return defaultSessionDesks(), nil
	}
	desks, err := readJSON[types.SessionDesks](ctx, target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultSessionDesks(), nil
		}
		return types.SessionDesks{}, err
	}
	return normalizeSessionDesks(desks)
}

func (s *system) SaveSessionDesks(ctx context.Context, desks types.SessionDesks) (types.SessionDesks, error) {
	normalized, err := normalizeSessionDesks(desks)
	if err != nil {
		return types.SessionDesks{}, err
	}
	if err := writeJSON(ctx, s.paths.sessionDesksFile(), normalized); err != nil {
		return types.SessionDesks{}, err
	}
	return normalized, nil
}

func (s *system) ensureSessionDesksFile(ctx context.Context) error {
	if dataFileExists(s.paths.sessionDesksFile()) {
		return nil
	}
	if err := writeJSON(ctx, s.paths.sessionDesksFile(), defaultSessionDesks()); err != nil {
		return storageInitFailed("failed to write session desks", err)
	}
	return nil
}

func defaultSessionDesks() types.SessionDesks {
	return types.SessionDesks{
		Desks: []types.SessionDesk{
			{
				ID:        types.DefaultSessionDeskID,
				Name:      types.DefaultSessionDeskName,
				Items:     []types.SessionDeskItem{},
				CreatedAt: defaultSessionDeskTimestamp,
				UpdatedAt: defaultSessionDeskTimestamp,
			},
		},
	}
}

// normalizeSessionDesks 是工作桌面唯一的写入闸门（仅认当前 v1.2.0 多桌面结构）。
//
// 核心约束：
//   - 至少保留 1 张桌面，桌面 ID 全集合唯一；
//   - 单张桌面内同一会话只出现一次，不同桌面之间可共存；
//   - 分组 ID 跨桌面保持唯一，避免跨桌面迁移或定位冲突。
func normalizeSessionDesks(desks types.SessionDesks) (types.SessionDesks, error) {
	if len(desks.Desks) == 0 {
		return types.SessionDesks{}, storageInvalid("at least one desk is required", nil)
	}
	if len(desks.Desks) > maxSessionDesks {
		return types.SessionDesks{}, storageInvalid("too many desks", nil)
	}

	out := make([]types.SessionDesk, 0, len(desks.Desks))
	seenDesks := make(map[string]struct{}, len(desks.Desks))
	seenGroups := map[string]struct{}{}

	for _, desk := range desks.Desks {
		normalized, err := normalizeSessionDesk(desk, seenGroups)
		if err != nil {
			return types.SessionDesks{}, err
		}
		if _, exists := seenDesks[normalized.ID]; exists {
			return types.SessionDesks{}, storageInvalid("desk id is duplicated", nil)
		}
		seenDesks[normalized.ID] = struct{}{}
		out = append(out, normalized)
	}
	return types.SessionDesks{Desks: out}, nil
}

func normalizeSessionDesk(desk types.SessionDesk, seenGroups map[string]struct{}) (types.SessionDesk, error) {
	id, err := cleanID(desk.ID)
	if err != nil {
		return types.SessionDesk{}, storageInvalid("desk id is invalid", err)
	}
	name := strings.Join(strings.Fields(desk.Name), " ")
	if err := validateSessionDeskLabel("desk name", name, maxSessionDeskNameRunes); err != nil {
		return types.SessionDesk{}, err
	}
	color, err := normalizeSessionDeskColor("desk color", desk.Color)
	if err != nil {
		return types.SessionDesk{}, err
	}
	if desk.CreatedAt <= 0 || desk.UpdatedAt <= 0 {
		return types.SessionDesk{}, storageInvalid("desk timestamps are required", nil)
	}
	items, err := normalizeSessionDeskItems(desk.Items, seenGroups)
	if err != nil {
		return types.SessionDesk{}, err
	}
	return types.SessionDesk{
		ID:        id,
		Name:      name,
		Color:     color,
		Items:     items,
		CreatedAt: desk.CreatedAt,
		UpdatedAt: desk.UpdatedAt,
	}, nil
}

func normalizeSessionDeskItems(items []types.SessionDeskItem, seenGroups map[string]struct{}) ([]types.SessionDeskItem, error) {
	if len(items) > maxSessionDeskItems {
		return nil, storageInvalid("too many desk items", nil)
	}

	out := make([]types.SessionDeskItem, 0, len(items))
	// 单张桌面内同一会话只允许出现一次；不同桌面彼此独立。
	seenChats := map[string]struct{}{}
	groupCount := 0

	for _, item := range items {
		switch strings.TrimSpace(item.Type) {
		case types.SessionDeskItemChat:
			if item.Chat == nil {
				return nil, storageInvalid("desk chat item is missing its reference", nil)
			}
			if item.Group != nil {
				return nil, storageInvalid("desk chat item cannot carry a group", nil)
			}
			ref, err := normalizeSessionDeskChatRef(*item.Chat)
			if err != nil {
				return nil, err
			}
			key := sessionDeskChatRefKey(ref)
			if _, exists := seenChats[key]; exists {
				return nil, storageInvalid("desk chat ref is duplicated", nil)
			}
			seenChats[key] = struct{}{}
			out = append(out, types.SessionDeskItem{Type: types.SessionDeskItemChat, Chat: &ref})

		case types.SessionDeskItemGroup:
			if item.Group == nil {
				return nil, storageInvalid("desk group item is missing its group", nil)
			}
			if item.Chat != nil {
				return nil, storageInvalid("desk group item cannot carry a chat", nil)
			}
			groupCount++
			if groupCount > maxSessionDeskGroups {
				return nil, storageInvalid("too many desk groups", nil)
			}
			group, err := normalizeSessionDeskGroup(*item.Group, seenChats)
			if err != nil {
				return nil, err
			}
			if _, exists := seenGroups[group.ID]; exists {
				return nil, storageInvalid("desk group id is duplicated", nil)
			}
			seenGroups[group.ID] = struct{}{}
			out = append(out, types.SessionDeskItem{Type: types.SessionDeskItemGroup, Group: &group})

		default:
			return nil, storageInvalid("desk item type is invalid", nil)
		}
	}
	return out, nil
}

func normalizeSessionDeskGroup(group types.SessionDeskGroup, seenChats map[string]struct{}) (types.SessionDeskGroup, error) {
	id, err := cleanID(group.ID)
	if err != nil {
		return types.SessionDeskGroup{}, storageInvalid("desk group id is invalid", err)
	}
	name := strings.Join(strings.Fields(group.Name), " ")
	if err := validateSessionDeskLabel("desk group name", name, maxSessionDeskGroupRunes); err != nil {
		return types.SessionDeskGroup{}, err
	}
	color, err := normalizeSessionDeskColor("desk group color", group.Color)
	if err != nil {
		return types.SessionDeskGroup{}, err
	}
	if group.CreatedAt <= 0 || group.UpdatedAt <= 0 {
		return types.SessionDeskGroup{}, storageInvalid("desk group timestamps are required", nil)
	}
	if len(group.Chats) > maxSessionDeskGroupChats {
		return types.SessionDeskGroup{}, storageInvalid("too many desk group chats", nil)
	}

	chats := make([]types.SessionDeskChatRef, 0, len(group.Chats))
	for _, ref := range group.Chats {
		normalized, err := normalizeSessionDeskChatRef(ref)
		if err != nil {
			return types.SessionDeskGroup{}, err
		}
		key := sessionDeskChatRefKey(normalized)
		if _, exists := seenChats[key]; exists {
			return types.SessionDeskGroup{}, storageInvalid("desk chat ref is duplicated", nil)
		}
		seenChats[key] = struct{}{}
		chats = append(chats, normalized)
	}

	return types.SessionDeskGroup{
		ID:        id,
		Name:      name,
		Color:     color,
		Collapsed: group.Collapsed,
		Chats:     chats,
		CreatedAt: group.CreatedAt,
		UpdatedAt: group.UpdatedAt,
	}, nil
}

func normalizeSessionDeskColor(field string, value string) (string, error) {
	color := strings.TrimSpace(value)
	if color == "" {
		return "", nil
	}
	if len(color) > maxSessionDeskColorBytes || !sessionDeskColorPattern.MatchString(color) {
		return "", storageInvalid(field+" is invalid", nil)
	}
	return color, nil
}

func validateSessionDeskLabel(field string, name string, maxRunes int) error {
	if name == "" {
		return storageInvalid(field+" is required", nil)
	}
	if len([]rune(name)) > maxRunes {
		return storageInvalid(field+" is too long", nil)
	}
	if strings.ContainsAny(name, "/\\\n\r") {
		return storageInvalid(field+" contains unsupported characters", nil)
	}
	return nil
}

func normalizeSessionDeskChatRef(ref types.SessionDeskChatRef) (types.SessionDeskChatRef, error) {
	kind := strings.TrimSpace(ref.TargetKind)
	if kind != "role" && kind != "workspace" {
		return types.SessionDeskChatRef{}, storageInvalid("desk chat target kind is invalid", nil)
	}
	targetID, err := cleanID(ref.TargetID)
	if err != nil {
		return types.SessionDeskChatRef{}, storageInvalid("desk chat target id is invalid", err)
	}
	chatID, err := cleanID(ref.ChatID)
	if err != nil {
		return types.SessionDeskChatRef{}, storageInvalid("desk chat id is invalid", err)
	}
	roleID := strings.TrimSpace(ref.RoleID)
	if kind == "workspace" {
		if roleID == "" {
			return types.SessionDeskChatRef{}, storageInvalid("desk chat role id is required", nil)
		}
		if roleID, err = cleanID(roleID); err != nil {
			return types.SessionDeskChatRef{}, storageInvalid("desk chat role id is invalid", err)
		}
	} else if roleID != "" {
		return types.SessionDeskChatRef{}, storageInvalid("desk chat role id is only allowed for workspace", nil)
	}
	if ref.AddedAt <= 0 {
		return types.SessionDeskChatRef{}, storageInvalid("desk chat added timestamp is required", nil)
	}
	return types.SessionDeskChatRef{TargetKind: kind, TargetID: targetID, RoleID: roleID, ChatID: chatID, AddedAt: ref.AddedAt}, nil
}

func sessionDeskChatRefKey(ref types.SessionDeskChatRef) string {
	return fmt.Sprintf("%s::%s::%s::%s", ref.TargetKind, ref.TargetID, ref.RoleID, ref.ChatID)
}
