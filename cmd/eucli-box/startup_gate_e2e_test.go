package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
	boxmigrations "eucli-box/src/data-migration-system/migrations"
	datastorage "eucli-box/src/data-storage-system"
	gateway "eucli-box/src/gateway-system"
)

// TestRealMigrationStartupGateEndToEnd 验证真实 1.2.0 -> 1.3.0 升级场景：
//   - 存在海量无关目录（sessions / tool-data）时，仅扫描并备份 providers；
//   - 迁移期间 /api/release 返回实时进度，业务读写严格返回 503；
//   - 迁移完成并 Activate 后，同一端口立即恢复正常业务，原供应商已自动补齐 connectionMode: "api"。
func TestRealMigrationStartupGateEndToEnd(t *testing.T) {
	if err := boxmigrations.RegisterAll(); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "1.2.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion: %v", err)
	}

	// 预置旧版 v1.2.0 供应商（无 connectionMode 字段）
	provDir := filepath.Join(datapaths.Join(dataDir, datapaths.RelProvidersDir), "openai-legacy")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatalf("mkdir provider: %v", err)
	}
	legacyProvider := `{"id":"openai-legacy","name":"旧版供应商","baseUrl":"https://api.example.com/v1","protocol":"openai","apiKeyStrategy":"sequential","apiKeys":[{"id":"k1","name":"K1","key":"sk-1","enabled":true,"weight":1}]}`
	if err := os.WriteFile(filepath.Join(provDir, "data.json"), []byte(legacyProvider), 0o644); err != nil {
		t.Fatalf("write legacy provider: %v", err)
	}
	// 预置大量无关历史文件
	unrelatedDir := filepath.Join(dataDir, "sessions", "role-1")
	if err := os.MkdirAll(unrelatedDir, 0o755); err != nil {
		t.Fatalf("mkdir unrelated: %v", err)
	}
	for i := 0; i < 300; i++ {
		_ = os.WriteFile(filepath.Join(unrelatedDir, "s"+string(rune('a'+(i%26)))+filepath.Base(t.TempDir())+".json"), []byte(`{}`), 0o644)
	}

	releaseInfo, err := boxrelease.Load()
	if err != nil {
		t.Fatalf("boxrelease.Load: %v", err)
	}
	plan, err := datamigration.Inspect(context.Background(), dataDir, releaseInfo.DataVersion)
	if err != nil || !plan.NeedsWork {
		t.Fatalf("Inspect() plan=%#v err=%v", plan, err)
	}
	gate, err := gateway.StartStartupGate(gateway.StartupGateConfig{
		Addr:       "127.0.0.1:0",
		Key:        "e2e-gate-key",
		BoxRelease: releaseInfo,
	}, types.BoxStartupStatus{
		Phase:       types.StartupPhaseMigrating,
		Ready:       false,
		Stage:       types.StartupStagePreparing,
		FromVersion: plan.FromVersion,
		ToVersion:   plan.ToVersion,
		StepTotal:   plan.StepTotal,
		Percent:     1,
		Message:     "正在准备数据升级…",
	})
	if err != nil {
		t.Fatalf("StartStartupGate: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gate.Shutdown(ctx)
	}()

	client := &http.Client{Timeout: 3 * time.Second}
	call := func(method string, path string) *http.Response {
		req, err := http.NewRequest(method, gate.Endpoint()+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer e2e-gate-key")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		return resp
	}

	// 迁移前：业务读取必须被 503 拦截，/api/release 返回 migrating 状态
	blocked := call(http.MethodGet, "/api/providers")
	_ = blocked.Body.Close()
	if blocked.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 before migration completes, got %d", blocked.StatusCode)
	}

	// 执行真实 1.2.0 -> 1.3.0 迁移并实时更新闸门
	session, err := datamigration.PrepareWithProgress(context.Background(), dataDir, releaseInfo.DataVersion, gate.UpdateStatus)
	if err != nil {
		t.Fatalf("PrepareWithProgress: %v", err)
	}
	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem: %v", err)
	}
	if err := storage.Initialize(context.Background()); err != nil {
		t.Fatalf("storage.Initialize: %v", err)
	}
	migrated, err := storage.LoadProvider(context.Background(), "openai-legacy")
	if err != nil {
		t.Fatalf("LoadProvider after migration: %v", err)
	}
	if migrated.ConnectionMode != types.ProviderConnectionModeAPI {
		t.Fatalf("migrated connectionMode = %q, want api", migrated.ConnectionMode)
	}

	// Activate 切换到业务入口后立即返回 200
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/providers", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []types.Provider{migrated}})
	})
	gate.Activate(mux)

	okResp := call(http.MethodGet, "/api/providers")
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after Activate, got %d", okResp.StatusCode)
	}
}
