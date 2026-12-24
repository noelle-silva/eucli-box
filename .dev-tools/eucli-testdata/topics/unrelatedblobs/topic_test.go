package unrelatedblobs_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/unrelatedblobs"
	datastorage "eucli-box/src/data-storage-system"
)

func TestTopicContractAndInitRegistration(t *testing.T) {
	topic := unrelatedblobs.New()
	if topic.Name() != "unrelated-blobs" {
		t.Fatalf("Name() = %q, want unrelated-blobs", topic.Name())
	}
	if topic.Category() != engine.CategorySynthetic {
		t.Fatalf("Category() = %q, want synthetic", topic.Category())
	}
	if topic.StandaloneRaw() {
		t.Fatal("StandaloneRaw() = true, want false")
	}
	found := false
	for _, registered := range engine.DefaultRegistry.ListTopics() {
		if registered.Name() == "unrelated-blobs" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("init() 未向默认注册表登记 unrelated-blobs")
	}
}

func TestGenerateDeterministicAndStorageCompatible(t *testing.T) {
	repoRoot := findRepoRoot(t)
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")

	custom := `{"smallFiles":60,"blobCount":2,"blobSizeBytes":262144}`
	reqFirst := engine.GenerateRequest{
		OutDir:     firstDir,
		RepoRoot:   repoRoot,
		Seed:       4242,
		Topics:     []string{"unrelated-blobs"},
		CustomJSON: custom,
	}
	reqSecond := reqFirst
	reqSecond.OutDir = secondDir

	res1, err := engine.GenerateWithRegistry(context.Background(), newTestRegistry(), reqFirst)
	if err != nil {
		t.Fatalf("first Generate failed: %v", err)
	}
	if _, err := engine.GenerateWithRegistry(context.Background(), newTestRegistry(), reqSecond); err != nil {
		t.Fatalf("second Generate failed: %v", err)
	}

	report := findReport(t, res1.Reports, "unrelated-blobs")
	if report.Counts["smallFiles"] != 60 || report.Counts["blobs"] != 2 || report.Counts["files"] != 62 {
		t.Fatalf("unexpected counts: %#v", report.Counts)
	}

	for _, rel := range unrelatedblobs.DefaultDirectories() {
		h1 := hashTree(t, filepath.Join(firstDir, filepath.FromSlash(rel)))
		h2 := hashTree(t, filepath.Join(secondDir, filepath.FromSlash(rel)))
		if !reflect.DeepEqual(h1, h2) {
			t.Fatalf("directory %s is not deterministic across runs", rel)
		}
		if len(h1) == 0 {
			t.Fatalf("directory %s has no generated files", rel)
		}
	}

	// 验证 workspaces/unrelated-blobs 不会干扰真实 datastorage 工作区列表与索引重建
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: firstDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if err := storage.RebuildIndexes(context.Background()); err != nil {
		t.Fatalf("RebuildIndexes() error = %v", err)
	}
	workspaces, err := storage.ListWorkspaces(context.Background())
	if err != nil {
		t.Fatalf("ListWorkspaces() error = %v", err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("expected 0 real workspaces, got %#v", workspaces)
	}
}

func TestAppendDoesNotOverwritePreviousBatch(t *testing.T) {
	repoRoot := findRepoRoot(t)
	outDir := filepath.Join(t.TempDir(), "out")
	reg := newTestRegistry()
	custom := `{"smallFiles":12,"blobCount":1,"blobSizeBytes":4096}`

	if _, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:     outDir,
		RepoRoot:   repoRoot,
		Seed:       77,
		Topics:     []string{"unrelated-blobs"},
		CustomJSON: custom,
	}); err != nil {
		t.Fatalf("fresh generate error = %v", err)
	}
	if _, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:     outDir,
		RepoRoot:   repoRoot,
		Seed:       77,
		Topics:     []string{"unrelated-blobs"},
		Mode:       engine.WriteModeAppend,
		CustomJSON: custom,
	}); err != nil {
		t.Fatalf("append generate error = %v", err)
	}

	b1 := hashTree(t, filepath.Join(outDir, "uploads", "b001"))
	b2 := hashTree(t, filepath.Join(outDir, "uploads", "b002"))
	if len(b1) == 0 || len(b2) == 0 {
		t.Fatalf("expected both b001 (%d) and b002 (%d) files under uploads/", len(b1), len(b2))
	}
}

func TestParseSpecRejectsInvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "bad_json", raw: `{invalid`, want: "解析 unrelated-blobs 定向参数失败"},
		{name: "negative_files", raw: `{"smallFiles":-1}`, want: "超出允许范围"},
		{name: "traversal_dir", raw: `{"directories":["../escape"]}`, want: "非法段"},
		{name: "core_providers_dir", raw: `{"directories":["providers/sub"]}`, want: "禁止写入迁移作用域"},
		{name: "core_workspaces_root", raw: `{"directories":["workspaces"]}`, want: "不能直接写入核心数据根目录"},
		{name: "zero_everything", raw: `{"smallFiles":0,"blobCount":0}`, want: "至少需要生成"},
		{name: "zero_blob_size", raw: `{"smallFiles":1,"blobCount":1,"blobSizeBytes":0}`, want: "blobSizeBytes 必须大于 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := unrelatedblobs.ParseSpec(unrelatedblobs.DefaultSpec(1), []byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestHeavyMigrationSpecDefaultsExceedTwoThousandFilesAndMultiMB(t *testing.T) {
	spec := unrelatedblobs.HeavyMigrationSpec(1)
	if spec.SmallFiles < 2000 {
		t.Fatalf("SmallFiles = %d, want >= 2000", spec.SmallFiles)
	}
	totalBlobBytes := int64(spec.BlobCount) * int64(spec.BlobSizeBytes)
	if totalBlobBytes < 2<<20 {
		t.Fatalf("totalBlobBytes = %d, want >= 2 MiB", totalBlobBytes)
	}
}

func newTestRegistry() *engine.Registry {
	reg := engine.NewRegistry()
	reg.RegisterTopic(base.New())
	reg.RegisterTopic(unrelatedblobs.New())
	return reg
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := engine.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	return root
}

func findReport(t *testing.T, reports []engine.TopicReport, topic string) engine.TopicReport {
	t.Helper()
	for _, r := range reports {
		if r.Topic == topic {
			return r
		}
	}
	t.Fatalf("missing report for topic %q in %#v", topic, reports)
	return engine.TopicReport{}
}

func hashTree(t *testing.T, root string) map[string]string {
	t.Helper()
	result := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		result[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		t.Fatalf("hashTree(%s) failed: %v", root, err)
	}
	return result
}
