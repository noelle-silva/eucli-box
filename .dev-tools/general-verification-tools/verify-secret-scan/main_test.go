package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveGitleaksBin(t *testing.T) {
	lookPathUnavailable := errors.New("PATH 中不存在 gitleaks")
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
			flagValue: "C:/flag/gitleaks.exe",
			envValue:  "C:/env/gitleaks.exe",
			pathValue: "C:/path/gitleaks.exe",
			want:      "C:/flag/gitleaks.exe",
		},
		{
			name:      "参数为空时环境变量优先于 PATH",
			envValue:  "C:/env/gitleaks.exe",
			pathValue: "C:/path/gitleaks.exe",
			want:      "C:/env/gitleaks.exe",
		},
		{
			name:         "参数与环境变量为空时取 PATH 结果",
			pathValue:    "C:/path/gitleaks.exe",
			wantLookPath: true,
			want:         "C:/path/gitleaks.exe",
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
			pathValue:    "C:/path/gitleaks.exe",
			wantLookPath: true,
			want:         "C:/path/gitleaks.exe",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key != "GITLEAKS_BIN" {
					t.Fatalf("getenv 键 = %q，期望 GITLEAKS_BIN", key)
				}
				return test.envValue
			}
			lookPathCalled := false
			lookPath := func(name string) (string, error) {
				lookPathCalled = true
				if name != "gitleaks" {
					t.Fatalf("lookPath 名称 = %q，期望 gitleaks", name)
				}
				return test.pathValue, test.pathErr
			}
			got, err := resolveGitleaksBin(test.flagValue, getenv, lookPath)
			if lookPathCalled != test.wantLookPath {
				t.Fatalf("lookPath 调用 = %t，期望 %t", lookPathCalled, test.wantLookPath)
			}
			if test.wantErr {
				if err == nil {
					t.Fatal("resolveGitleaksBin() error = nil，期望错误")
				}
				for _, fragment := range []string{"-gitleaks-bin", "GITLEAKS_BIN"} {
					if !strings.Contains(err.Error(), fragment) {
						t.Fatalf("错误 %q 缺少片段 %q", err, fragment)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveGitleaksBin() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("resolveGitleaksBin() = %q，期望 %q", got, test.want)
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
		{name: "all 模式", value: "all", want: modeAll},
		{name: "dir 模式", value: "dir", want: modeDir},
		{name: "staged 模式", value: "staged", want: modeStaged},
		{name: "git 模式", value: "git", want: modeGit},
		{name: "允许首尾空白", value: "  git  ", want: modeGit},
		{name: "未知模式显式报错", value: "history", wantErr: true},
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

func TestResolveRepositoryRoot(t *testing.T) {
	t.Run("缺少 go.mod 与 .gitleaks.toml 时拒绝", func(t *testing.T) {
		_, err := resolveRepositoryRoot(t.TempDir())
		if err == nil {
			t.Fatal("resolveRepositoryRoot() error = nil，期望错误")
		}
		if !strings.Contains(err.Error(), "go.mod") {
			t.Fatalf("错误 %q 缺少片段 %q", err, "go.mod")
		}
	})
	t.Run("缺少 .gitleaks.toml 时显式拒绝", func(t *testing.T) {
		root := t.TempDir()
		writeTempFile(t, filepath.Join(root, "go.mod"), "module example\n")
		_, err := resolveRepositoryRoot(root)
		if err == nil {
			t.Fatal("resolveRepositoryRoot() error = nil，期望错误")
		}
		if !strings.Contains(err.Error(), ".gitleaks.toml") {
			t.Fatalf("错误 %q 缺少片段 %q", err, ".gitleaks.toml")
		}
	})
	t.Run("go.mod 与 .gitleaks.toml 齐备时返回绝对路径", func(t *testing.T) {
		root := t.TempDir()
		writeTempFile(t, filepath.Join(root, "go.mod"), "module example\n")
		writeTempFile(t, filepath.Join(root, ".gitleaks.toml"), "[extend]\nuseDefault = true\n")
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
	err := run(context.Background(), []string{"-mode", "history"})
	if err == nil {
		t.Fatal("run() error = nil，期望未知模式错误")
	}
	if !strings.Contains(err.Error(), "未知扫描模式") {
		t.Fatalf("错误 %q 缺少片段 %q", err, "未知扫描模式")
	}
}

// TestPlantedCredentialIsBlockedAndRedacted 是负向反证测试：
// 用仓库真实配置扫描临时目录中的合成陷阱凭据，必须被拦截且原始明文不得出现在输出中。
func TestPlantedCredentialIsBlockedAndRedacted(t *testing.T) {
	gitleaksBin, err := resolveGitleaksBin("", os.Getenv, exec.LookPath)
	if err != nil {
		t.Fatalf("负向反证测试需要可用的 gitleaks：%v", err)
	}
	root, err := resolveRepositoryRoot(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("定位仓库根目录失败：%v", err)
	}
	credential := syntheticCredential()
	scanDir := t.TempDir()
	plantedPath := filepath.Join(scanDir, "planted-credential.txt")
	writeTempFile(t, plantedPath, "token = \""+credential+"\"\n")
	steps, err := buildScanSteps(modeDir, filepath.Join(root, ".gitleaks.toml"), scanDir)
	if err != nil {
		t.Fatalf("buildScanSteps() error = %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("dir 模式步骤数 = %d，期望 1", len(steps))
	}
	var output bytes.Buffer
	scanErr := runStep(context.Background(), gitleaksBin, steps[0], &output, &output)
	if scanErr == nil {
		t.Fatalf("合成陷阱凭据未被拦截，gitleaks 输出：%s", output.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(scanErr, &exitErr) {
		t.Fatalf("gitleaks 未以退出码失败：%v（输出：%s）", scanErr, output.String())
	}
	if exitErr.ExitCode() == 0 {
		t.Fatalf("gitleaks 退出码 = 0，期望非零（输出：%s）", output.String())
	}
	if !strings.Contains(output.String(), "leaks found") {
		t.Fatalf("gitleaks 输出缺少命中汇总，无法确认拦截来自密钥发现：%s", output.String())
	}
	if strings.Contains(output.String(), credential) {
		t.Fatal("gitleaks 输出包含完整原始陷阱凭据，--redact 脱敏未生效")
	}
}

// syntheticCredential 在运行期分段拼接合成陷阱凭据，避免测试源码自身出现可被扫描规则命中的连续明文。
func syntheticCredential() string {
	return strings.Join([]string{"gh", "p", "_", "aB3dE5gH7jK9mN1pQ3", "sT5vX7zA9cE1gI3kM5"}, "")
}

// writeTempFile 写入测试临时文件，失败时终止当前子测试。
func writeTempFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入临时文件 %s 失败：%v", path, err)
	}
}
