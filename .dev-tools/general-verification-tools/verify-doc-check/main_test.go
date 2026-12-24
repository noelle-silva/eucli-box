package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveEdmBin(t *testing.T) {
	lookPathUnavailable := errors.New("PATH 中不存在 edm")
	tests := []struct {
		name         string
		flagValue    string
		envValue     string
		pathValue    string
		pathErr      error
		wantLookPath bool
		want         string
		wantErr      bool
	}{
		{
			name:      "参数优先于环境变量与 PATH",
			flagValue: "C:/flag/edm.exe",
			envValue:  "C:/env/edm.exe",
			pathValue: "C:/path/edm.exe",
			want:      "C:/flag/edm.exe",
		},
		{
			name:      "参数为空时环境变量优先于 PATH",
			envValue:  "C:/env/edm.exe",
			pathValue: "C:/path/edm.exe",
			want:      "C:/env/edm.exe",
		},
		{
			name:         "参数与环境变量为空时取 PATH 结果",
			pathValue:    "C:/path/edm.exe",
			wantLookPath: true,
			want:         "C:/path/edm.exe",
		},
		{
			name:         "三者都不可用时返回错误",
			pathErr:      lookPathUnavailable,
			wantLookPath: true,
			wantErr:      true,
		},
		{
			name:         "仅含空白的参数与环境变量视为未提供",
			flagValue:    " \t ",
			envValue:     "   ",
			pathValue:    "C:/path/edm.exe",
			wantLookPath: true,
			want:         "C:/path/edm.exe",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key != "EDM_BIN" {
					t.Fatalf("getenv 键 = %q，期望 EDM_BIN", key)
				}
				return test.envValue
			}
			lookPathCalled := false
			lookPath := func(name string) (string, error) {
				lookPathCalled = true
				if name != "edm" {
					t.Fatalf("lookPath 名称 = %q，期望 edm", name)
				}
				return test.pathValue, test.pathErr
			}
			got, err := resolveEdmBin(test.flagValue, getenv, lookPath)
			if lookPathCalled != test.wantLookPath {
				t.Fatalf("lookPath 调用 = %t，期望 %t", lookPathCalled, test.wantLookPath)
			}
			if test.wantErr {
				if err == nil {
					t.Fatal("resolveEdmBin() error = nil，期望错误")
				}
				for _, fragment := range []string{"-edm-bin", "EDM_BIN"} {
					if !strings.Contains(err.Error(), fragment) {
						t.Fatalf("错误 %q 缺少片段 %q", err, fragment)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveEdmBin() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("resolveEdmBin() = %q，期望 %q", got, test.want)
			}
		})
	}
}

func TestParseScanMode(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    scanMode
		wantErr bool
	}{
		{name: "auto 模式", value: "auto", want: modeAuto},
		{name: "source 模式", value: "source", want: modeSource},
		{name: "management 模式", value: "management", want: modeManagement},
		{name: "允许首尾空白", value: "  source  ", want: modeSource},
		{name: "未知模式显式报错", value: "wiki", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseScanMode(test.value)
			if test.wantErr {
				if err == nil {
					t.Fatal("parseScanMode() error = nil，期望错误")
				}
				if !strings.Contains(err.Error(), "未知扫描模式") {
					t.Fatalf("错误 %q 缺少片段 %q", err, "未知扫描模式")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseScanMode() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("parseScanMode() = %q，期望 %q", got, test.want)
			}
		})
	}
}

func TestBuildCheckArgs(t *testing.T) {
	got, err := buildCheckArgs(checkOptions{mode: modeSource, strict: true, maxDepth: -1}, "/repo")
	if err != nil {
		t.Fatalf("buildCheckArgs() error = %v", err)
	}
	want := []string{"check", "--mode", "source", "--strict", "/repo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildCheckArgs() = %v，期望 %v", got, want)
	}

	gotOverride, err := buildCheckArgs(checkOptions{mode: modeAuto, strict: false, maxDepth: 2}, "/repo")
	if err != nil {
		t.Fatalf("buildCheckArgs() error = %v", err)
	}
	wantOverride := []string{"check", "--mode", "auto", "--max-depth", "2", "/repo"}
	if !reflect.DeepEqual(gotOverride, wantOverride) {
		t.Fatalf("buildCheckArgs() = %v，期望 %v", gotOverride, wantOverride)
	}

	if _, err := buildCheckArgs(checkOptions{mode: modeSource, strict: true, maxDepth: -2}, "/repo"); err == nil {
		t.Fatal("buildCheckArgs(maxDepth=-2) error = nil，期望非法跳数错误")
	}
}

func TestResolveRepositoryRoot(t *testing.T) {
	t.Run("缺少 go.mod 与 README.md 时拒绝", func(t *testing.T) {
		_, err := resolveRepositoryRoot(t.TempDir())
		if err == nil {
			t.Fatal("resolveRepositoryRoot() error = nil，期望错误")
		}
		if !strings.Contains(err.Error(), "go.mod") {
			t.Fatalf("错误 %q 缺少片段 %q", err, "go.mod")
		}
	})
	t.Run("缺少 README.md 时显式拒绝", func(t *testing.T) {
		root := t.TempDir()
		writeTempFile(t, filepath.Join(root, "go.mod"), "module example\n")
		_, err := resolveRepositoryRoot(root)
		if err == nil {
			t.Fatal("resolveRepositoryRoot() error = nil，期望错误")
		}
		if !strings.Contains(err.Error(), "README.md") {
			t.Fatalf("错误 %q 缺少片段 %q", err, "README.md")
		}
	})
	t.Run("go.mod 与 README.md 齐备时返回绝对路径", func(t *testing.T) {
		root := t.TempDir()
		writeTempFile(t, filepath.Join(root, "go.mod"), "module example\n")
		writeTempFile(t, filepath.Join(root, "README.md"), "# Demo\n")
		got, err := resolveRepositoryRoot(root)
		if err != nil {
			t.Fatalf("resolveRepositoryRoot() error = %v", err)
		}
		want, err := filepath.Abs(root)
		if err != nil {
			t.Fatalf("解析期望路径失败：%v", err)
		}
		if got != want {
			t.Fatalf("resolveRepositoryRoot() = %q，期望 %q", got, want)
		}
	})
}

func TestRunRejectsUnknownMode(t *testing.T) {
	err := run(context.Background(), []string{"-mode", "wiki"})
	if err == nil {
		t.Fatal("run() error = nil，期望未知模式错误")
	}
	if !strings.Contains(err.Error(), "未知扫描模式") {
		t.Fatalf("错误 %q 缺少片段 %q", err, "未知扫描模式")
	}
}

// TestOneHopAndBrokenLinkAreBlockedByEdm 是负向反证测试：
// 在临时目录构造两跳文档与死链，用真实 edm 执行体检，必须同时拦截 depth-exceeded 与 dead-link。
func TestOneHopAndBrokenLinkAreBlockedByEdm(t *testing.T) {
	edmBin, err := resolveEdmBin("", os.Getenv, exec.LookPath)
	if err != nil {
		t.Fatalf("负向反证测试需要可用的 edm：%v", err)
	}
	scanDir := t.TempDir()
	writeTempFile(t, filepath.Join(scanDir, "README.md"), "# Root\n\n- [Docs](docs/README.md)\n- [Missing](missing.md)\n")
	writeTempFile(t, filepath.Join(scanDir, "docs", "README.md"), "# Docs\n\n- [Deep](deep.md)\n")
	writeTempFile(t, filepath.Join(scanDir, "docs", "deep.md"), "# Deep\n")

	args, err := buildCheckArgs(checkOptions{mode: modeSource, strict: true, maxDepth: -1}, scanDir)
	if err != nil {
		t.Fatalf("buildCheckArgs() error = %v", err)
	}
	var output bytes.Buffer
	checkErr := runCheck(context.Background(), edmBin, scanDir, args, &output, &output)
	if checkErr == nil {
		t.Fatalf("两跳文档与死链未被拦截，edm 输出：%s", output.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(checkErr, &exitErr) {
		t.Fatalf("edm 未以退出码失败：%v（输出：%s）", checkErr, output.String())
	}
	if exitErr.ExitCode() == 0 {
		t.Fatalf("edm 退出码 = 0，期望非零（输出：%s）", output.String())
	}
	for _, expectedRule := range []string{"depth-exceeded", "dead-link"} {
		if !strings.Contains(output.String(), expectedRule) {
			t.Fatalf("edm 输出缺少规则 %q，实际输出：%s", expectedRule, output.String())
		}
	}
}

func writeTempFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("创建临时目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入临时文件 %s 失败：%v", path, err)
	}
}
