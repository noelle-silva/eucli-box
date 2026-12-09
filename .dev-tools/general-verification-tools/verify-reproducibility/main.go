// Command verify-reproducibility 是构建可复现性测试原子：
// 同一份源码重复构建应产出完全一致的发布产物与工具本体。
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

// 两组可复现性测试的实际函数名，按名精确执行，避免整包通跑。
const (
	releaseArtifactRunFilter = "^TestBuildProducesSameArtifactFromSameSource$"
	toolpackRunFilter        = "^(TestRunWithBuildTimeProducesReproducibleToolBody|TestResolveBuildTimeRejectsInvalidValue)$"
)

// testStep 是一组按顺序执行的测试命令。
type testStep struct {
	name string
	args []string
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-reproducibility", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	devToolsDir := filepath.Join(root, ".dev-tools")
	steps := []testStep{
		{
			name: "发布产物构建可复现性",
			args: []string{"go", "-C", devToolsDir, "test", "-count=1", "-v", "-run", releaseArtifactRunFilter, "./common/releaseartifact"},
		},
		{
			name: "工具本体构建可复现性",
			args: []string{"go", "-C", devToolsDir, "test", "-count=1", "-v", "-run", toolpackRunFilter, "./eucli-toolpack"},
		},
	}
	for _, step := range steps {
		if err := runStep(ctx, root, step); err != nil {
			return err
		}
	}
	fmt.Println("构建可复现性测试全部通过")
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

// runStep 执行一组测试命令，输出与退出码原样透传，失败即中止。
func runStep(ctx context.Context, dir string, step testStep) error {
	fmt.Printf("[可复现性] %s\n", step.name)
	cmd := exec.CommandContext(ctx, step.args[0], step.args[1:]...)
	cmd.Dir = dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s 失败：%w", step.name, err)
	}
	return nil
}
