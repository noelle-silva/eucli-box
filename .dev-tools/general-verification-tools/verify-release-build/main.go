// Command verify-release-build 是正式成品制作验证原子：
// 独立触发，全量制作并验收仓库内全部正式发布物。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/common/releaseverify"
)

// 正式成品验证底座内部登记的工具运行区名称。
const verificationToolName = "verify-release-build"

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 解析入口参数后执行正式成品制作验证。
func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-release-build", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	runRootValue := flags.String("run-root", "", "隔离验证运行目录（缺省自动创建临时目录并在退出时清理）")
	modeValue := flags.String("mode", "", "验证模式")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	mode := strings.TrimSpace(*modeValue)
	if mode != "" && mode != "full" {
		return fmt.Errorf("正式成品制作验证模式只接受 full")
	}
	runRoot := strings.TrimSpace(*runRootValue)
	if runRoot == "" {
		runRoot, err = createTemporaryRunRoot(root)
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(runRoot) }()
	}
	if err := releaseverify.VerifyReleaseBuild(ctx, root, runRoot); err != nil {
		return fmt.Errorf("正式成品制作验证失败：%w", err)
	}
	fmt.Println("正式成品制作验证全部通过")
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

// createTemporaryRunRoot 在正式成品验证底座的工具运行区下创建本次专属临时运行目录。
func createTemporaryRunRoot(repositoryRoot string) (string, error) {
	parent := filepath.Join(repositoryRoot, ".dev-workspace", ".dev-tools-runtime", verificationToolName)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("创建临时验证目录失败：%w", err)
	}
	runRoot, err := os.MkdirTemp(parent, "run-*")
	if err != nil {
		return "", fmt.Errorf("创建临时验证目录失败：%w", err)
	}
	return runRoot, nil
}
