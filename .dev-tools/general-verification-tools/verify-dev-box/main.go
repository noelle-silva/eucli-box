// Command verify-dev-box 编译当前源码的 eucli-box，并交由 eucli-inst run 全权托管执行开发态验收。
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

	boxExe, cleanup, err := instclient.BuildTempBox(opts.root, "verify-dev-box")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return instclient.Run(instclient.RunOptions{
		InstBin:  opts.instBin,
		RepoRoot: opts.root,
		Profile:  "verify",
		Vars:     map[string]string{"box_exe": boxExe, "key": opts.key},
		ExtraEnv: []string{"EUCLI_DEV_BOX_KEY=" + opts.key},
		JSON:     opts.json,
		Command:  managedCommand(opts.root),
	})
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
	return options{root: root, instBin: instBin, key: key, json: *jsonValue}, nil
}

// managedCommand 返回在托管实例内执行的开发态验收命令。
func managedCommand(root string) []string {
	return []string{
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_devbox",
		"-run", "^TestDevBox$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-dev-box/devboxverify",
	}
}
