package migrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
)

const (
	stepIDV110ToV120       = "1.1.0-to-1.2.0"
	sessionDesksFileName   = "desks.json"
	legacyDeskRootFolderID = "desk-root"
)

type legacySessionDeskFolder struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ParentID  string `json:"parentId"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type v110SessionDesksRecord struct {
	Desks                    []types.SessionDesk                   `json:"desks,omitempty"`
	Items                    []types.SessionDeskItem               `json:"items,omitempty"`
	LegacyFolders            []legacySessionDeskFolder             `json:"folders,omitempty"`
	LegacyChatRefsByFolderID map[string][]types.SessionDeskChatRef `json:"chatRefsByFolderId,omitempty"`
}

// stepV110ToV120 是工作桌面从单桌面升级为多桌面的正式数据迁移步骤（1.1.0 -> 1.2.0）：
//   - 变更原因：工作桌面支持多张彼此独立的桌面，sessions/desks.json 顶层由单份 items
//     升级为有序桌面集合 desks；
//   - 迁移内容：将既有单桌面条目（含更早期尚未重写过的两层 folders 结构）无损包装进
//     默认桌面（id=desk-default），彻底清除旧顶层字段；
//   - 自治边界：仅处理 sessions/desks.json，绝不触碰 favorites.json、会话正文或任何工具数据。
func stepV110ToV120() datamigration.Step {
	return datamigration.Step{
		ID:          stepIDV110ToV120,
		FromVersion: "1.1.0",
		ToVersion:   "1.2.0",
		Scope:       []string{datapaths.RelSessionsDir},
		Precheck:    precheckV110ToV120,
		Apply:       applyV110ToV120,
		Verify:      verifyV110ToV120,
	}
}

func sessionDesksPath(dataDir string) string {
	return filepath.Join(datapaths.SessionsDir(dataDir), sessionDesksFileName)
}

func precheckV110ToV120(ctx context.Context, dataDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := sessionDesksPath(dataDir)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect desks.json: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory, expected desks file", path)
	}
	if _, err := parseV110DesksFile(path); err != nil {
		return fmt.Errorf("desks precheck failed (%s): %w", path, err)
	}
	return nil
}

func applyV110ToV120(ctx context.Context, dataDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := sessionDesksPath(dataDir)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect desks.json: %w", err)
	}

	converted, alreadyV120, err := convertV110DesksFile(path)
	if err != nil {
		return fmt.Errorf("convert desks.json: %w", err)
	}
	if alreadyV120 {
		return nil
	}
	if err := writeSessionDesksAtomic(path, converted); err != nil {
		return fmt.Errorf("write migrated desks.json: %w", err)
	}
	return nil
}

func verifyV110ToV120(ctx context.Context, dataDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := sessionDesksPath(dataDir)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect migrated desks.json: %w", err)
	}
	doc, err := readJSONObject(path)
	if err != nil {
		return fmt.Errorf("verify migrated desks.json: %w", err)
	}
	for _, legacyKey := range []string{"items", "folders", "chatRefsByFolderId"} {
		if _, exists := doc[legacyKey]; exists {
			return fmt.Errorf("legacy key %q still present in %s", legacyKey, path)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read migrated desks.json: %w", err)
	}
	var parsed types.SessionDesks
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("decode migrated desks.json: %w", err)
	}
	if len(parsed.Desks) == 0 {
		return errors.New("migrated desks.json has no desks")
	}
	for _, desk := range parsed.Desks {
		if strings.TrimSpace(desk.ID) == "" || strings.TrimSpace(desk.Name) == "" {
			return fmt.Errorf("migrated desk missing id or name: %#v", desk)
		}
		if desk.CreatedAt <= 0 || desk.UpdatedAt <= 0 {
			return fmt.Errorf("migrated desk missing timestamps: %#v", desk)
		}
	}
	return nil
}

func parseV110DesksFile(path string) (v110SessionDesksRecord, error) {
	if _, err := readJSONObject(path); err != nil {
		return v110SessionDesksRecord{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return v110SessionDesksRecord{}, err
	}
	var record v110SessionDesksRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return v110SessionDesksRecord{}, err
	}
	if len(record.Items) == 0 && (len(record.LegacyFolders) > 0 || len(record.LegacyChatRefsByFolderID) > 0) {
		if _, err := flattenVeryOldDeskFolders(record); err != nil {
			return v110SessionDesksRecord{}, err
		}
	}
	return record, nil
}

func convertV110DesksFile(path string) (types.SessionDesks, bool, error) {
	rawDoc, err := readJSONObject(path)
	if err != nil {
		return types.SessionDesks{}, false, err
	}
	record, err := parseV110DesksFile(path)
	if err != nil {
		return types.SessionDesks{}, false, err
	}

	_, hasOldItems := rawDoc["items"]
	_, hasOldFolders := rawDoc["folders"]
	_, hasOldFolderRefs := rawDoc["chatRefsByFolderId"]
	if len(record.Desks) > 0 && !hasOldItems && !hasOldFolders && !hasOldFolderRefs {
		return types.SessionDesks{Desks: record.Desks}, true, nil
	}

	items := record.Items
	if len(items) == 0 && (len(record.LegacyFolders) > 0 || len(record.LegacyChatRefsByFolderID) > 0) {
		migrated, err := flattenVeryOldDeskFolders(record)
		if err != nil {
			return types.SessionDesks{}, false, err
		}
		items = migrated
	}
	if items == nil {
		items = []types.SessionDeskItem{}
	}

	createdAt, updatedAt := deriveDeskTimestamps(items)
	return types.SessionDesks{
		Desks: []types.SessionDesk{
			{
				ID:        types.DefaultSessionDeskID,
				Name:      types.DefaultSessionDeskName,
				Items:     items,
				CreatedAt: createdAt,
				UpdatedAt: updatedAt,
			},
		},
	}, false, nil
}

func flattenVeryOldDeskFolders(record v110SessionDesksRecord) ([]types.SessionDeskItem, error) {
	knownFolderIDs := make(map[string]struct{}, len(record.LegacyFolders))
	for _, folder := range record.LegacyFolders {
		knownFolderIDs[strings.TrimSpace(folder.ID)] = struct{}{}
	}
	for folderID := range record.LegacyChatRefsByFolderID {
		if _, exists := knownFolderIDs[strings.TrimSpace(folderID)]; !exists {
			return nil, fmt.Errorf("legacy desk chat refs reference unknown folder %q", folderID)
		}
	}

	items := make([]types.SessionDeskItem, 0, len(record.LegacyFolders)+len(record.LegacyChatRefsByFolderID))
	for _, folder := range record.LegacyFolders {
		if strings.TrimSpace(folder.ID) == legacyDeskRootFolderID {
			for _, ref := range record.LegacyChatRefsByFolderID[folder.ID] {
				chat := ref
				items = append(items, types.SessionDeskItem{Type: types.SessionDeskItemChat, Chat: &chat})
			}
			continue
		}
		chats := append([]types.SessionDeskChatRef{}, record.LegacyChatRefsByFolderID[folder.ID]...)
		group := types.SessionDeskGroup{
			ID:        folder.ID,
			Name:      folder.Name,
			Chats:     chats,
			CreatedAt: folder.CreatedAt,
			UpdatedAt: folder.UpdatedAt,
		}
		items = append(items, types.SessionDeskItem{Type: types.SessionDeskItemGroup, Group: &group})
	}
	return items, nil
}

func deriveDeskTimestamps(items []types.SessionDeskItem) (int64, int64) {
	var minStamp int64
	var maxStamp int64
	consider := func(stamp int64) {
		if stamp <= 0 {
			return
		}
		if minStamp == 0 || stamp < minStamp {
			minStamp = stamp
		}
		if stamp > maxStamp {
			maxStamp = stamp
		}
	}
	for _, item := range items {
		if item.Chat != nil {
			consider(item.Chat.AddedAt)
		}
		if item.Group != nil {
			consider(item.Group.CreatedAt)
			consider(item.Group.UpdatedAt)
			for _, chat := range item.Group.Chats {
				consider(chat.AddedAt)
			}
		}
	}
	if minStamp == 0 {
		return 1, 1
	}
	return minStamp, maxStamp
}

func writeSessionDesksAtomic(path string, desks types.SessionDesks) error {
	payload, err := json.MarshalIndent(desks, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".desks-migrate-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
