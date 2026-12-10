package legacymigration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/legacymigration"
	datamigration "eucli-box/src/data-migration-system"
	datastorage "eucli-box/src/data-storage-system"
)

const (
	testTopicName             = "legacy-migration"
	testVariantClean          = "v1-clean"
	testVariantCorruptVersion = "corrupt-version"
	testVariantCorruptBackup  = "corrupt-backup"
	testVariantAll            = "all-variants"

	testFrozenRoleID    = "td-legacy-role"
	testFrozenSessionID = "td-legacy-session"
	testFrozenRunID     = "20240101T000000.000000000Z"
)

// regularTopic 是测试用的常规当前态主题，用于验证混跑被引擎拒绝。
type regularTopic struct {
	called bool
}

func (*regularTopic) Name() string {
	return "regular"
}

func (*regularTopic) Category() engine.TopicCategory {
	return engine.CategorySynthetic
}

func (*regularTopic) Description() string {
	return "测试用常规当前态主题"
}

func (*regularTopic) StandaloneRaw() bool {
	return false
}

func (topic *regularTopic) Generate(context.Context, *engine.BatchContext) (engine.TopicReport, error) {
	topic.called = true
	return engine.TopicReport{Summary: "regular"}, nil
}

func TestTopicContractAndInitRegistration(t *testing.T) {
	topic := legacymigration.New()
	if topic.Name() != testTopicName {
		t.Fatalf("Name() = %q, want %q", topic.Name(), testTopicName)
	}
	if topic.Category() != engine.CategoryLegacy {
		t.Fatalf("Category() = %q, want %q", topic.Category(), engine.CategoryLegacy)
	}
	if !topic.StandaloneRaw() {
		t.Fatal("StandaloneRaw() = false, want true")
	}
	found := false
	for _, registered := range engine.DefaultRegistry.ListTopics() {
		if registered.Name() != testTopicName {
			continue
		}
		found = true
		if registered.Category() != engine.CategoryLegacy || !registered.StandaloneRaw() {
			t.Fatalf("init 注册的主题契约 = %#v", registered)
		}
	}
	if !found {
		t.Fatal("init() 未向默认注册表登记 legacy-migration")
	}
}

func TestStandaloneRawRejectsMixingWithRegularTopic(t *testing.T) {
	registry := newTestRegistry()
	regular := &regularTopic{}
	registry.RegisterTopic(regular)
	outDir := filepath.Join(t.TempDir(), "out")
	_, err := engine.GenerateWithRegistry(context.Background(), registry, engine.GenerateRequest{
		OutDir:   outDir,
		RepoRoot: testRepoRoot(t),
		Topics:   []string{testTopicName, regular.Name()},
	})
	if err == nil {
		t.Fatal("原始落盘主题与常规主题混跑期望被拒绝")
	}
	if !strings.Contains(err.Error(), "原始落盘主题") || !strings.Contains(err.Error(), "不可与常规当前态主题") {
		t.Fatalf("error = %v, want 混跑拒绝说明", err)
	}
	if regular.called {
		t.Fatal("计划解析阶段拒绝后不应执行常规主题")
	}
	if _, statErr := os.Stat(outDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("拒绝混跑时不应创建输出目录，stat err = %v", statErr)
	}
}

func TestDefaultGeneratesAllFrozenVariants(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out")
	result := runGenerate(t, engine.GenerateRequest{OutDir: outDir, Topics: []string{testTopicName}})
	wantEntries := []string{"corrupt-backup", "corrupt-backup.migration", "corrupt-version", "v1-clean"}
	if got := rootEntries(t, outDir); !reflect.DeepEqual(got, wantEntries) {
		t.Fatalf("默认输出条目 = %v, want %v", got, wantEntries)
	}
	if len(result.Reports) != 1 {
		t.Fatalf("len(result.Reports) = %d", len(result.Reports))
	}
	counts := result.Reports[0].Counts
	if counts["variants"] != 3 || counts["files"] != 16 {
		t.Fatalf("默认报告计数 = %v, want variants=3 files=16", counts)
	}
	assertCleanVariant(t, outDir)
	assertCorruptVersionVariant(t, outDir)
	assertCorruptBackupVariant(t, outDir)
}

func TestGenerateSingleVariant(t *testing.T) {
	cases := []struct {
		variant      string
		wantEntries  []string
		wantVariants int
		wantFiles    int
		assert       func(*testing.T, string)
	}{
		{
			variant:      testVariantClean,
			wantEntries:  []string{testVariantClean},
			wantVariants: 1,
			wantFiles:    4,
			assert:       assertCleanVariant,
		},
		{
			variant:      testVariantCorruptVersion,
			wantEntries:  []string{testVariantCorruptVersion},
			wantVariants: 1,
			wantFiles:    4,
			assert:       assertCorruptVersionVariant,
		},
		{
			variant:      testVariantCorruptBackup,
			wantEntries:  []string{testVariantCorruptBackup, testVariantCorruptBackup + ".migration"},
			wantVariants: 1,
			wantFiles:    8,
			assert:       assertCorruptBackupVariant,
		},
		{
			variant:      testVariantAll,
			wantEntries:  []string{"corrupt-backup", "corrupt-backup.migration", "corrupt-version", "v1-clean"},
			wantVariants: 3,
			wantFiles:    16,
			assert: func(t *testing.T, outDir string) {
				t.Helper()
				assertCleanVariant(t, outDir)
				assertCorruptVersionVariant(t, outDir)
				assertCorruptBackupVariant(t, outDir)
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.variant, func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), "out")
			result := runGenerate(t, engine.GenerateRequest{
				OutDir:     outDir,
				Topics:     []string{testTopicName},
				CustomJSON: `{"variant":"` + testCase.variant + `"}`,
			})
			if got := rootEntries(t, outDir); !reflect.DeepEqual(got, testCase.wantEntries) {
				t.Fatalf("输出条目 = %v, want %v", got, testCase.wantEntries)
			}
			if len(result.Reports) != 1 || result.Reports[0].Counts["variants"] != testCase.wantVariants ||
				result.Reports[0].Counts["files"] != testCase.wantFiles {
				t.Fatalf("报告 = %#v, want variants=%d files=%d", result.Reports, testCase.wantVariants, testCase.wantFiles)
			}
			testCase.assert(t, outDir)
		})
	}
}

func TestFrozenSnapshotsAreDeterministic(t *testing.T) {
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	runGenerate(t, engine.GenerateRequest{OutDir: firstDir, Topics: []string{testTopicName}})
	runGenerate(t, engine.GenerateRequest{OutDir: secondDir, Topics: []string{testTopicName}})
	for _, relative := range []string{
		testVariantClean,
		testVariantCorruptVersion,
		testVariantCorruptBackup,
		testVariantCorruptBackup + ".migration",
	} {
		first := treeContents(t, filepath.Join(firstDir, relative))
		second := treeContents(t, filepath.Join(secondDir, relative))
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("两次生成的 %s 冻结字节不一致", relative)
		}
	}
}

func TestUnknownVariantIsRejected(t *testing.T) {
	cases := []struct {
		name string
		spec string
		want string
	}{
		{name: "未知变体", spec: `{"variant":"v9-future"}`, want: "未知的 legacy-migration 样本变体"},
		{name: "坏 JSON", spec: `{"variant":`, want: "解析 legacy-migration 定向参数失败"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), "out")
			_, err := engine.GenerateWithRegistry(context.Background(), newTestRegistry(), engine.GenerateRequest{
				OutDir:     outDir,
				RepoRoot:   testRepoRoot(t),
				Topics:     []string{testTopicName},
				CustomJSON: testCase.spec,
			})
			if err == nil {
				t.Fatal("非法定向参数期望生成失败")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %v, want %q", err, testCase.want)
			}
			if testCase.name == "未知变体" {
				for _, variant := range []string{
					testVariantClean, testVariantCorruptVersion, testVariantCorruptBackup, testVariantAll,
				} {
					if !strings.Contains(err.Error(), variant) {
						t.Fatalf("未知变体错误未列出合法变体 %q：%v", variant, err)
					}
				}
			}
			if _, statErr := os.Stat(outDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("生成失败后输出目录应被回滚，stat err = %v", statErr)
			}
		})
	}
}

func TestCorruptBackupSceneFailsRecoveryExplicitly(t *testing.T) {
	registerTestMigrationSteps(t)
	outDir := filepath.Join(t.TempDir(), "out")
	runGenerate(t, engine.GenerateRequest{OutDir: outDir, Topics: []string{testTopicName}})
	dataDir := filepath.Join(outDir, testVariantCorruptBackup)
	_, err := datamigration.Prepare(context.Background(), dataDir, "1.2.0")
	if err == nil {
		t.Fatal("损坏备份现场期望恢复失败，实际静默继续")
	}
	if !strings.Contains(err.Error(), "migration.recovery_failed") {
		t.Fatalf("error = %v, want migration.recovery_failed", err)
	}
	workspaceDir := dataDir + ".migration"
	status := readJSONObject(t, filepath.Join(workspaceDir, "status.json"))
	if status["outcome"] != "recovery-failed" || status["completed"] != false {
		t.Fatalf("恢复失败状态记录 = %#v", status)
	}
	if status["currentDataVersion"] != "1.1.0" {
		t.Fatalf("恢复失败现场版本 = %#v, want 1.1.0", status["currentDataVersion"])
	}
	if _, statErr := os.Stat(filepath.Join(workspaceDir, "process.json")); statErr != nil {
		t.Fatalf("恢复失败后 process.json 应完整保留：%v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(workspaceDir, "backup")); statErr != nil {
		t.Fatalf("恢复失败后备份目录应完整保留：%v", statErr)
	}
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.1.0" {
		t.Fatalf("恢复失败后数据版本 = %#v, exists = %v, err = %v", version, exists, err)
	}
}

// testMigrationStepsOnce 保证真实迁移系统的全局登记表只注册一次，
// 兼容同一测试进程内重复执行（如 -count=2）。
var testMigrationStepsOnce sync.Once

// registerTestMigrationSteps 登记与迁移替身一致的测试迁移链，
// 让损坏备份现场走真实迁移系统的恢复路径。
func registerTestMigrationSteps(t *testing.T) {
	t.Helper()
	testMigrationStepsOnce.Do(func() {
		steps := []datamigration.Step{
			newNoopMigrationStep("1.0.0-to-1.1.0", "1.0.0", "1.1.0"),
			newNoopMigrationStep("1.1.0-to-1.2.0", "1.1.0", "1.2.0"),
		}
		for _, step := range steps {
			if err := datamigration.Register(step); err != nil {
				t.Fatalf("登记测试迁移步骤 %s 失败：%v", step.ID, err)
			}
		}
	})
}

func newNoopMigrationStep(id string, fromVersion string, toVersion string) datamigration.Step {
	return datamigration.Step{
		ID:          id,
		FromVersion: fromVersion,
		ToVersion:   toVersion,
		Scope:       []string{".meta/counter.json"},
		Precheck:    func(context.Context, string) error { return nil },
		Apply:       func(context.Context, string) error { return nil },
		Verify:      func(context.Context, string) error { return nil },
	}
}

func TestCleanReclaimsGeneratedVariants(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out")
	runGenerate(t, engine.GenerateRequest{OutDir: outDir, Topics: []string{testTopicName}})
	if _, err := os.Stat(filepath.Join(outDir, testVariantCorruptBackup+".migration")); err != nil {
		t.Fatalf("清理前缺少迁移工作区：%v", err)
	}
	cleanResult, err := engine.Clean(engine.CleanRequest{OutDir: outDir, RepoRoot: testRepoRoot(t)})
	if err != nil {
		t.Fatalf("Clean() error = %v", err)
	}
	if !cleanResult.OK || !cleanResult.Removed {
		t.Fatalf("Clean() = %#v", cleanResult)
	}
	if _, err := os.Stat(outDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean 后输出目录应彻底删除，stat err = %v", err)
	}
	if _, err := os.Stat(outDir + ".migration"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean 不应在输出目录旁遗留工作区，stat err = %v", err)
	}
}

func newTestRegistry() *engine.Registry {
	registry := engine.NewRegistry()
	registry.RegisterTopic(legacymigration.New())
	return registry
}

func testRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := engine.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	return root
}

func runGenerate(t *testing.T, request engine.GenerateRequest) engine.GenerateResult {
	t.Helper()
	request.RepoRoot = testRepoRoot(t)
	if request.Mode == "" {
		request.Mode = engine.WriteModeFresh
	}
	result, err := engine.GenerateWithRegistry(context.Background(), newTestRegistry(), request)
	if err != nil {
		t.Fatalf("GenerateWithRegistry() error = %v", err)
	}
	return result
}

func rootEntries(t *testing.T, outDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", outDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == engine.ManifestFileName {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func treeContents(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		payload, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(relative)] = string(payload)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败：%v", root, err)
	}
	return files
}

func assertCleanVariant(t *testing.T, outDir string) {
	t.Helper()
	dataDir := filepath.Join(outDir, testVariantClean)
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("ReadStorageVersion(v1-clean) error = %v", err)
	}
	if !exists {
		t.Fatal("v1-clean 缺少 .meta/version.json")
	}
	if version.Version != "1.0.0" {
		t.Fatalf("v1-clean 冻结版本 = %q, want 1.0.0", version.Version)
	}
	wantTime := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
	if !version.CreatedAt.Equal(wantTime) || !version.UpdatedAt.Equal(wantTime) {
		t.Fatalf("v1-clean 版本时间戳 = %v/%v, want %v", version.CreatedAt, version.UpdatedAt, wantTime)
	}
	counter := readJSONObject(t, filepath.Join(dataDir, ".meta", "counter.json"))
	if counter["count"] != float64(0) {
		t.Fatalf("v1-clean counter = %#v, want 0", counter["count"])
	}
	role := readJSONObject(t, legacyRolePath(dataDir))
	if role["id"] != testFrozenRoleID {
		t.Fatalf("v1-clean 角色 id = %#v, want %q", role["id"], testFrozenRoleID)
	}
	session := readJSONObject(t, legacySessionPath(dataDir))
	if session["id"] != testFrozenSessionID || session["roleId"] != testFrozenRoleID {
		t.Fatalf("v1-clean 会话样本 = %#v", session)
	}
}

func assertCorruptVersionVariant(t *testing.T, outDir string) {
	t.Helper()
	dataDir := filepath.Join(outDir, testVariantCorruptVersion)
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err == nil {
		t.Fatalf("corrupt-version 期望被 ReadStorageVersion 显式拒绝，实际读到 %#v", version)
	}
	if exists {
		t.Fatal("corrupt-version 读取失败时不应报告版本文件存在")
	}
	payload := requireFile(t, filepath.Join(dataDir, ".meta", "version.json"))
	if json.Valid(payload) {
		t.Fatalf("corrupt-version 的版本事实应为坏 JSON：%s", payload)
	}
	counter := readJSONObject(t, filepath.Join(dataDir, ".meta", "counter.json"))
	if counter["count"] != float64(0) {
		t.Fatalf("corrupt-version 仅损坏版本事实，counter = %#v", counter["count"])
	}
	readJSONObject(t, legacyRolePath(dataDir))
	readJSONObject(t, legacySessionPath(dataDir))
}

func assertCorruptBackupVariant(t *testing.T, outDir string) {
	t.Helper()
	dataDir := filepath.Join(outDir, testVariantCorruptBackup)
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("ReadStorageVersion(corrupt-backup) error = %v", err)
	}
	if !exists || version.Version != "1.1.0" {
		t.Fatalf("corrupt-backup 现场版本 = %#v, want 1.1.0", version)
	}
	counter := readJSONObject(t, filepath.Join(dataDir, ".meta", "counter.json"))
	if counter["count"] != float64(1) {
		t.Fatalf("corrupt-backup counter = %#v, want 1", counter["count"])
	}
	workspaceDir := dataDir + ".migration"
	if filepath.Dir(workspaceDir) != outDir || filepath.Base(workspaceDir) != testVariantCorruptBackup+".migration" {
		t.Fatalf("迁移工作区不是数据目录的兄弟目录：%s", workspaceDir)
	}
	process := readJSONObject(t, filepath.Join(workspaceDir, "process.json"))
	if process["schemaVersion"] != float64(1) ||
		process["fromVersion"] != "1.0.0" ||
		process["targetVersion"] != "1.2.0" ||
		process["currentIndex"] != float64(1) ||
		process["directive"] != "continue" {
		t.Fatalf("中断过程记录 = %#v", process)
	}
	backup := objectField(t, process, "backup")
	wantManifest := "backup/run-" + testFrozenRunID + "/manifest.json"
	if backup["runID"] != testFrozenRunID || backup["manifest"] != wantManifest || backup["verified"] != true {
		t.Fatalf("中断备份信息 = %#v", backup)
	}
	manifestPath := filepath.Join(workspaceDir, "backup", "run-"+testFrozenRunID, "manifest.json")
	manifest := readJSONObject(t, manifestPath)
	if manifest["schemaVersion"] != float64(1) {
		t.Fatalf("损坏备份清单 schemaVersion = %#v", manifest["schemaVersion"])
	}
	files := arrayField(t, manifest, "files")
	if len(files) == 0 {
		t.Fatal("损坏备份清单缺少文件条目")
	}
	for _, entry := range files {
		file, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("备份清单文件条目 = %#v", entry)
		}
		digest, ok := file["sha256"].(string)
		if !ok || len(digest) == 64 {
			t.Fatalf("备份清单校验值应被刻意破坏：%#v", file["sha256"])
		}
	}
	requireFile(t, filepath.Join(workspaceDir, "backup", "run-"+testFrozenRunID, "data", ".meta", "version.json"))
	requireFile(t, filepath.Join(workspaceDir, "backup", "run-"+testFrozenRunID, "data", ".meta", "counter.json"))
}

func legacyRolePath(dataDir string) string {
	return filepath.Join(dataDir, "roles", testFrozenRoleID, "data.json")
}

func legacySessionPath(dataDir string) string {
	return filepath.Join(dataDir, "sessions", "roles", testFrozenRoleID, testFrozenSessionID, "data.json")
}

func requireFile(t *testing.T, path string) []byte {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	return payload
}

func readJSONObject(t *testing.T, path string) map[string]any {
	t.Helper()
	payload := requireFile(t, path)
	var value map[string]any
	if err := json.Unmarshal(payload, &value); err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	return value
}

func objectField(t *testing.T, object map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := object[key].(map[string]any)
	if !ok {
		t.Fatalf("字段 %s 不是对象：%#v", key, object[key])
	}
	return value
}

func arrayField(t *testing.T, object map[string]any, key string) []any {
	t.Helper()
	value, ok := object[key].([]any)
	if !ok {
		t.Fatalf("字段 %s 不是数组：%#v", key, object[key])
	}
	return value
}
