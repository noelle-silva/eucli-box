// Command verify-background-access 编译当前源码的 eucli-box，
// 并交由 eucli-inst run 全权托管执行后台运行与长期访问设置验证。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/common/instclient"
)

const (
	defaultKey     = "background-access-fixed-key"
	modeDefault    = "default"
	modeExperience = "experience"
)

type options struct {
	root    string
	instBin string
	key     string
	mode    string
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

	boxExe, cleanup, err := instclient.BuildTempBox(opts.root, "verify-background-access")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return instclient.Run(instclient.RunOptions{
		InstBin:  opts.instBin,
		RepoRoot: opts.root,
		Profile:  "background_access",
		Vars:     map[string]string{"box_exe": boxExe, "key": opts.key},
		ExtraEnv: []string{"EUCLI_BACKGROUND_ACCESS_KEY=" + opts.key},
		JSON:     opts.json,
		Command:  managedCommand(opts.root, opts.testPattern()),
	})
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-background-access", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	instBinValue := flags.String("inst-bin", "", "eucli-inst 可执行文件路径（缺省依次读取 EUCLI_INST_BIN 与 PATH）")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
	modeValue := flags.String("mode", modeDefault, "验证阶段：default 或 experience")
	jsonValue := flags.Bool("json", false, "向 eucli-inst run 透传 --json")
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
	if mode != modeDefault && mode != modeExperience {
		return options{}, fmt.Errorf("验证阶段必须是 %s 或 %s，实际为 %q", modeDefault, modeExperience, *modeValue)
	}
	return options{root: root, instBin: instBin, key: key, mode: mode, json: *jsonValue}, nil
}

// testPattern 返回当前阶段对应的 Go 单测匹配式。
func (o options) testPattern() string {
	if o.mode == modeExperience {
		return "^TestBackgroundAccessExperience$"
	}
	return "^TestBackgroundAccess$"
}

// managedCommand 返回在托管实例内执行的后台访问验收命令。
func managedCommand(root, pattern string) []string {
	return []string{
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_background_access",
		"-run", pattern,
		"-count=1",
		"-v",
		"./general-verification-tools/verify-background-access/backgroundaccessverify",
	}
}
