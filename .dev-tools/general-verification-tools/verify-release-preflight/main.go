// Command verify-release-preflight 是离线发布预检原子：
// 先校验发布版本与变更日志一致，再执行零联网的隔离发布预检。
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

	"devtools/common/releaseverify"
)

// verificationToolName 是离线预检复用的发布复核底座内部登记的工具运行区名称。
const verificationToolName = "verify-release-publish"

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 依次执行版本一致性检查与离线发布预检，任一步失败立即返回非零错误。
func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-release-preflight", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	runRootValue := flags.String("run-root", "", "隔离验证运行目录（缺省自动创建临时目录并在退出时清理）")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	if err := runVersionCheck(ctx, root); err != nil {
		return err
	}
	fmt.Println("[发布预检] 版本一致性检查通过")
	runRoot := strings.TrimSpace(*runRootValue)
	if runRoot == "" {
		runRoot, err = createTemporaryRunRoot(root)
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(runRoot) }()
	}
	if err := releaseverify.VerifyReleasePublish(ctx, root, runRoot, "preflight"); err != nil {
		return fmt.Errorf("离线发布预检失败：%w", err)
	}
	fmt.Println("离线发布预检全部通过")
	return nil
}

// runVersionCheck 校验发布版本号与变更日志一致。
func runVersionCheck(ctx context.Context, repositoryRoot string) error {
	command := exec.CommandContext(ctx, "go",
		"-C", filepath.Join(repositoryRoot, ".dev-tools"),
		"run", "./eucli-version", "-root", repositoryRoot, "-target", "eucli-box",
	)
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("版本一致性检查失败：%w", err)
	}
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

// createTemporaryRunRoot 在发布复核底座的工具运行区下创建本次专属临时运行目录。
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
