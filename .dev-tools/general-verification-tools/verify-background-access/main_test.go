package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestModeTestPattern(t *testing.T) {
	if got := (options{mode: modeDefault}).testPattern(); got != "^TestBackgroundAccess$" {
		t.Fatalf("default testPattern() = %s", got)
	}
	if got := (options{mode: modeExperience}).testPattern(); got != "^TestBackgroundAccessExperience$" {
		t.Fatalf("experience testPattern() = %s", got)
	}
}

func TestManagedCommand(t *testing.T) {
	root := filepath.Join("tmp", "repo")
	want := []string{
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_background_access",
		"-run", "^TestBackgroundAccess$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-background-access/backgroundaccessverify",
	}
	if got := managedCommand(root, "^TestBackgroundAccess$"); !reflect.DeepEqual(got, want) {
		t.Fatalf("managedCommand() = %q，期望 %q", got, want)
	}
}

func TestParseOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "fw-app.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("写入 fw-app.json 失败：%v", err)
	}

	opts, err := parseOptions([]string{"-root", root, "-mode", "experience"})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.root != root || opts.key != defaultKey || opts.mode != modeExperience {
		t.Fatalf("opts = %+v", opts)
	}

	if _, err := parseOptions([]string{"-root", root, "-key", "  "}); err == nil {
		t.Fatal("期望空白访问钥匙返回错误")
	}
	if _, err := parseOptions([]string{"-root", root, "-mode", "unknown"}); err == nil {
		t.Fatal("期望未知验证阶段返回错误")
	}
	if _, err := parseOptions([]string{"-root", t.TempDir()}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
}
