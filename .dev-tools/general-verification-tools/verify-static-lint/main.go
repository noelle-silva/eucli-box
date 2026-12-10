// Command verify-static-lint 是静态检查原子：
// 主仓与 .dev-tools 模块经 golangci-lint 检查，命令安全分析器 Rust 子工程经 cargo clippy 检查。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// checkStep 是一条按顺序执行的静态检查命令。
type checkStep struct {
	name    string
	dir     string
	command string
	args    []string
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-static-lint", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	binFlag := flags.String("golangci-lint-bin", "", "golangci-lint 可执行文件；留空时依次回退到 GOLANGCI_LINT_BIN 环境变量与 PATH 查找")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	lintBin, err := resolveGolangciLint(*binFlag, os.Getenv, exec.LookPath)
	if err != nil {
		return err
	}
	configPath := filepath.Join(root, ".golangci.yml")
	steps := []checkStep{
		{
			name:    "golangci-lint 配置校验",
			dir:     root,
			command: lintBin,
			args:    []string{"config", "verify", "--config", configPath},
		},
		{
			name:    "主仓 golangci-lint run ./...",
			dir:     root,
			command: lintBin,
			args:    []string{"run", "--config", configPath, "./..."},
		},
		{
			name:    ".dev-tools golangci-lint run ./...",
			dir:     filepath.Join(root, ".dev-tools"),
			command: lintBin,
			args:    []string{"run", "--config", configPath, "./..."},
		},
		{
			name:    "命令安全分析器 cargo clippy --all-targets -- -D warnings",
			dir:     filepath.Join(root, "tools", "shell_command", "analyzer"),
			command: "cargo",
			args:    []string{"clippy", "--all-targets", "--", "-D", "warnings"},
		},
	}
	for _, step := range steps {
		if err := runStep(ctx, step); err != nil {
			return err
		}
	}
	fmt.Println("静态检查全部通过")
	return nil
}

// resolveRepositoryRoot 规范化仓库根目录并确认其中存在 go.mod。
func resolveRepositoryRoot(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("仓库根目录不能为空")
	}
	root, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	info, err := os.Stat(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("仓库根目录 %s 缺少 go.mod：%w", root, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("仓库根目录 %s 的 go.mod 必须是文件", root)
	}
	return root, nil
}

// resolveGolangciLint 按「命令行参数 > 环境变量 GOLANGCI_LINT_BIN > PATH 查找」的顺序确定 golangci-lint 可执行文件。
func resolveGolangciLint(flagValue string, getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if trimmed := strings.TrimSpace(flagValue); trimmed != "" {
		return trimmed, nil
	}
	if trimmed := strings.TrimSpace(getenv("GOLANGCI_LINT_BIN")); trimmed != "" {
		return trimmed, nil
	}
	path, err := lookPath("golangci-lint")
	if err != nil {
		return "", errors.New("未找到 golangci-lint：请通过 -golangci-lint-bin 参数、GOLANGCI_LINT_BIN 环境变量或将其加入 PATH 提供")
	}
	return path, nil
}

// runStep 执行一条检查命令，输出原样透传，失败即中止。
func runStep(ctx context.Context, step checkStep) error {
	fmt.Printf("[静态检查] %s\n", step.name)
	cmd := exec.CommandContext(ctx, step.command, step.args...)
	cmd.Dir = step.dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s 失败：%w", step.name, err)
	}
	return nil
}
