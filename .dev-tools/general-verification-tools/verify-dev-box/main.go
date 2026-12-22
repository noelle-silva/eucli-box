// Command verify-dev-box 编译当前源码的 eucli-box，并通过仓内自隔离会话执行开发态验收。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/common/localinst"
)

const defaultKey = "devbox-verify-key"

type options struct {
	root string
	key  string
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

	boxExe, cleanup, err := localinst.BuildTempBox(opts.root, "verify-dev-box")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return localinst.Run(context.Background(), localinst.RunOptions{
		RepoRoot: opts.root,
		Name:     "verify-dev-box",
		BoxExe:   boxExe,
		Key:      opts.key,
		ExtraEnv: []string{"EUCLI_DEV_BOX_KEY=" + opts.key},
		Command:  managedCommand(opts.root),
	})
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-dev-box", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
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
	return options{root: root, key: key}, nil
}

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
