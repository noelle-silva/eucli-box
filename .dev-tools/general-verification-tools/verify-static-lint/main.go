// Command verify-static-lint 是语言内置静态检查原子：
// 依次校验主仓 Go 包、.dev-tools 模块 Go 包，以及命令安全分析器 Rust 子工程
// （cargo clippy --all-targets -- -D warnings）。
package main

import (
	"context"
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
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	steps := []checkStep{
		{
			name:    "主仓 go vet ./...",
			dir:     root,
			command: "go",
			args:    []string{"vet", "./..."},
		},
		{
			name:    ".dev-tools go vet ./...",
			dir:     root,
			command: "go",
			args:    []string{"-C", ".dev-tools", "vet", "./..."},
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
