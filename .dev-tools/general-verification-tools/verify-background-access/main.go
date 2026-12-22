// Command verify-background-access 编译当前源码的 eucli-box，
// 并通过仓内自隔离会话执行后台运行与长期访问设置验证。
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

const (
	defaultKey     = "background-access-fixed-key"
	modeDefault    = "default"
	modeExperience = "experience"
)

type options struct {
	root string
	key  string
	mode string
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

	boxExe, cleanup, err := localinst.BuildTempBox(opts.root, "verify-background-access")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()

	return localinst.Run(context.Background(), localinst.RunOptions{
		RepoRoot:   opts.root,
		Name:       "verify-background-access",
		BoxExe:     boxExe,
		Key:        opts.key,
		ExtraPorts: []string{"long_term"},
		ExtraEnv:   []string{"EUCLI_BACKGROUND_ACCESS_KEY=" + opts.key},
		Command:    managedCommand(opts.root, opts.testPattern()),
	})
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet("verify-background-access", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	keyValue := flags.String("key", defaultKey, "传给实例的测试访问钥匙")
	modeValue := flags.String("mode", modeDefault, "验证阶段：default 或 experience")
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
	if mode != modeDefault && mode != modeExperience {
		return options{}, fmt.Errorf("验证阶段必须是 %s 或 %s，实际为 %q", modeDefault, modeExperience, *modeValue)
	}
	return options{root: root, key: key, mode: mode}, nil
}

func (o options) testPattern() string {
	if o.mode == modeExperience {
		return "^TestBackgroundAccessExperience$"
	}
	return "^TestBackgroundAccess$"
}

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
