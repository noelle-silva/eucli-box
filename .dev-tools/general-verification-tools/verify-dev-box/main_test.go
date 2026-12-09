package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestManagedCommand(t *testing.T) {
	root := filepath.Join("tmp", "repo")
	want := []string{
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_devbox",
		"-run", "^TestDevBox$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-dev-box/devboxverify",
	}
	if got := managedCommand(root); !reflect.DeepEqual(got, want) {
		t.Fatalf("managedCommand() = %q，期望 %q", got, want)
	}
}

func TestParseOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "launch"), 0o755); err != nil {
		t.Fatalf("创建 launch 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "launch", "eucli-inst.toml"), []byte("version = 1\n"), 0o644); err != nil {
		t.Fatalf("写入清单失败：%v", err)
	}
	instBin := writeInstStub(t, t.TempDir())

	opts, err := parseOptions([]string{"-root", root, "-inst-bin", instBin, "-json"})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.root != root {
		t.Fatalf("root = %s，期望 %s", opts.root, root)
	}
	if opts.instBin != instBin {
		t.Fatalf("instBin = %s，期望 %s", opts.instBin, instBin)
	}
	if opts.key != defaultKey {
		t.Fatalf("key = %s，期望缺省值 %s", opts.key, defaultKey)
	}
	if !opts.json {
		t.Fatal("期望 -json 被解析为 true")
	}

	if _, err := parseOptions([]string{"-root", root, "-inst-bin", instBin, "-key", "  "}); err == nil {
		t.Fatal("期望空白访问钥匙返回错误")
	}

	incomplete := t.TempDir()
	if _, err := parseOptions([]string{"-root", incomplete, "-inst-bin", instBin}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
}

// writeInstStub 写入一个 eucli-inst 可执行桩文件。
func writeInstStub(t *testing.T, dir string) string {
	t.Helper()
	name := "eucli-inst"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("stub"), 0o755); err != nil {
		t.Fatalf("写入桩文件 %s 失败：%v", path, err)
	}
	return path
}
