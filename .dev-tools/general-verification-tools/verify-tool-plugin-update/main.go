// Command verify-tool-plugin-update 编译当前源码的 eucli-box，并以仓内自隔离会话承载工具插件更新验证。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"devtools/common/localinst"
)

const (
	boxBuildPrefix        = "verify-tool-plugin-update"
	defaultKey            = "tool-plugin-update-key"
	defaultMode           = "default"
	defaultTestPattern    = "^TestToolPluginUpdate$"
	experienceTestPattern = "^TestToolPluginUpdateExperience$"
	verificationPackage   = "./general-verification-tools/verify-tool-plugin-update/toolpluginupdateverify"
)

const (
	envRepoRoot = "EUCLI_TOOL_PLUGIN_UPDATE_REPO"
	envBoxExe   = "EUCLI_TOOL_PLUGIN_UPDATE_BOX"
	envKey      = "EUCLI_TOOL_PLUGIN_UPDATE_KEY"
)

type options struct {
	root        string
	key         string
	mode        string
	testPattern string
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

	boxExe, cleanup, err := localinst.BuildTempBox(opts.root, boxBuildPrefix)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return runVerificationTests(opts, boxExe)
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-tool-plugin-update", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
	modeValue := flags.String("mode", defaultMode, "验证模式（default 或 experience）")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}

	root, err := localinst.FindRepoRoot(*rootValue)
	if err != nil {
		return options{}, err
	}
	key := strings.TrimSpace(*keyValue)
	if key == "" {
		return options{}, fmt.Errorf("访问钥匙不能为空")
	}
	mode := strings.TrimSpace(*modeValue)
	testPattern, err := testPatternForMode(mode)
	if err != nil {
		return options{}, err
	}
	return options{root: root, key: key, mode: mode, testPattern: testPattern}, nil
}

func testPatternForMode(mode string) (string, error) {
	switch mode {
	case "default":
		return defaultTestPattern, nil
	case "experience":
		return experienceTestPattern, nil
	default:
		return "", fmt.Errorf("工具插件更新模式必须是 default 或 experience，实际为 %q", mode)
	}
}

func runVerificationTests(opts options, boxExe string) int {
	cmd := exec.Command(
		"go",
		"-C", filepath.Join(opts.root, ".dev-tools"),
		"test",
		"-tags", "eucli_tool_plugin_update",
		"-run", opts.testPattern,
		"-count=1",
		"-v",
		verificationPackage,
	)
	cmd.Env = append(os.Environ(), verificationEnv(opts, boxExe)...)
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
	fmt.Fprintf(os.Stderr, "执行工具插件更新验证失败：%v\n", err)
	return 1
}

func verificationEnv(opts options, boxExe string) []string {
	return []string{
		envRepoRoot + "=" + opts.root,
		envBoxExe + "=" + boxExe,
		envKey + "=" + opts.key,
	}
}
