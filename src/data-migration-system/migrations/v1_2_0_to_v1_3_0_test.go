package migrations

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/pkg/datapaths"
	datamigration "eucli-box/src/data-migration-system"
	datastorage "eucli-box/src/data-storage-system"
)

func TestV120ToV130MigratesLegacyProvidersToAPIConnectionMode(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.2.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}

	providerDir := filepath.Join(datapaths.Join(dataDir, datapaths.RelProvidersDir), "openai-main")
	if err := os.MkdirAll(providerDir, 0o755); err != nil {
		t.Fatalf("mkdir providerDir: %v", err)
	}
	legacyProvider := `{
  "id": "openai-main",
  "name": "OpenAI 主站",
  "baseUrl": "https://api.openai.com/v1",
  "protocol": "openai",
  "apiKeyStrategy": "sequential",
  "apiKeys": [
    {
      "id": "k1",
      "name": "主 Key",
      "key": "sk-test",
      "enabled": true,
      "weight": 1
    }
  ],
  "registeredModels": [
    {
      "id": "gpt-5",
      "sourceModelId": "gpt-5"
    }
  ]
}
`
	providerPath := filepath.Join(providerDir, "data.json")
	if err := os.WriteFile(providerPath, []byte(legacyProvider), 0o644); err != nil {
		t.Fatalf("write legacy provider: %v", err)
	}
	// 无关插件数据目录不得被触碰
	pluginDir := filepath.Join(datapaths.ProviderPluginsDataDir(dataDir), "workbuddy")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	untouched := []byte("{\"keep\":true}\n")
	untouchedPath := filepath.Join(pluginDir, "state.json")
	if err := os.WriteFile(untouchedPath, untouched, 0o644); err != nil {
		t.Fatalf("write untouched: %v", err)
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
	if outcome.State != datamigration.StateMigrated || outcome.From != "1.2.0" || outcome.To != "1.4.0" {
		t.Fatalf("outcome = %#v", outcome)
	}

	// 验证真实存储层可直接读取迁移后的供应商
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	loaded, err := storage.LoadProvider(context.Background(), "openai-main")
	if err != nil {
		t.Fatalf("LoadProvider() error = %v", err)
	}
	if loaded.ConnectionMode != "api" {
		t.Fatalf("loaded.ConnectionMode = %q, want api", loaded.ConnectionMode)
	}

	raw, err := os.ReadFile(providerPath)
	if err != nil {
		t.Fatalf("read migrated provider: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal migrated provider: %v", err)
	}
	if doc["connectionMode"] != "api" {
		t.Fatalf("expected connectionMode=api, got %#v", doc["connectionMode"])
	}
	if doc["baseUrl"] != "https://api.openai.com/v1" || doc["protocol"] != "openai" {
		t.Fatalf("legacy fields damaged: %#v", doc)
	}
	assertBytesEqual(t, untouchedPath, untouched)

	// 二次启动已是目标版本，无变化
	second, err := datamigration.Prepare(context.Background(), dataDir, TargetDataVersion)
	if err != nil {
		t.Fatalf("second Prepare() error = %v", err)
	}
	if second.Outcome().State != datamigration.StateDataUnchanged {
		t.Fatalf("second outcome = %#v", second.Outcome())
	}
}

func TestV120ToV130RollsBackOnCorruptProviderJSON(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.2.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	badDir := filepath.Join(datapaths.Join(dataDir, datapaths.RelProvidersDir), "broken")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	badRaw := []byte("{broken provider json")
	if err := os.WriteFile(filepath.Join(badDir, "data.json"), badRaw, 0o644); err != nil {
		t.Fatalf("write corrupt provider: %v", err)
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
	if session.Outcome().State != datamigration.StateRecovered {
		t.Fatalf("outcome = %#v, want recovered", session.Outcome())
	}
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.2.0" {
		t.Fatalf("rolled back version = %#v, exists=%v, err=%v", version, exists, err)
	}
	assertBytesEqual(t, filepath.Join(badDir, "data.json"), badRaw)
}

func TestFullChainV100ToV130(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.0.0",
		CreatedAt: now,
		UpdatedAt: now,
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
	providerDir := filepath.Join(datapaths.Join(dataDir, datapaths.RelProvidersDir), "p1")
	if err := os.MkdirAll(providerDir, 0o755); err != nil {
		t.Fatalf("mkdir provider: %v", err)
	}
	if err := os.WriteFile(filepath.Join(providerDir, "data.json"), []byte(`{"id":"p1","name":"P1","baseUrl":"https://api.example.com/v1","protocol":"openai"}`), 0o644); err != nil {
		t.Fatalf("write provider data.json: %v", err)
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
	if outcome.State != datamigration.StateMigrated || outcome.From != "1.0.0" || outcome.To != "1.4.0" {
		t.Fatalf("outcome = %#v", outcome)
	}
}
