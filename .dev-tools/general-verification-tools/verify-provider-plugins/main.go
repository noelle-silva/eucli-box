// Command verify-provider-plugins 是跨平台（Windows / Linux）供应商插件全生命周期真机验收原子：
// 在隔离临时目录现场编译并打包确定性模拟供应商插件，拉起真实 eucli-box 实例，
// 完整验收插件导入安装、列表详情、双实例隔离认证、模型发现、双协议流式/非流式与运行时对话调度、
// 停用快速失败与恢复、删除实例数据清理以及停机零污染回收。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"devtools/common/localinst"
)

const toolName = "verify-provider-plugins"

type options struct {
	root string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout io.Writer, stderr io.Writer) int {
	opts, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if err := verify(context.Background(), opts, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet(toolName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rootValue := flags.String("root", ".", "仓库根目录")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("不接受位置参数")
	}
	root, err := localinst.FindRepoRoot(*rootValue)
	if err != nil {
		return options{}, err
	}
	return options{root: root}, nil
}
