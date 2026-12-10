package base_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
)

func TestLifecycleFreshAppendResetClean(t *testing.T) {
	registry := newTestRegistry()
	repoRoot := testRepoRoot(t)
	outDir := filepath.Join(t.TempDir(), "data")

	first := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   20261211,
		Preset: "minimal",
	})
	if first.BatchIndex != 1 || first.BatchPrefix != "b001" {
		t.Fatalf("fresh 批次 = %d/%s, want 1/b001", first.BatchIndex, first.BatchPrefix)
	}

	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   20261211,
		Preset: "minimal",
		Mode:   engine.WriteModeAppend,
	})
	if second.BatchIndex != 2 || second.BatchPrefix != "b002" {
		t.Fatalf("append 批次 = %d/%s, want 2/b002", second.BatchIndex, second.BatchPrefix)
	}
	if first.BaseEntities != second.BaseEntities {
		t.Fatalf("append 应复用同一批基底实体：first = %#v, second = %#v", first.BaseEntities, second.BaseEntities)
	}
	if first.AccessKey != second.AccessKey {
		t.Fatal("append 应复用同一把访问 Key")
	}

	ctx := context.Background()
	storage := newStorage(t, outDir)
	providers, err := storage.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}
	if len(providers) != 1 {
		t.Fatalf("append 后供应商数量 = %d, want 1", len(providers))
	}
	roles, err := storage.ListRoles(ctx)
	if err != nil {
		t.Fatalf("ListRoles() error = %v", err)
	}
	if len(roles) != 1 {
		t.Fatalf("append 后角色数量 = %d, want 1", len(roles))
	}
	groups, err := storage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("append 后模型组数量 = %d, want 1", len(groups))
	}
	access := newAccess(t, outDir)
	keys, err := access.ListKeys(ctx)
	if err != nil {
		t.Fatalf("ListKeys() error = %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("append 后访问 Key 数量 = %d, want 1", len(keys))
	}

	manifest := readManifest(t, outDir)
	if len(manifest.Batches) != 2 {
		t.Fatalf("append 后批次记录数量 = %d, want 2", len(manifest.Batches))
	}
	if manifest.Batches[1].Mode != string(engine.WriteModeAppend) || manifest.Batches[1].BatchIndex != 2 {
		t.Fatalf("第二批次记录 = %#v", manifest.Batches[1])
	}

	junkPath := filepath.Join(outDir, "junk.txt")
	if err := os.WriteFile(junkPath, []byte("待清理"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	third := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   20261211,
		Preset: "minimal",
		Mode:   engine.WriteModeReset,
	})
	if third.BatchIndex != 1 || third.BatchPrefix != "b001" {
		t.Fatalf("reset 批次 = %d/%s, want 1/b001", third.BatchIndex, third.BatchPrefix)
	}
	resetManifest := readManifest(t, outDir)
	if len(resetManifest.Batches) != 1 || resetManifest.Batches[0].Mode != string(engine.WriteModeReset) {
		t.Fatalf("reset 后批次记录 = %#v", resetManifest.Batches)
	}
	if _, err := os.Stat(junkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset 应清空旧目录内容，stat err = %v", err)
	}

	cleanResult, err := engine.Clean(engine.CleanRequest{OutDir: outDir, RepoRoot: repoRoot})
	if err != nil {
		t.Fatalf("Clean() error = %v", err)
	}
	if !cleanResult.OK || !cleanResult.Removed {
		t.Fatalf("Clean() = %#v", cleanResult)
	}
	if _, err := os.Stat(outDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean 后目录应彻底删除，stat err = %v", err)
	}
	if _, err := engine.Clean(engine.CleanRequest{OutDir: outDir, RepoRoot: repoRoot}); err == nil {
		t.Fatal("重复 clean 期望失败")
	}
}

func TestAppendRejectsDataVersionMismatch(t *testing.T) {
	registry := newTestRegistry()
	repoRoot := testRepoRoot(t)
	outDir := filepath.Join(t.TempDir(), "data")
	runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: 1, Preset: "minimal"})

	manifest := readManifest(t, outDir)
	manifest.DataVersion = "9.9.9"
	if err := engine.WriteManifest(outDir, manifest); err != nil {
		t.Fatalf("WriteManifest() error = %v", err)
	}
	_, err := engine.GenerateWithRegistry(context.Background(), registry, engine.GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Seed:     1,
		Preset:   "minimal",
		Mode:     engine.WriteModeAppend,
	})
	if err == nil {
		t.Fatal("数据版本不一致时 append 期望失败")
	}
	if !strings.Contains(err.Error(), "数据版本") {
		t.Fatalf("error = %v, want 数据版本", err)
	}
	after := readManifest(t, outDir)
	if len(after.Batches) != 1 {
		t.Fatalf("失败的 append 不应写入新批次，batches = %#v", after.Batches)
	}
}

func TestCleanRejectsForeignManifest(t *testing.T) {
	repoRoot := testRepoRoot(t)
	outDir := t.TempDir()
	payload := []byte(`{"tool":"other","schemaVersion":1,"dataVersion":"1.0.0","batches":[],"baseEntities":{}}`)
	if err := os.WriteFile(engine.ManifestPath(outDir), payload, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	_, err := engine.Clean(engine.CleanRequest{OutDir: outDir, RepoRoot: repoRoot})
	if err == nil {
		t.Fatal("外来清单的目录期望拒绝删除")
	}
	if !strings.Contains(err.Error(), "拒绝删除") {
		t.Fatalf("error = %v, want 拒绝删除", err)
	}
	if _, err := os.Stat(outDir); err != nil {
		t.Fatalf("拒绝删除后目录应保持存在：%v", err)
	}
}
