package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/general-verification-tools/verify-command-execution-limit-protection/commandexecutionlimitprotectionverify"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 解析入口参数：-root 缺省为当前目录；未传 -run-root 时在仓库的
// .dev-workspace/.dev-runtime/verify-command-limit/ 下创建本次专属临时目录，退出即清理。
func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-command-execution-limit-protection", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	runRootValue := flags.String("run-root", "", "隔离验证运行目录（缺省自动创建临时目录并在退出时清理）")
	modeValue := flags.String("mode", "", "验证模式")
	if err := flags.Parse(args); err != nil {
		return err
	}
	trimmedRoot := strings.TrimSpace(*rootValue)
	if trimmedRoot == "" {
		return fmt.Errorf("仓库根目录不能为空")
	}
	repositoryRoot, err := filepath.Abs(trimmedRoot)
	if err != nil {
		return fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	runRoot := strings.TrimSpace(*runRootValue)
	if runRoot == "" {
		runRoot, err = createTemporaryRunRoot(repositoryRoot)
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(runRoot) }()
	}
	return verify.Run(ctx, repositoryRoot, runRoot, *modeValue)
}

// createTemporaryRunRoot 在仓库内为本工具创建本次专属临时运行目录。
func createTemporaryRunRoot(repositoryRoot string) (string, error) {
	parent := filepath.Join(repositoryRoot, ".dev-workspace", ".dev-runtime", "verify-command-limit")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("创建临时验证目录失败：%w", err)
	}
	runRoot, err := os.MkdirTemp(parent, "run-*")
	if err != nil {
		return "", fmt.Errorf("创建临时验证目录失败：%w", err)
	}
	return runRoot, nil
}
