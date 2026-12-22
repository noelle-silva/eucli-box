// Command verify-api-relay 通过仓内自隔离会话拉起真实编译的 eucli-box，
// 以黑盒方式端到端验收 API 中转：真实 HTTP 管理接口配置、真实本地密钥加密持久化、
// 真实进程重启恢复、双协议双向转换、模型组故障兜底与运行中密钥停用断流。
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

type options struct {
	root string
}
