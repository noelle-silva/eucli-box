package migrationverify

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
	boxmigrations "eucli-box/src/data-migration-system/migrations"
)

func TestStatusVocabularyCheck(t *testing.T) {
	for _, word := range statusVocabulary {
		if !containsString(statusVocabulary, word) {
			t.Fatalf("vocabulary missing %s", word)
		}
	}
	for _, word := range []string{"half-migrated", "", "data-changed"} {
		if containsString(statusVocabulary, word) {
			t.Fatalf("vocabulary wrongly contains %q", word)
		}
	}
	if len(statusVocabulary) != 4 {
		t.Fatalf("vocabulary must have exactly four words")
	}
}

func TestReadMigrationStatusParsesRecord(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "case-x", "data")
	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload := `{
  "schemaVersion": 1,
  "outcome": "recovered",
  "fromVersion": "1.0.0",
  "targetVersion": "1.2.0",
  "currentDataVersion": "1.0.0",
  "stepIDs": ["1.0.0-to-1.1.0", "1.1.0-to-1.2.0"],
  "completed": true,
  "detail": "数据已恢复到迁移开始前",
  "updatedAt": "2026-08-13T10:01:00.000000000Z"
}
`
	if err := os.WriteFile(filepath.Join(workspaceDir, "status.json"), []byte(payload), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		t.Fatalf("readMigrationStatus() error = %v", err)
	}
	if status.Outcome != "recovered" || status.FromVersion != "1.0.0" || status.TargetVersion != "1.2.0" || status.CurrentDataVersion != "1.0.0" || !status.Completed {
		t.Fatalf("status = %#v", status)
	}
	if !containsString(statusVocabulary, status.Outcome) {
		t.Fatalf("outcome %q outside vocabulary", status.Outcome)
	}
}

func TestWriteAndReadDataVersion(t *testing.T) {
	dataDir := t.TempDir()
	if err := writeDataVersion(dataDir, "1.2.0"); err != nil {
		t.Fatalf("writeDataVersion() error = %v", err)
	}
	version, err := readDataVersion(dataDir)
	if err != nil {
		t.Fatalf("readDataVersion() error = %v", err)
	}
	if version != "1.2.0" {
		t.Fatalf("version = %q", version)
	}
	payload, err := os.ReadFile(datapaths.VersionFile(dataDir))
	if err != nil {
		t.Fatalf("read version file: %v", err)
	}
	var record map[string]any
	if err := json.Unmarshal(payload, &record); err != nil {
		t.Fatalf("unmarshal version file: %v", err)
	}
	if record["version"] != "1.2.0" {
		t.Fatalf("version record = %#v", record)
	}
}

func TestContainsReadyMark(t *testing.T) {
	if !containsReadyMark("eucli-box v0.1.1 is ready — listening on http://127.0.0.1:1") {
		t.Fatalf("ready mark not detected")
	}
	if containsReadyMark("数据迁移准备失败：数据版本过高") {
		t.Fatalf("failure output wrongly treated as ready")
	}
}

func TestCheckSummaryAggregatesFailures(t *testing.T) {
	summary := &checkSummary{}
	summary.pass("通过项", "断言成立")
	if err := summary.finish(); err != nil {
		t.Fatalf("finish() error = %v", err)
	}
	summary.fail("失败项", errors.New("断言不成立"))
	err := summary.finish()
	if err == nil || !strings.Contains(err.Error(), "失败项：断言不成立") {
		t.Fatalf("finish() error = %v", err)
	}
}

func TestNewLeaseNameIsTaggedAndNumeric(t *testing.T) {
	name := newLeaseName("initial")
	prefix := "mig-initial-"
	if !strings.HasPrefix(name, prefix) {
		t.Fatalf("lease name = %q, want prefix %q", name, prefix)
	}
	if _, err := strconv.ParseInt(strings.TrimPrefix(name, prefix), 10, 64); err != nil {
		t.Fatalf("lease name suffix is not numeric: %v", err)
	}
}

func TestExpectedBackupScopesForChain(t *testing.T) {
	noop := func(context.Context, string) error { return nil }

	officialScopes, err := expectedBackupScopesForChain(boxmigrations.Steps(), heavyV130SourceVersion, boxmigrations.TargetDataVersion)
	if err != nil {
		t.Fatalf("expectedBackupScopesForChain(official) error = %v", err)
	}
	if !containsString(officialScopes, datapaths.RelVersionFile) {
		t.Fatalf("official scopes %v missing %s", officialScopes, datapaths.RelVersionFile)
	}
	if !containsString(officialScopes, datapaths.RelProvidersDir) {
		t.Fatalf("official scopes %v missing %s", officialScopes, datapaths.RelProvidersDir)
	}

	// 验证未来新增 1.4.0 -> 1.5.0 步骤包含其他核心作用域（如 roles、sessions）时动态纳入预期范围
	extended := append(boxmigrations.Steps(), datamigration.Step{
		ID:          "1.4.0-to-1.5.0",
		FromVersion: "1.4.0",
		ToVersion:   "1.5.0",
		Scope:       []string{datapaths.RelRolesDir, datapaths.RelSessionsDir},
		Precheck:    noop,
		Apply:       noop,
		Verify:      noop,
	})
	futureScopes, err := expectedBackupScopesForChain(extended, "1.3.0", "1.5.0")
	if err != nil {
		t.Fatalf("expectedBackupScopesForChain(1.3.0->1.5.0) error = %v", err)
	}
	wantFuture := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir, datapaths.RelRolesDir, datapaths.RelSessionsDir}
	if !reflect.DeepEqual(futureScopes, wantFuture) {
		t.Fatalf("futureScopes = %v, want %v", futureScopes, wantFuture)
	}

	if _, err := expectedBackupScopesForChain(boxmigrations.Steps(), "1.3.0", "9.9.9"); err == nil {
		t.Fatal("expected missing migration step chain to return error")
	}
}

func TestAssertBackupManifestMatchesScopes(t *testing.T) {
	type manifestFile = struct {
		Path      string `json:"path"`
		SizeBytes int64  `json:"sizeBytes"`
		SHA256    string `json:"sha256"`
	}
	const maxBytes int64 = 128 * 1024

	currentScopes := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir}
	valid := inspectedBackupManifest{
		SchemaVersion: 1,
		TotalBytes:    2048,
		Files: []manifestFile{
			{Path: ".meta/version.json", SizeBytes: 120},
			{Path: "providers/td-legacy-openai/data.json", SizeBytes: 1928},
		},
	}
	if err := assertBackupManifestMatchesScopes(valid, currentScopes, heavyExcludedUnrelatedDirs, maxBytes); err != nil {
		t.Fatalf("valid scoped manifest rejected: %v", err)
	}

	// 验证未来迁移合法包含 roles/ 与 sessions/ 时不会误报失败
	futureScopes := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir, datapaths.RelRolesDir, datapaths.RelSessionsDir}
	futureManifest := inspectedBackupManifest{
		SchemaVersion: 1,
		TotalBytes:    4096,
		Files: []manifestFile{
			{Path: ".meta/version.json", SizeBytes: 120},
			{Path: "providers/td-legacy-openai/data.json", SizeBytes: 1928},
			{Path: "roles/td-v130-role/data.json", SizeBytes: 1024},
			{Path: "sessions/roles/td-v130-role/td-v130-session/data.json", SizeBytes: 1024},
		},
	}
	if err := assertBackupManifestMatchesScopes(futureManifest, futureScopes, heavyExcludedUnrelatedDirs, maxBytes); err != nil {
		t.Fatalf("valid future multi-scope manifest rejected: %v", err)
	}

	// 验证未在当前链声明的核心目录（如 roles/）仍被严格拦截
	if err := assertBackupManifestMatchesScopes(futureManifest, currentScopes, heavyExcludedUnrelatedDirs, maxBytes); err == nil {
		t.Fatal("expected undeclared scope entry roles/ to be rejected when not in allowedScopes")
	}

	// 验证无关非核心目录（uploads/、workspaces/、cache/）100% 拒绝
	for _, leakPath := range []string{
		"uploads/b001/shard-00/item-00000.dat",
		"workspaces/unrelated-blobs/blob-00.bin",
		"cache/b001/shard-00/item-00001.dat",
	} {
		leaked := inspectedBackupManifest{
			SchemaVersion: 1,
			TotalBytes:    2144,
			Files:         append(append([]manifestFile(nil), valid.Files...), manifestFile{Path: leakPath, SizeBytes: 96}),
		}
		if err := assertBackupManifestMatchesScopes(leaked, currentScopes, heavyExcludedUnrelatedDirs, maxBytes); err == nil {
			t.Fatalf("expected manifest containing unrelated %q to be rejected", leakPath)
		}
	}

	oversized := valid
	oversized.TotalBytes = maxBytes + 1
	if err := assertBackupManifestMatchesScopes(oversized, currentScopes, heavyExcludedUnrelatedDirs, maxBytes); err == nil {
		t.Fatal("expected oversized backup manifest to be rejected")
	}
}

func TestAssertBackupDiskMatchesScopes(t *testing.T) {
	writeRel := func(t *testing.T, root string, rel string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte("{}\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	t.Run("accepts_declared_scopes_including_future_core_dirs", func(t *testing.T) {
		dir := t.TempDir()
		writeRel(t, dir, ".meta/version.json")
		writeRel(t, dir, "providers/p1/data.json")
		writeRel(t, dir, "roles/r1/data.json")
		scopes := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir, datapaths.RelRolesDir}
		if err := assertBackupDiskMatchesScopes(dir, scopes, heavyExcludedUnrelatedDirs); err != nil {
			t.Fatalf("valid backup disk rejected: %v", err)
		}
	})

	t.Run("rejects_excluded_unrelated_directories_even_when_empty", func(t *testing.T) {
		for _, excluded := range []string{"uploads", "workspaces", "cache"} {
			dir := t.TempDir()
			writeRel(t, dir, ".meta/version.json")
			writeRel(t, dir, "providers/p1/data.json")
			if err := os.MkdirAll(filepath.Join(dir, excluded), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", excluded, err)
			}
			scopes := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir}
			if err := assertBackupDiskMatchesScopes(dir, scopes, heavyExcludedUnrelatedDirs); err == nil {
				t.Fatalf("expected backup disk containing %s/ to be rejected", excluded)
			}
		}
	})

	t.Run("rejects_file_outside_declared_scopes", func(t *testing.T) {
		dir := t.TempDir()
		writeRel(t, dir, ".meta/version.json")
		writeRel(t, dir, "providers/p1/data.json")
		writeRel(t, dir, "roles/r1/data.json")
		scopes := []string{datapaths.RelVersionFile, datapaths.RelProvidersDir}
		if err := assertBackupDiskMatchesScopes(dir, scopes, heavyExcludedUnrelatedDirs); err == nil {
			t.Fatal("expected out-of-scope file roles/r1/data.json on backup disk to be rejected")
		}
	})
}

func TestAssertBoxMigratingError(t *testing.T) {
	okPayload := []byte(`{"error":{"code":"gateway.box_migrating","message":"migrating"}}`)
	if err := assertBoxMigratingError("POST", "/api/providers", rawHTTPResult{status: 503, body: okPayload}); err != nil {
		t.Fatalf("valid 503 box_migrating rejected: %v", err)
	}
	if err := assertBoxMigratingError("POST", "/api/providers", rawHTTPResult{status: 204, body: nil}); err == nil {
		t.Fatal("expected 204 to fail box_migrating check")
	}
	wrongCode := []byte(`{"error":{"code":"gateway.internal_error","message":"boom"}}`)
	if err := assertBoxMigratingError("POST", "/api/providers", rawHTTPResult{status: 503, body: wrongCode}); err == nil {
		t.Fatal("expected wrong error code to fail box_migrating check")
	}
}

func TestAssertLegacyProvidersMigrated(t *testing.T) {
	okList := []types.ProviderSummary{
		{ID: "td-legacy-openai", ConnectionMode: types.ProviderConnectionModeAPI},
		{ID: "td-legacy-anthropic", ConnectionMode: types.ProviderConnectionModeAPI},
	}
	if err := assertLegacyProvidersMigrated(okList, []string{"td-legacy-openai", "td-legacy-anthropic"}); err != nil {
		t.Fatalf("valid migrated providers rejected: %v", err)
	}
	missingMode := []types.ProviderSummary{
		{ID: "td-legacy-openai", ConnectionMode: ""},
	}
	if err := assertLegacyProvidersMigrated(missingMode, []string{"td-legacy-openai"}); err == nil {
		t.Fatal("expected provider without connectionMode to fail")
	}
}
