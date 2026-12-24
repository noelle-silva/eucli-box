package migrations

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/datapaths"
	datamigration "eucli-box/src/data-migration-system"
	datastorage "eucli-box/src/data-storage-system"
)

// TestV100ToV110MigratesHostManagedSettingsWithoutTouchingToolOwnedData 钉住核心边界：
// 1.0.0 -> 1.1.0 仅迁移 Box 宿主托管的 tool-data/<id>/settings.json（移除旧版正向授权表，
// 切换为默认全开的新版模型），同时保留用户配置与提示词覆盖，绝不碰工具自管的任何文件与数据版本。
func TestV100ToV110MigratesHostManagedSettingsWithoutTouchingToolOwnedData(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.0.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	toolDir := filepath.Join(datapaths.ToolDataDir(dataDir), "ai-image")
	if err := os.MkdirAll(filepath.Join(toolDir, "config"), 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(toolDir, ".meta"), 0o755); err != nil {
		t.Fatalf("mkdir tool .meta: %v", err)
	}

	// Box 宿主托管的旧版 settings.json（1.0.0 格式，含 legacy capabilityGrants）。
	legacySettings := `{
  "userConfig": {
    "provider": "demo",
    "timeoutMs": 5000
  },
  "promptDescriptionOverride": "Draw carefully",
  "capabilityGrants": {
    "session-attachments:read": true
  },
  "updatedAt": "2026-10-01T00:00:00Z"
}
`
	settingsPath := filepath.Join(toolDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(legacySettings), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}

	// 工具自己治理的文件：工具自己的数据版本、配置区文件、私有缓存，必须一字节不动。
	toolMetaPath := filepath.Join(toolDir, ".meta", "version.json")
	toolMetaBytes := []byte("{\"version\":\"1.0.0\"}\n")
	if err := os.WriteFile(toolMetaPath, toolMetaBytes, 0o644); err != nil {
		t.Fatalf("write tool meta: %v", err)
	}
	toolConfigPath := filepath.Join(toolDir, "config", "providers.json")
	toolConfigBytes := []byte("{\"default\":\"demo\"}\n")
	if err := os.WriteFile(toolConfigPath, toolConfigBytes, 0o644); err != nil {
		t.Fatalf("write tool config: %v", err)
	}
	toolStatePath := filepath.Join(toolDir, "cache.bin")
	toolStateBytes := []byte{0x01, 0x02, 0x03, 0x04}
	if err := os.WriteFile(toolStatePath, toolStateBytes, 0o644); err != nil {
		t.Fatalf("write tool state: %v", err)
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
	if outcome.State != datamigration.StateMigrated || outcome.From != "1.0.0" || outcome.To != TargetDataVersion {
		t.Fatalf("outcome = %#v", outcome)
	}

	// 验证数据版本已推进至当前目标版本。
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != TargetDataVersion {
		t.Fatalf("storage version = %#v, exists=%v, err=%v", version, exists, err)
	}

	// 验证 Box 托管 settings.json 已移除旧版 capabilityGrants，且其余字段完好保留。
	migratedRaw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read migrated settings: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(migratedRaw, &doc); err != nil {
		t.Fatalf("unmarshal migrated settings: %v", err)
	}
	if _, hasLegacy := doc["capabilityGrants"]; hasLegacy {
		t.Fatalf("legacy capabilityGrants must be removed in v1.1.0: %s", migratedRaw)
	}
	if doc["promptDescriptionOverride"] != "Draw carefully" {
		t.Fatalf("promptDescriptionOverride lost: %#v", doc)
	}
	userCfg, ok := doc["userConfig"].(map[string]any)
	if !ok || userCfg["provider"] != "demo" || userCfg["timeoutMs"] != float64(5000) {
		t.Fatalf("userConfig lost: %#v", doc["userConfig"])
	}

	// 验证工具自管数据完全未被触碰。
	assertBytesEqual(t, toolMetaPath, toolMetaBytes)
	assertBytesEqual(t, toolConfigPath, toolConfigBytes)
	assertBytesEqual(t, toolStatePath, toolStateBytes)

	// 二次启动已是目标版本，无变化。
	second, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("second Prepare() error = %v", err)
	}
	if second.Outcome().State != datamigration.StateDataUnchanged {
		t.Fatalf("second outcome = %#v", second.Outcome())
	}
}

// TestV100ToV110RollsBackOnCorruptToolSettings 验证遇到损坏的 settings.json 时前置检查拒绝，
// 并由迁移引擎自动恢复回 1.0.0，绝不破坏现场。
func TestV100ToV110RollsBackOnCorruptToolSettings(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.0.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	badDir := filepath.Join(datapaths.ToolDataDir(dataDir), "broken-tool")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	badSettings := []byte("{broken json")
	if err := os.WriteFile(filepath.Join(badDir, "settings.json"), badSettings, 0o644); err != nil {
		t.Fatalf("write corrupt settings: %v", err)
	}

	if err := RegisterAll(); err != nil {
		t.Fatalf("RegisterAll() error = %v", err)
	}
	session, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() should auto-recover without fatal recovery error, got %v", err)
	}
	if session.Outcome().State != datamigration.StateRecovered {
		t.Fatalf("outcome = %#v, want recovered", session.Outcome())
	}
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.0.0" {
		t.Fatalf("rolled back version = %#v, exists=%v, err=%v", version, exists, err)
	}
	assertBytesEqual(t, filepath.Join(badDir, "settings.json"), badSettings)
}

func TestTargetDataVersionMatchesBoxRelease(t *testing.T) {
	info, err := boxrelease.Load()
	if err != nil {
		t.Fatalf("boxrelease.Load() error = %v", err)
	}
	if info.DataVersion != TargetDataVersion {
		t.Fatalf("boxrelease DataVersion = %q, migrations TargetDataVersion = %q", info.DataVersion, TargetDataVersion)
	}
}

func assertBytesEqual(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s modified: got %q, want %q", path, got, want)
	}
}
