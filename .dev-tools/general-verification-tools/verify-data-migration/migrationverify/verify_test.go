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

func TestLeaseOptionsCarriesProfileAndVars(t *testing.T) {
	opts := leaseOptions("repo-root", "eucli-inst", "mig-example", "box-exe")
	if opts.InstBin != "eucli-inst" || opts.RepoRoot != "repo-root" || opts.Profile != verifyProfile || opts.Name != "mig-example" {
		t.Fatalf("lease options = %#v", opts)
	}
	if opts.Vars["box_exe"] != "box-exe" || opts.Vars["key"] != migrationKey {
		t.Fatalf("lease vars = %#v", opts.Vars)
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
