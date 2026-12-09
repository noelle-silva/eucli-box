package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// writeRepoFixture 写入满足 instclient.FindRepoRoot 校验的最小仓库目录。
func writeRepoFixture(t *testing.T) string {
	t.Helper()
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
	return root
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

func TestParseOptionsDefaults(t *testing.T) {
	root := writeRepoFixture(t)
	instBin := writeInstStub(t, t.TempDir())

	opts, err := parseOptions([]string{"-root", root, "-inst-bin", instBin})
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
	if opts.mode != defaultMode {
		t.Fatalf("mode = %s，期望缺省值 %s", opts.mode, defaultMode)
	}
	if opts.testPattern != defaultTestPattern {
		t.Fatalf("testPattern = %s，期望 %s", opts.testPattern, defaultTestPattern)
	}
}

func TestParseOptionsExperienceMode(t *testing.T) {
	root := writeRepoFixture(t)
	instBin := writeInstStub(t, t.TempDir())

	opts, err := parseOptions([]string{"-root", root, "-inst-bin", instBin, "-mode", "experience", "-key", "custom-key"})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.mode != "experience" || opts.testPattern != experienceTestPattern {
		t.Fatalf("体验模式解析 = %s / %s", opts.mode, opts.testPattern)
	}
	if opts.key != "custom-key" {
		t.Fatalf("key = %s，期望 custom-key", opts.key)
	}
}

func TestParseOptionsRejectsInvalidValues(t *testing.T) {
	root := writeRepoFixture(t)
	instBin := writeInstStub(t, t.TempDir())

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"未知模式", []string{"-root", root, "-inst-bin", instBin, "-mode", "smoke"}, "default 或 experience"},
		{"空白钥匙", []string{"-root", root, "-inst-bin", instBin, "-key", "  "}, "访问钥匙"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := parseOptions(testCase.args)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("parseOptions() error = %v，期望包含 %q", err, testCase.want)
			}
		})
	}

	incomplete := t.TempDir()
	if err := os.WriteFile(filepath.Join(incomplete, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if _, err := parseOptions([]string{"-root", incomplete, "-inst-bin", instBin}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
}

func TestVerificationEnv(t *testing.T) {
	opts := options{root: filepath.Join("tmp", "repo"), instBin: filepath.Join("tmp", "eucli-inst.exe"), key: "secret"}
	boxExe := filepath.Join("tmp", "eucli-box.exe")

	got := verificationEnv(opts, boxExe)
	want := []string{
		"EUCLI_INST_BIN=" + opts.instBin,
		"EUCLI_TOOL_PLUGIN_UPDATE_REPO=" + opts.root,
		"EUCLI_TOOL_PLUGIN_UPDATE_BOX=" + boxExe,
		"EUCLI_TOOL_PLUGIN_UPDATE_KEY=secret",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("verificationEnv() = %q，期望 %q", got, want)
	}
}
