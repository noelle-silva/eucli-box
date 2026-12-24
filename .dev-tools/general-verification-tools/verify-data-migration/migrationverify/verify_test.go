package migrationverify

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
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

func TestAssertBackupManifestScopedToProviders(t *testing.T) {
	valid := inspectedBackupManifest{
		SchemaVersion: 1,
		TotalBytes:    2048,
	}
	valid.Files = append(valid.Files,
		struct {
			Path      string `json:"path"`
			SizeBytes int64  `json:"sizeBytes"`
			SHA256    string `json:"sha256"`
		}{Path: ".meta/version.json", SizeBytes: 120},
		struct {
			Path      string `json:"path"`
			SizeBytes int64  `json:"sizeBytes"`
			SHA256    string `json:"sha256"`
		}{Path: "providers/td-legacy-openai/data.json", SizeBytes: 1928},
	)
	if err := assertBackupManifestScopedToProviders(valid); err != nil {
		t.Fatalf("valid scoped manifest rejected: %v", err)
	}

	leaked := valid
	leaked.Files = append(leaked.Files, struct {
		Path      string `json:"path"`
		SizeBytes int64  `json:"sizeBytes"`
		SHA256    string `json:"sha256"`
	}{Path: "uploads/b001/shard-00/item-00000.dat", SizeBytes: 96})
	if err := assertBackupManifestScopedToProviders(leaked); err == nil {
		t.Fatal("expected manifest containing uploads/ to be rejected")
	}

	oversized := valid
	oversized.TotalBytes = heavyBackupMaxBytes + 1
	if err := assertBackupManifestScopedToProviders(oversized); err == nil {
		t.Fatal("expected oversized backup manifest to be rejected")
	}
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
