// Command verify-doc-check 是静态文档体检原子：
// 基于 eucli-doc-manager（edm）校验仓库文档结构、一跳直达硬门禁、边界纪律与 Git 依赖锚点。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// scanMode 是 edm 的扫描模式。
type scanMode string

const (
	modeAuto       scanMode = "auto"
	modeSource     scanMode = "source"
	modeManagement scanMode = "management"

	supportedModes = "auto、source 或 management"
)

// checkOptions 描述一次 edm 文档体检的参数集合。
type checkOptions struct {
	mode     scanMode
	strict   bool
	maxDepth int // <0 表示省略参数，沿用 edm 按模式内置默认值（source 默认 1，management 默认不限）
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-doc-check", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	binFlag := flags.String("edm-bin", "", "edm 可执行文件；留空时依次回退到 EDM_BIN 环境变量与 PATH 查找")
	modeValue := flags.String("mode", string(modeSource), "扫描模式："+supportedModes)
	maxDepthValue := flags.Int("max-depth", -1, "根 README.md 最大链接跳数；默认 -1 沿用 edm 内置规则（source=1，0=不限）")
	strictValue := flags.Bool("strict", true, "是否开启严格模式（将锚点漂移等告警视为失败）")
	if err := flags.Parse(args); err != nil {
		return err
	}
	mode, err := parseScanMode(*modeValue)
	if err != nil {
		return err
	}
	root, err := resolveRepositoryRoot(*rootValue)
	if err != nil {
		return err
	}
	edmBin, err := resolveEdmBin(*binFlag, os.Getenv, exec.LookPath)
	if err != nil {
		return err
	}
	cmdArgs, err := buildCheckArgs(checkOptions{
		mode:     mode,
		strict:   *strictValue,
		maxDepth: *maxDepthValue,
	}, root)
	if err != nil {
		return err
	}
	if err := runCheck(ctx, edmBin, root, cmdArgs, os.Stdout, os.Stderr); err != nil {
		return err
	}
	fmt.Printf("静态文档体检全部通过（模式 %s，strict=%t）\n", mode, *strictValue)
	return nil
}

// parseScanMode 校验并规范化扫描模式，未知模式显式报错。
func parseScanMode(value string) (scanMode, error) {
	mode := scanMode(strings.TrimSpace(value))
	switch mode {
	case modeAuto, modeSource, modeManagement:
		return mode, nil
	default:
		return "", fmt.Errorf("未知扫描模式 %q：只支持 %s", value, supportedModes)
	}
}

// resolveRepositoryRoot 规范化仓库根目录并确认其中存在 go.mod 与 README.md。
func resolveRepositoryRoot(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("仓库根目录不能为空")
	}
	root, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	for _, required := range []string{"go.mod", "README.md"} {
		info, err := os.Stat(filepath.Join(root, required))
		if err != nil {
			return "", fmt.Errorf("仓库根目录 %s 缺少 %s：%w", root, required, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("仓库根目录 %s 的 %s 必须是文件", root, required)
		}
	}
	return root, nil
}

// resolveEdmBin 按「命令行参数 > 环境变量 EDM_BIN > PATH 查找」的顺序确定 edm 可执行文件。
func resolveEdmBin(flagValue string, getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if trimmed := strings.TrimSpace(flagValue); trimmed != "" {
		return trimmed, nil
	}
	if trimmed := strings.TrimSpace(getenv("EDM_BIN")); trimmed != "" {
		return trimmed, nil
	}
	path, err := lookPath("edm")
	if err != nil {
		return "", errors.New("未找到 edm：请通过 -edm-bin 参数、EDM_BIN 环境变量或将其加入 PATH 提供")
	}
	return path, nil
}

// buildCheckArgs 组装 edm check 参数，非法跳数显式报错。
func buildCheckArgs(opts checkOptions, target string) ([]string, error) {
	if opts.maxDepth < -1 {
		return nil, fmt.Errorf("非法最大跳数 %d：必须 >= 0，或使用 -1 沿用默认规则", opts.maxDepth)
	}
	args := []string{"check", "--mode", string(opts.mode)}
	if opts.maxDepth >= 0 {
		args = append(args, "--max-depth", strconv.Itoa(opts.maxDepth))
	}
	if opts.strict {
		args = append(args, "--strict")
	}
	args = append(args, target)
	return args, nil
}

// runCheck 执行 edm check，输出原样透传，非零退出立即中止。
func runCheck(ctx context.Context, edmBin, workDir string, args []string, stdout, stderr io.Writer) error {
	if _, err := fmt.Fprintf(stdout, "[文档体检] 执行 %s %s\n", edmBin, strings.Join(args, " ")); err != nil {
		return fmt.Errorf("输出文档体检标题失败：%w", err)
	}
	cmd := exec.CommandContext(ctx, edmBin, args...)
	cmd.Dir = workDir
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("文档体检未通过：%w", err)
	}
	return nil
}
