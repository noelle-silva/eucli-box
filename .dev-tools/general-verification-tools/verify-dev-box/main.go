// Command verify-dev-box 编译当前源码的 eucli-box，并交由 eucli-inst run 全权托管执行开发态验收。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const defaultKey = "devbox-verify-key"

type options struct {
	root    string
	instBin string
	key     string
	json    bool
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	opts, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	stagingParent := filepath.Join(opts.root, ".dev-workspace", ".dev-runtime", "eucli-inst-bin")
	if err := os.MkdirAll(stagingParent, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "创建临时构建目录失败：%v\n", err)
		return 1
	}
	tempBinDir, err := os.MkdirTemp(stagingParent, "verify-dev-box-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "创建临时构建目录失败：%v\n", err)
		return 1
	}
	defer os.RemoveAll(tempBinDir)

	boxExe := filepath.Join(tempBinDir, "eucli-box.exe")
	if err := buildBox(opts.root, boxExe); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return runManaged(opts, boxExe)
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-dev-box", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	instBinValue := flags.String("inst-bin", "", "eucli-inst 可执行文件路径（缺省依次读取 EUCLI_INST_BIN 与 PATH）")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
	jsonValue := flags.Bool("json", false, "向 eucli-inst run 透传 --json")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}

	root, err := filepath.Abs(strings.TrimSpace(*rootValue))
	if err != nil {
		return options{}, fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	for _, relative := range []string{"go.mod", filepath.Join("launch", "eucli-inst.toml")} {
		info, statErr := os.Stat(filepath.Join(root, relative))
		if statErr != nil || info.IsDir() {
			return options{}, fmt.Errorf("仓库根目录 %s 缺少 %s", root, filepath.ToSlash(relative))
		}
	}

	instBin, err := resolveInstBin(strings.TrimSpace(*instBinValue))
	if err != nil {
		return options{}, err
	}
	key := strings.TrimSpace(*keyValue)
	if key == "" {
		return options{}, fmt.Errorf("访问钥匙不能为空")
	}
	return options{root: root, instBin: instBin, key: key, json: *jsonValue}, nil
}

// resolveInstBin 按 -inst-bin、EUCLI_INST_BIN、PATH 的优先级定位 eucli-inst，不内置任何本机绝对路径。
func resolveInstBin(explicit string) (string, error) {
	candidate := strings.TrimSpace(explicit)
	if candidate == "" {
		candidate = strings.TrimSpace(os.Getenv("EUCLI_INST_BIN"))
	}
	if candidate != "" {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			return "", fmt.Errorf("解析 eucli-inst 路径失败：%w", err)
		}
		info, err := os.Stat(absolute)
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("eucli-inst 可执行文件 %s 不存在", absolute)
		}
		return absolute, nil
	}
	if path, err := exec.LookPath("eucli-inst"); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("未找到 eucli-inst，请将 eucli-inst 加入 PATH，或通过 -inst-bin / EUCLI_INST_BIN 指定可执行文件路径")
}

func buildBox(root string, boxExe string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-o", boxExe, "./cmd/eucli-box")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("编译 eucli-box 失败：%w", err)
	}
	return nil
}

// runManaged 原样透传 eucli-inst run 的退出码，绝不吞并成固定值。
func runManaged(opts options, boxExe string) int {
	cmd := exec.Command(opts.instBin, buildRunArgs(opts, boxExe)...)
	cmd.Dir = opts.root
	cmd.Env = append(os.Environ(), "EUCLI_DEV_BOX_KEY="+opts.key)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
	}
	fmt.Fprintf(os.Stderr, "调用 eucli-inst run 失败：%v\n", err)
	return 1
}

func buildRunArgs(opts options, boxExe string) []string {
	args := make([]string, 0, 24)
	if opts.json {
		args = append(args, "--json")
	}
	args = append(args,
		"run",
		"--repo", opts.root,
		"--profile", "verify",
		"--var", "box_exe="+boxExe,
		"--var", "key="+opts.key,
		"--",
		"go", "-C", filepath.Join(opts.root, ".dev-tools"),
		"test",
		"-tags", "eucli_devbox",
		"-run", "^TestDevBox$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-dev-box/devboxverify",
	)
	return args
}
