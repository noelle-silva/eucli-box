package base_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"eucli-box/pkg/types"
	accesssystem "eucli-box/src/access-system"
	datastorage "eucli-box/src/data-storage-system"
)

const (
	testProviderID   = "td-base-provider"
	testModelID      = "td-base-model"
	testModelGroupID = "td-base-model-group"
	testRoleID       = "td-base-role"
)

func testRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := engine.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	return root
}

func newTestRegistry() *engine.Registry {
	registry := engine.NewRegistry()
	registry.RegisterTopic(base.New())
	registry.RegisterPreset(engine.Preset{
		Name:        "minimal",
		Description: "仅铺必备基底，保证最小可启动态",
		Topics:      nil,
	})
	return registry
}

func runGenerate(t *testing.T, registry *engine.Registry, request engine.GenerateRequest) engine.GenerateResult {
	t.Helper()
	request.RepoRoot = testRepoRoot(t)
	if request.Mode == "" {
		request.Mode = engine.WriteModeFresh
	}
	if request.Scale == 0 {
		request.Scale = 1
	}
	result, err := engine.GenerateWithRegistry(context.Background(), registry, request)
	if err != nil {
		t.Fatalf("GenerateWithRegistry() error = %v", err)
	}
	return result
}

func readManifest(t *testing.T, outDir string) engine.Manifest {
	t.Helper()
	manifest, found, err := engine.ReadManifest(outDir)
	if err != nil {
		t.Fatalf("ReadManifest() error = %v", err)
	}
	if !found {
		t.Fatalf("目录 %s 缺少批次清单", outDir)
	}
	return manifest
}

func newStorage(t *testing.T, outDir string) datastorage.System {
	t.Helper()
	system, err := datastorage.NewSystem(datastorage.Config{RootDir: outDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	return system
}

func newAccess(t *testing.T, outDir string) accesssystem.System {
	t.Helper()
	system, err := accesssystem.NewSystem(outDir)
	if err != nil {
		t.Fatalf("accesssystem.NewSystem() error = %v", err)
	}
	return system
}

func TestFreshGenerateWritesReadableBase(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   20261211,
		Preset: "minimal",
	})

	if !result.OK {
		t.Fatal("result.OK = false")
	}
	if result.BatchIndex != 1 || result.BatchPrefix != "b001" {
		t.Fatalf("batch = %d/%s, want 1/b001", result.BatchIndex, result.BatchPrefix)
	}
	if got, want := result.Topics, []string{"base"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topics = %v, want %v", got, want)
	}
	if strings.TrimSpace(result.AccessKey) == "" {
		t.Fatal("fresh 结果必须返回明文访问 Key")
	}
	if result.BaseEntities.ProviderID != testProviderID ||
		result.BaseEntities.ModelID != testModelID ||
		result.BaseEntities.ModelGroupID != testModelGroupID ||
		result.BaseEntities.RoleID != testRoleID {
		t.Fatalf("baseEntities = %#v", result.BaseEntities)
	}

	manifest := readManifest(t, outDir)
	if manifest.Tool != engine.ToolName {
		t.Fatalf("manifest.Tool = %q", manifest.Tool)
	}
	if manifest.SchemaVersion != 1 {
		t.Fatalf("manifest.SchemaVersion = %d", manifest.SchemaVersion)
	}
	if manifest.DataVersion != result.DataVersion {
		t.Fatalf("manifest.DataVersion = %q, result.DataVersion = %q", manifest.DataVersion, result.DataVersion)
	}
	if len(manifest.Batches) != 1 {
		t.Fatalf("len(manifest.Batches) = %d", len(manifest.Batches))
	}
	batch := manifest.Batches[0]
	if batch.Mode != string(engine.WriteModeFresh) || batch.Seed != 20261211 || batch.Preset != "minimal" {
		t.Fatalf("batch = %#v", batch)
	}
	if got, want := batch.Topics, []string{"base"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batch.Topics = %v, want %v", got, want)
	}
	wantCounts := map[string]int{"providers": 1, "modelGroups": 1, "roles": 1, "accessKeys": 1}
	if !reflect.DeepEqual(batch.Counts, wantCounts) {
		t.Fatalf("batch.Counts = %v, want %v", batch.Counts, wantCounts)
	}
	if manifest.BaseEntities.AccessKeyID != result.BaseEntities.AccessKeyID {
		t.Fatalf("manifest accessKeyId = %q, result = %q", manifest.BaseEntities.AccessKeyID, result.BaseEntities.AccessKeyID)
	}

	ctx := context.Background()
	version, exists, err := datastorage.ReadStorageVersion(ctx, outDir)
	if err != nil {
		t.Fatalf("ReadStorageVersion() error = %v", err)
	}
	if !exists {
		t.Fatal("缺少 .meta/version.json")
	}
	if version.Version != result.DataVersion {
		t.Fatalf("version.Version = %q, want %q", version.Version, result.DataVersion)
	}
	wantTime := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	if !version.CreatedAt.Equal(wantTime) || !version.UpdatedAt.Equal(wantTime) {
		t.Fatalf("version 时间戳 = %v/%v, want %v", version.CreatedAt, version.UpdatedAt, wantTime)
	}

	storage := newStorage(t, outDir)
	provider, err := storage.LoadProvider(ctx, testProviderID)
	if err != nil {
		t.Fatalf("LoadProvider() error = %v", err)
	}
	if provider.Protocol != types.ProviderProtocolOpenAI {
		t.Fatalf("provider.Protocol = %q", provider.Protocol)
	}
	if provider.BaseURL != "http://127.0.0.1:18080/v1" {
		t.Fatalf("provider.BaseURL = %q", provider.BaseURL)
	}
	if len(provider.APIKeys) != 1 || !provider.APIKeys[0].Enabled || provider.APIKeys[0].Key == "" {
		t.Fatalf("provider.APIKeys = %#v", provider.APIKeys)
	}
	if len(provider.RegisteredModels) != 1 || provider.RegisteredModels[0].ID != testModelID {
		t.Fatalf("provider.RegisteredModels = %#v", provider.RegisteredModels)
	}

	groups, err := storage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	if len(groups) != 1 || groups[0].ID != testModelGroupID {
		t.Fatalf("model groups = %#v", groups)
	}
	if len(groups[0].Models) != 1 || len(groups[0].Models[0].Members) != 1 {
		t.Fatalf("model group models = %#v", groups[0].Models)
	}
	member := groups[0].Models[0].Members[0]
	if member.ProviderID != testProviderID || member.ModelID != testModelID {
		t.Fatalf("model group member = %#v", member)
	}

	role, err := storage.LoadRole(ctx, testRoleID)
	if err != nil {
		t.Fatalf("LoadRole() error = %v", err)
	}
	if len(role.Prompts) != 1 || role.Prompts[0].Role != "system" || strings.TrimSpace(role.Prompts[0].Content) == "" {
		t.Fatalf("role.Prompts = %#v", role.Prompts)
	}
	candidate, ok := role.ModelConfig.DefaultCandidate()
	if !ok {
		t.Fatalf("role.ModelConfig = %#v", role.ModelConfig)
	}
	if candidate.Coordinate.ProviderID != testProviderID || candidate.Coordinate.ModelID != testModelID {
		t.Fatalf("default candidate = %#v", candidate)
	}

	access := newAccess(t, outDir)
	keys, err := access.ListKeys(ctx)
	if err != nil {
		t.Fatalf("ListKeys() error = %v", err)
	}
	if len(keys) != 1 || !keys[0].Enabled {
		t.Fatalf("keys = %#v", keys)
	}
	if keys[0].ID != result.BaseEntities.AccessKeyID {
		t.Fatalf("key.ID = %q, want %q", keys[0].ID, result.BaseEntities.AccessKeyID)
	}
	plainKey, err := access.RevealKey(ctx, keys[0].ID)
	if err != nil {
		t.Fatalf("RevealKey() error = %v", err)
	}
	if plainKey != result.AccessKey {
		t.Fatal("RevealKey() 与结果中的明文访问 Key 不一致")
	}
	verify := access.VerifyKey(ctx, plainKey)
	if !verify.Valid || verify.KeyID != keys[0].ID {
		t.Fatalf("VerifyKey() = %#v", verify)
	}

	if len(result.Reports) != 1 || result.Reports[0].Topic != "base" {
		t.Fatalf("reports = %#v", result.Reports)
	}
	if !reflect.DeepEqual(result.Reports[0].Counts, wantCounts) {
		t.Fatalf("report counts = %v, want %v", result.Reports[0].Counts, wantCounts)
	}
}

func TestSameSeedProducesIdenticalBaseEntities(t *testing.T) {
	registry := newTestRegistry()
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	first := runGenerate(t, registry, engine.GenerateRequest{OutDir: firstDir, Seed: 42, Preset: "minimal"})
	second := runGenerate(t, registry, engine.GenerateRequest{OutDir: secondDir, Seed: 42, Preset: "minimal"})

	ctx := context.Background()
	firstStorage := newStorage(t, firstDir)
	secondStorage := newStorage(t, secondDir)
	firstProvider, err := firstStorage.LoadProvider(ctx, testProviderID)
	if err != nil {
		t.Fatalf("LoadProvider(first) error = %v", err)
	}
	secondProvider, err := secondStorage.LoadProvider(ctx, testProviderID)
	if err != nil {
		t.Fatalf("LoadProvider(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstProvider, secondProvider) {
		t.Fatal("相同种子的供应商内容不一致")
	}
	firstRole, err := firstStorage.LoadRole(ctx, testRoleID)
	if err != nil {
		t.Fatalf("LoadRole(first) error = %v", err)
	}
	secondRole, err := secondStorage.LoadRole(ctx, testRoleID)
	if err != nil {
		t.Fatalf("LoadRole(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstRole, secondRole) {
		t.Fatal("相同种子的角色内容不一致")
	}
	firstGroups, err := firstStorage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups(first) error = %v", err)
	}
	secondGroups, err := secondStorage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstGroups, secondGroups) {
		t.Fatal("相同种子的模型组内容不一致")
	}
	firstVersion, _, err := datastorage.ReadStorageVersion(ctx, firstDir)
	if err != nil {
		t.Fatalf("ReadStorageVersion(first) error = %v", err)
	}
	secondVersion, _, err := datastorage.ReadStorageVersion(ctx, secondDir)
	if err != nil {
		t.Fatalf("ReadStorageVersion(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstVersion, secondVersion) {
		t.Fatal("相同种子的数据版本事实不一致")
	}
	if !reflect.DeepEqual(first.Reports, second.Reports) {
		t.Fatal("相同种子的主题报告不一致")
	}
	firstManifest := readManifest(t, firstDir)
	secondManifest := readManifest(t, secondDir)
	if !reflect.DeepEqual(firstManifest.Batches, secondManifest.Batches) {
		t.Fatal("相同种子的批次记录不一致")
	}
}

func TestGenerateRejectsProtectedOutDirs(t *testing.T) {
	registry := newTestRegistry()
	repoRoot := testRepoRoot(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir() error = %v", err)
	}
	volumeRoot := filepath.VolumeName(repoRoot) + string(filepath.Separator)
	protected := []string{"", repoRoot, filepath.Join(repoRoot, "data"), cwd, home, volumeRoot}
	for _, outDir := range protected {
		_, generateErr := engine.GenerateWithRegistry(context.Background(), registry, engine.GenerateRequest{
			OutDir:   outDir,
			RepoRoot: repoRoot,
			Preset:   "minimal",
		})
		if generateErr == nil {
			t.Fatalf("受保护目录 %q 期望生成失败", outDir)
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, engine.ManifestFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("仓库根不应出现批次清单，stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "data", engine.ManifestFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("仓库 data 目录不应出现批次清单，stat err = %v", err)
	}
}

func TestNonGeneratorDirectoryIsNeverRemoved(t *testing.T) {
	registry := newTestRegistry()
	repoRoot := testRepoRoot(t)
	outDir := t.TempDir()
	keepPath := filepath.Join(outDir, "keep.txt")
	keepContent := []byte("真实业务数据，不可删除")
	if err := os.WriteFile(keepPath, keepContent, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	for _, mode := range []engine.WriteMode{engine.WriteModeFresh, engine.WriteModeReset, engine.WriteModeAppend} {
		_, err := engine.GenerateWithRegistry(context.Background(), registry, engine.GenerateRequest{
			OutDir:   outDir,
			RepoRoot: repoRoot,
			Preset:   "minimal",
			Mode:     mode,
		})
		if err == nil {
			t.Fatalf("模式 %s 对非生成器目录期望失败", mode)
		}
	}
	if _, err := engine.Clean(engine.CleanRequest{OutDir: outDir, RepoRoot: repoRoot}); err == nil {
		t.Fatal("clean 对非生成器目录期望失败")
	}
	payload, err := os.ReadFile(keepPath)
	if err != nil {
		t.Fatalf("原文件已被破坏：%v", err)
	}
	if !reflect.DeepEqual(payload, keepContent) {
		t.Fatal("原文件内容被修改")
	}
	if _, err := os.Stat(engine.ManifestPath(outDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("拒绝操作后不应写入批次清单")
	}
}
