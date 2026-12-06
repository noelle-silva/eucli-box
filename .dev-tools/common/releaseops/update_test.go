package releaseops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceTopLevelJSONVersionOnlyChangesTopLevelValue(t *testing.T) {
	source := []byte("{\n  \"version\": \"0.1.0\",\n  \"nested\": {\"version\": \"9.9.9\"}\n}\n")
	updated, err := replaceTopLevelJSONVersion(source, "0.1.0", "0.1.1")
	if err != nil {
		t.Fatalf("replaceTopLevelJSONVersion() error = %v", err)
	}
	got := string(updated)
	if !strings.Contains(got, `"version": "0.1.1"`) || !strings.Contains(got, `{"version": "9.9.9"}`) {
		t.Fatalf("updated JSON = %s", got)
	}
}

func TestApplyChangesRollsBackWhenVerificationFails(t *testing.T) {
	directory := t.TempDir()
	first := filepath.Join(directory, "first.txt")
	second := filepath.Join(directory, "second.txt")
	writeTestFile(t, first, "first-original")
	writeTestFile(t, second, "second-original")

	err := applyChanges([]fileChange{
		{path: first, payload: []byte("first-updated"), mode: 0o644},
		{path: second, payload: []byte("second-updated"), mode: 0o644},
	}, func() error {
		return os.ErrInvalid
	})
	if err == nil {
		t.Fatal("applyChanges() should fail")
	}
	if got := readTestFile(t, first); got != "first-original" {
		t.Fatalf("first file = %q", got)
	}
	if got := readTestFile(t, second); got != "second-original" {
		t.Fatalf("second file = %q", got)
	}
}

func TestSetVersionUpdatesOneToolAndChangelog(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "tools", "demo")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	writeTestFile(t, filepath.Join(directory, "tool.json"), `{
  "id": "demo",
  "name": "演示工具",
  "description": "用于测试版本调整。",
  "version": "0.1.0",
  "eucliBoxCompatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
  "defaultInvocationMode": "sync",
  "type": "local"
}
`)
	writeTestFile(t, filepath.Join(directory, "README.md"), "# 演示工具\n\n这是用于版本调整验证的中文工具说明。\n")
	writeTestFile(t, filepath.Join(directory, ChangelogFileName), "{\n  \"schemaVersion\": 1,\n  \"entries\": [\n    {\n      \"version\": \"0.1.0\",\n      \"date\": \"2026-08-22\",\n      \"changes\": [\"建立工具。\"]\n    }\n  ]\n}\n")

	result, err := SetVersion(root, "tool:demo", "0.1.1", "补充版本调整验证")
	if err != nil {
		t.Fatalf("SetVersion() error = %v", err)
	}
	if result.PreviousVersion != "0.1.0" || result.Version != "0.1.1" {
		t.Fatalf("result = %#v", result)
	}
	toolJSON := readTestFile(t, filepath.Join(directory, "tool.json"))
	if !strings.Contains(toolJSON, `"version": "0.1.1"`) {
		t.Fatalf("tool.json = %s", toolJSON)
	}
	doc, err := LoadChangelog(filepath.Join(directory, ChangelogFileName))
	if err != nil {
		t.Fatalf("LoadChangelog() error = %v", err)
	}
	if len(doc.Entries) != 2 || doc.Entries[0].Version != "0.1.1" || len(doc.Entries[0].Changes) != 1 || doc.Entries[0].Changes[0] != "补充版本调整验证" {
		t.Fatalf("changelog.json = %#v", doc)
	}
}

func TestPrependChangelogVersionRejectsDuplicateVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), ChangelogFileName)
	writeTestFile(t, path, "{\n  \"schemaVersion\": 1,\n  \"entries\": [\n    {\n      \"version\": \"0.1.1\",\n      \"date\": \"2026-08-22\",\n      \"changes\": [\"已有记录。\"]\n    }\n  ]\n}\n")
	if _, err := prependChangelogVersion(path, "0.1.1", "重复记录"); err == nil {
		t.Fatal("prependChangelogVersion() should reject duplicate versions")
	}
}

func TestFormatReleaseNotesRendersMatchingVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), ChangelogFileName)
	writeTestFile(t, path, "{\n  \"schemaVersion\": 1,\n  \"entries\": [\n    {\n      \"version\": \"0.2.0\",\n      \"date\": \"2026-12-06\",\n      \"changes\": [\"新增结构化变更记录。\", \"支持脚本直接读取。\"]\n    }\n  ]\n}\n")
	notes, err := FormatReleaseNotes(path, "0.2.0", false)
	if err != nil {
		t.Fatalf("FormatReleaseNotes() error = %v", err)
	}
	want := "## 0.2.0 - 2026-12-06\n\n- 新增结构化变更记录。\n- 支持脚本直接读取。\n"
	if notes != want {
		t.Fatalf("notes = %q, want %q", notes, want)
	}
	devNotes, err := FormatReleaseNotes(path, "0.2.0.1", true)
	if err != nil {
		t.Fatalf("FormatReleaseNotes(allowMissing) error = %v", err)
	}
	if !strings.Contains(devNotes, "开发构建 0.2.0.1") {
		t.Fatalf("devNotes = %q", devNotes)
	}
}

func writeTestFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", path, err)
	}
	return string(payload)
}
