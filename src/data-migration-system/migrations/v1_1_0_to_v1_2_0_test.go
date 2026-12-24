package migrations

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
	datastorage "eucli-box/src/data-storage-system"
)

// TestV110ToV120MigratesSingleDeskToMultiDesks 钉住 1.1.0 -> 1.2.0 核心迁移动作：
//   - 旧版单桌面（顶层 items）无损包装成第一张「默认桌面」（id=desk-default），彻底清除顶层旧字段；
//   - 会话顺序、分组名称/颜色/折叠状态/成员顺序完全保留；
//   - 同目录无关文件（如 sessions/favorites.json）一字节不动；
//   - 升级后可直接经正式存储层读取，二次启动返回 data-unchanged。
func TestV110ToV120MigratesSingleDeskToMultiDesks(t *testing.T) {
	dataDir := t.TempDir()
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.1.0",
		CreatedAt: stamp,
		UpdatedAt: stamp,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	sessionsDir := datapaths.SessionsDir(dataDir)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}

	legacyDesksJSON := `{
  "items": [
    {
      "type": "chat",
      "chat": {
        "targetKind": "role",
        "targetId": "developer",
        "chatId": "session-1",
        "addedAt": 1700000001000
      }
    },
    {
      "type": "group",
      "group": {
        "id": "deskg-1",
        "name": "重点任务",
        "color": "hsl(210, 58%, 58%)",
        "collapsed": true,
        "chats": [
          {
            "targetKind": "workspace",
            "targetId": "ws-1",
            "roleId": "architect",
            "chatId": "session-2",
            "addedAt": 1700000002000
          }
        ],
        "createdAt": 1700000000000,
        "updatedAt": 1700000003000
      }
    }
  ]
}
`
	desksPath := filepath.Join(sessionsDir, "desks.json")
	if err := os.WriteFile(desksPath, []byte(legacyDesksJSON), 0o644); err != nil {
		t.Fatalf("write legacy desks.json: %v", err)
	}

	favoritesPath := filepath.Join(sessionsDir, "favorites.json")
	favoritesBytes := []byte("{\"folders\":[],\"chatRefsByFolderId\":{}}\n")
	if err := os.WriteFile(favoritesPath, favoritesBytes, 0o644); err != nil {
		t.Fatalf("write favorites.json: %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	outcome := session.Outcome()
	if outcome.State != datamigration.StateMigrated || outcome.From != "1.1.0" || outcome.To != "1.2.0" {
		t.Fatalf("outcome = %#v", outcome)
	}

	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.2.0" {
		t.Fatalf("storage version = %#v, exists=%v, err=%v", version, exists, err)
	}

	// 验证磁盘文件不再保留顶层旧字段。
	rawMigrated, err := os.ReadFile(desksPath)
	if err != nil {
		t.Fatalf("read migrated desks.json: %v", err)
	}
	var rawDoc map[string]any
	if err := json.Unmarshal(rawMigrated, &rawDoc); err != nil {
		t.Fatalf("unmarshal migrated desks.json: %v", err)
	}
	if _, hasOldItems := rawDoc["items"]; hasOldItems {
		t.Fatalf("legacy top-level items must be removed: %s", rawMigrated)
	}
	if _, hasOldFolders := rawDoc["folders"]; hasOldFolders {
		t.Fatalf("legacy top-level folders must be removed: %s", rawMigrated)
	}

	// 通过正式存储层读取，验证 100% 符合 v1.2.0 契约。
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	loaded, err := storage.LoadSessionDesks(context.Background())
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	if len(loaded.Desks) != 1 {
		t.Fatalf("migrated desks count = %d, want 1", len(loaded.Desks))
	}
	desk := loaded.Desks[0]
	if desk.ID != types.DefaultSessionDeskID || desk.Name != types.DefaultSessionDeskName {
		t.Fatalf("migrated default desk = %#v", desk)
	}
	if len(desk.Items) != 2 || desk.Items[0].Chat == nil || desk.Items[0].Chat.ChatID != "session-1" {
		t.Fatalf("migrated items = %#v", desk.Items)
	}
	group := desk.Items[1].Group
	if group == nil || group.ID != "deskg-1" || group.Name != "重点任务" || group.Color != "hsl(210, 58%, 58%)" || !group.Collapsed || len(group.Chats) != 1 || group.Chats[0].RoleID != "architect" {
		t.Fatalf("migrated group = %#v", group)
	}

	// 无关文件一字节不动。
	assertBytesEqual(t, favoritesPath, favoritesBytes)

	// 二次启动已是目标版本，无变化。
	second, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("second Prepare() error = %v", err)
	}
	if second.Outcome().State != datamigration.StateDataUnchanged {
		t.Fatalf("second outcome = %#v", second.Outcome())
	}
}

// TestV110ToV120MigratesVeryOldLegacyFolders 验证更早期两层 folders 结构也能被一次性升级到默认桌面。
func TestV110ToV120MigratesVeryOldLegacyFolders(t *testing.T) {
	dataDir := t.TempDir()
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.1.0",
		CreatedAt: stamp,
		UpdatedAt: stamp,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	sessionsDir := datapaths.SessionsDir(dataDir)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	veryOldJSON := `{
  "folders": [
    {"id": "desk-root", "name": "桌面", "parentId": "", "createdAt": 100, "updatedAt": 100},
    {"id": "deskf-1", "name": "旧分组", "parentId": "", "createdAt": 200, "updatedAt": 200}
  ],
  "chatRefsByFolderId": {
    "desk-root": [{"targetKind": "role", "targetId": "developer", "chatId": "session-1", "addedAt": 150}],
    "deskf-1": [{"targetKind": "role", "targetId": "developer", "chatId": "session-2", "addedAt": 250}]
  }
}
`
	if err := os.WriteFile(filepath.Join(sessionsDir, "desks.json"), []byte(veryOldJSON), 0o644); err != nil {
		t.Fatalf("write very old desks.json: %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	loaded, err := storage.LoadSessionDesks(context.Background())
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	if len(loaded.Desks) != 1 || len(loaded.Desks[0].Items) != 2 {
		t.Fatalf("loaded = %#v", loaded)
	}
	if loaded.Desks[0].Items[0].Chat == nil || loaded.Desks[0].Items[0].Chat.ChatID != "session-1" {
		t.Fatalf("root item = %#v", loaded.Desks[0].Items[0])
	}
	if loaded.Desks[0].Items[1].Group == nil || loaded.Desks[0].Items[1].Group.ID != "deskf-1" {
		t.Fatalf("group item = %#v", loaded.Desks[0].Items[1])
	}
}

// TestV110ToV120HandlesMissingDesksFile 验证从未落盘 desks.json 的目录可正常推进到 1.2.0。
func TestV110ToV120HandlesMissingDesksFile(t *testing.T) {
	dataDir := t.TempDir()
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.1.0",
		CreatedAt: stamp,
		UpdatedAt: stamp,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.2.0" {
		t.Fatalf("version = %#v, exists=%v, err=%v", version, exists, err)
	}
}

// TestV110ToV120RollsBackOnCorruptDesksJSON 验证损坏的 desks.json 触发前置检查失败并自动回滚到 1.1.0。
func TestV110ToV120RollsBackOnCorruptDesksJSON(t *testing.T) {
	dataDir := t.TempDir()
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.1.0",
		CreatedAt: stamp,
		UpdatedAt: stamp,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	sessionsDir := datapaths.SessionsDir(dataDir)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	badDesks := []byte("{corrupt json")
	desksPath := filepath.Join(sessionsDir, "desks.json")
	if err := os.WriteFile(desksPath, badDesks, 0o644); err != nil {
		t.Fatalf("write corrupt desks.json: %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() should recover cleanly, got %v", err)
	}
	if session.Outcome().State != datamigration.StateRecovered {
		t.Fatalf("outcome = %#v, want recovered", session.Outcome())
	}
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.1.0" {
		t.Fatalf("rolled back version = %#v, exists=%v, err=%v", version, exists, err)
	}
	assertBytesEqual(t, desksPath, badDesks)
}

// TestFullChainV100ToV120 验证 1.0.0 连续两级迁移直达 1.2.0。
func TestFullChainV100ToV120(t *testing.T) {
	dataDir := t.TempDir()
	stamp := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.0.0",
		CreatedAt: stamp,
		UpdatedAt: stamp,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	sessionsDir := datapaths.SessionsDir(dataDir)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessionsDir, "desks.json"), []byte(`{"items":[]}`), 0o644); err != nil {
		t.Fatalf("write desks.json: %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	outcome := session.Outcome()
	if outcome.State != datamigration.StateMigrated || outcome.From != "1.0.0" || outcome.To != "1.2.0" {
		t.Fatalf("outcome = %#v", outcome)
	}
}
