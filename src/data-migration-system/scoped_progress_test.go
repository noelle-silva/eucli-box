package datamigration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

func TestBackupScopeOnlyCoversExecutedChainAndSkipsUnrelatedHugeDirs(t *testing.T) {
	saved := registry
	registry = map[string]Step{}
	defer func() { registry = saved }()

	// 历史旧步骤涉及 tool-data；本次仅跑 1.2.0 -> 1.3.0（只涉及 providers）。
	if err := Register(Step{
		ID:          "1.0.0-to-1.1.0",
		FromVersion: "1.0.0",
		ToVersion:   "1.1.0",
		Scope:       []string{"tool-data"},
		Precheck:    func(context.Context, string) error { return nil },
		Apply:       func(context.Context, string) error { return nil },
		Verify:      func(context.Context, string) error { return nil },
	}); err != nil {
		t.Fatalf("Register step 1: %v", err)
	}
	if err := Register(Step{
		ID:          "1.2.0-to-1.3.0",
		FromVersion: "1.2.0",
		ToVersion:   "1.3.0",
		Scope:       []string{"providers"},
		Precheck:    func(context.Context, string) error { return nil },
		Apply: func(_ context.Context, dir string) error {
			return os.WriteFile(filepath.Join(dir, "providers", "p1", "provider.json"), []byte(`{"id":"p1","connectionMode":"api"}`), 0o644)
		},
		Verify: func(context.Context, string) error { return nil },
	}); err != nil {
		t.Fatalf("Register step 2: %v", err)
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
	if err := os.MkdirAll(filepath.Join(dataDir, "providers", "p1"), 0o755); err != nil {
		t.Fatalf("mkdir providers: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "providers", "p1", "provider.json"), []byte(`{"id":"p1"}`), 0o644); err != nil {
		t.Fatalf("write provider: %v", err)
	}

	// 制造大量范围外文件（sessions / images / tool-data）模拟真实生产海量历史数据。
	for _, dirName := range []string{"sessions/role-a", "images/attachments", "tool-data/huge-cache"} {
		dir := filepath.Join(dataDir, filepath.FromSlash(dirName))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dirName, err)
		}
		for i := 0; i < 400; i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%04d.json", i)), []byte(`{"unrelated":true}`), 0o644); err != nil {
				t.Fatalf("write unrelated file: %v", err)
			}
		}
	}

	plan, err := Inspect(context.Background(), dataDir, "1.3.0")
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if !plan.NeedsWork || plan.FromVersion != "1.2.0" || plan.ToVersion != "1.3.0" || plan.StepTotal != 1 {
		t.Fatalf("unexpected preflight plan: %#v", plan)
	}

	var snapshots []types.BoxStartupStatus
	start := time.Now()
	session, err := PrepareWithProgress(context.Background(), dataDir, "1.3.0", func(status types.BoxStartupStatus) {
		snapshots = append(snapshots, status)
	})
	if err != nil {
		t.Fatalf("PrepareWithProgress() error = %v", err)
	}

	// 验证备份清单只包含 .meta/version.json 与 providers/p1/provider.json（绝不含 tool-data 或 sessions）。
	manifest, err := readBackupManifest(session.w.manifestFile(session.process.Backup.RunID))
	if err != nil {
		t.Fatalf("readBackupManifest() error = %v", err)
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("expected only 2 backed up files (version + provider), got %d: %#v", len(manifest.Files), manifest.Files)
	}

	if err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if err := session.Complete(context.Background()); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("scoped migration with 1200 unrelated files took too long: %s", elapsed)
	}

	// 验证进度快照覆盖准备、备份、迁移、核对阶段且进度单调不倒退。
	seenStages := map[string]bool{}
	lastPct := -1
	for _, snap := range snapshots {
		seenStages[snap.Stage] = true
		if snap.Percent < lastPct {
			t.Fatalf("progress percent regressed: %d -> %d (%#v)", lastPct, snap.Percent, snap)
		}
		lastPct = snap.Percent
	}
	for _, stage := range []string{types.StartupStagePreparing, types.StartupStageBackingUp, types.StartupStageMigrating, types.StartupStageVerifying} {
		if !seenStages[stage] {
			t.Fatalf("missing expected progress stage %q in snapshots: %#v", stage, snapshots)
		}
	}
}

func TestInspectFailsFastOnHigherVersionWithoutMutatingWorkspace(t *testing.T) {
	saved := registry
	registry = map[string]Step{}
	defer func() { registry = saved }()

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{
		Version:   "2.0.0",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("WriteStorageVersion: %v", err)
	}

	if _, err := Inspect(context.Background(), dataDir, "1.3.0"); err == nil {
		t.Fatal("expected Inspect to reject version 2.0.0 > 1.3.0")
	}
	if _, statErr := os.Stat(filepath.Join(root, "data.migration")); !os.IsNotExist(statErr) {
		t.Fatalf("Inspect should not create data.migration workspace on error, statErr=%v", statErr)
	}
}
