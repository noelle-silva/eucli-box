// Command verify-tool-plugin-update 编译当前源码的 eucli-box，并以 eucli-inst 托管实例承载工具插件更新验证。
//
// 工具与插件的首次安装、升级、活动阻塞、损坏拒装、中断切换恢复等场景全部在真实业务端
// 内执行；进程与隔离目录的生命周期由 eucli-inst 统一托管，本入口只负责编译、参数与
// 测试子进程的环境变量透传。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"devtools/common/instclient"
)

const (
	// boxBuildPrefix 是编译临时业务端时使用的专属目录前缀。
	boxBuildPrefix = "verify-tool-plugin-update"
	// defaultKey 是调用方未指定访问钥匙时的缺省值。
	defaultKey = "tool-plugin-update-key"
	// defaultMode 是调用方未指定模式时的缺省值。
	defaultMode = "default"
	// defaultTestPattern 是默认模式执行的验证用例。
	defaultTestPattern = "^TestToolPluginUpdate$"
	// experienceTestPattern 是体验模式执行的验证用例。
	experienceTestPattern = "^TestToolPluginUpdateExperience$"
	// verificationPackage 是验证用例所在的包路径。
	verificationPackage = "./general-verification-tools/verify-tool-plugin-update/toolpluginupdateverify"
)

// 测试子进程通过以下环境变量接收托管的业务端可执行文件与运行上下文。
const (
	envRepoRoot = "EUCLI_TOOL_PLUGIN_UPDATE_REPO"
	envBoxExe   = "EUCLI_TOOL_PLUGIN_UPDATE_BOX"
	envKey      = "EUCLI_TOOL_PLUGIN_UPDATE_KEY"
	envInstBin  = "EUCLI_INST_BIN"
)

// options 是本工具校验后的运行参数。
type options struct {
	root        string
	instBin     string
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

	boxExe, cleanup, err := instclient.BuildTempBox(opts.root, boxBuildPrefix)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return runVerificationTests(opts, boxExe)
}

// parseOptions 解析并校验入口参数：仓库根与 eucli-inst 都必须可定位，模式决定执行的用例。
func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-tool-plugin-update", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	instBinValue := flags.String("inst-bin", "", "eucli-inst 可执行文件路径（缺省依次读取 EUCLI_INST_BIN 与 PATH）")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
	modeValue := flags.String("mode", defaultMode, "验证模式（default 或 experience）")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}

	root, err := instclient.FindRepoRoot(*rootValue)
	if err != nil {
		return options{}, err
	}
	instBin, err := instclient.ResolveBin(*instBinValue)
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
	return options{root: root, instBin: instBin, key: key, mode: mode, testPattern: testPattern}, nil
}

// testPatternForMode 把模式映射为要执行的验证用例；未知模式快速失败。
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

// runVerificationTests 在托管实例之外执行验证子进程，透传标准输出、标准错误与精确退出码。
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

// verificationEnv 返回验证子进程需要的托管上下文环境变量。
func verificationEnv(opts options, boxExe string) []string {
	return []string{
		envInstBin + "=" + opts.instBin,
		envRepoRoot + "=" + opts.root,
		envBoxExe + "=" + boxExe,
		envKey + "=" + opts.key,
	}
}
