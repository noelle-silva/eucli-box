package main

import (
	"errors"
	"strings"
	"testing"
)

func TestResolveGolangciLint(t *testing.T) {
	lookPathUnavailable := errors.New("PATH 中不存在 golangci-lint")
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
			flagValue: "C:/flag/golangci-lint.exe",
			envValue:  "C:/env/golangci-lint.exe",
			pathValue: "C:/path/golangci-lint.exe",
			want:      "C:/flag/golangci-lint.exe",
		},
		{
			name:      "参数为空时环境变量优先于 PATH",
			envValue:  "C:/env/golangci-lint.exe",
			pathValue: "C:/path/golangci-lint.exe",
			want:      "C:/env/golangci-lint.exe",
		},
		{
			name:         "参数与环境变量为空时取 PATH 结果",
			pathValue:    "C:/path/golangci-lint.exe",
			wantLookPath: true,
			want:         "C:/path/golangci-lint.exe",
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
			pathValue:    "C:/path/golangci-lint.exe",
			wantLookPath: true,
			want:         "C:/path/golangci-lint.exe",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key != "GOLANGCI_LINT_BIN" {
					t.Fatalf("getenv 键 = %q，期望 GOLANGCI_LINT_BIN", key)
				}
				return test.envValue
			}
			lookPathCalled := false
			lookPath := func(name string) (string, error) {
				lookPathCalled = true
				if name != "golangci-lint" {
					t.Fatalf("lookPath 名称 = %q，期望 golangci-lint", name)
				}
				return test.pathValue, test.pathErr
			}
			got, err := resolveGolangciLint(test.flagValue, getenv, lookPath)
			if lookPathCalled != test.wantLookPath {
				t.Fatalf("lookPath 调用 = %t，期望 %t", lookPathCalled, test.wantLookPath)
			}
			if test.wantErr {
				if err == nil {
					t.Fatal("resolveGolangciLint() error = nil，期望错误")
				}
				for _, fragment := range []string{"-golangci-lint-bin", "GOLANGCI_LINT_BIN"} {
					if !strings.Contains(err.Error(), fragment) {
						t.Fatalf("错误 %q 缺少片段 %q", err, fragment)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveGolangciLint() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("resolveGolangciLint() = %q，期望 %q", got, test.want)
			}
		})
	}
}
