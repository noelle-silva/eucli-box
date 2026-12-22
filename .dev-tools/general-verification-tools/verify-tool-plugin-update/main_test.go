package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeRepoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "fw-app.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("写入 fw-app.json 失败：%v", err)
	}
	return root
}

func TestParseOptionsDefaults(t *testing.T) {
	root := writeRepoFixture(t)

	opts, err := parseOptions([]string{"-root", root})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.root != root || opts.key != defaultKey || opts.mode != defaultMode || opts.testPattern != defaultTestPattern {
		t.Fatalf("opts = %+v", opts)
	}
}

func TestParseOptionsExperienceMode(t *testing.T) {
	root := writeRepoFixture(t)

	opts, err := parseOptions([]string{"-root", root, "-mode", "experience", "-key", "custom-key"})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.mode != "experience" || opts.testPattern != experienceTestPattern || opts.key != "custom-key" {
		t.Fatalf("opts = %+v", opts)
	}
}

func TestParseOptionsRejectsInvalidValues(t *testing.T) {
	root := writeRepoFixture(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"未知模式", []string{"-root", root, "-mode", "smoke"}, "default 或 experience"},
		{"空白钥匙", []string{"-root", root, "-key", "  "}, "访问钥匙"},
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
	_ = os.WriteFile(filepath.Join(incomplete, "go.mod"), []byte("module demo\n"), 0o644)
	if _, err := parseOptions([]string{"-root", incomplete}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
}

func TestVerificationEnv(t *testing.T) {
	opts := options{root: filepath.Join("tmp", "repo"), key: "secret"}
	boxExe := filepath.Join("tmp", "eucli-box.exe")

	got := verificationEnv(opts, boxExe)
	want := []string{
		"EUCLI_TOOL_PLUGIN_UPDATE_REPO=" + opts.root,
		"EUCLI_TOOL_PLUGIN_UPDATE_BOX=" + boxExe,
		"EUCLI_TOOL_PLUGIN_UPDATE_KEY=secret",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("verificationEnv() = %q，期望 %q", got, want)
	}
}
