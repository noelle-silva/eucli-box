package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBuildRunArgs(t *testing.T) {
	root := filepath.Join("tmp", "repo")
	boxExe := filepath.Join(root, "eucli-box.exe")
	base := []string{
		"run",
		"--repo", root,
		"--profile", "verify",
		"--var", "box_exe=" + boxExe,
		"--var", "key=" + defaultKey,
		"--",
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_devbox",
		"-run", "^TestDevBox$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-dev-box/devboxverify",
	}
	if got := buildRunArgs(options{root: root, key: defaultKey}, boxExe); !reflect.DeepEqual(got, base) {
		t.Fatalf("buildRunArgs() = %q, want %q", got, base)
	}
	withJSON := append([]string{"--json"}, base...)
	if got := buildRunArgs(options{root: root, key: defaultKey, json: true}, boxExe); !reflect.DeepEqual(got, withJSON) {
		t.Fatalf("buildRunArgs(json) = %q, want %q", got, withJSON)
	}
}

func TestResolveInstBin(t *testing.T) {
	dir := t.TempDir()
	explicitBin := filepath.Join(dir, "explicit-eucli-inst.exe")
	envBin := filepath.Join(dir, "env-eucli-inst.exe")
	for _, path := range []string{explicitBin, envBin} {
		if err := os.WriteFile(path, []byte("stub"), 0o755); err != nil {
			t.Fatalf("写入桩文件 %s 失败：%v", path, err)
		}
	}

	t.Run("显式路径优先于环境变量", func(t *testing.T) {
		t.Setenv("EUCLI_INST_BIN", envBin)
		got, err := resolveInstBin(explicitBin)
		if err != nil {
			t.Fatalf("resolveInstBin() 失败：%v", err)
		}
		if got != explicitBin {
			t.Fatalf("resolveInstBin() = %s，期望 %s", got, explicitBin)
		}
	})

	t.Run("缺省时读取环境变量", func(t *testing.T) {
		t.Setenv("EUCLI_INST_BIN", envBin)
		got, err := resolveInstBin("")
		if err != nil {
			t.Fatalf("resolveInstBin() 失败：%v", err)
		}
		if got != envBin {
			t.Fatalf("resolveInstBin() = %s，期望 %s", got, envBin)
		}
	})

	t.Run("全部缺失时快速失败", func(t *testing.T) {
		t.Setenv("EUCLI_INST_BIN", "")
		t.Setenv("PATH", t.TempDir())
		if _, err := resolveInstBin(""); err == nil {
			t.Fatal("期望未找到 eucli-inst 时返回错误")
		}
	})
}
