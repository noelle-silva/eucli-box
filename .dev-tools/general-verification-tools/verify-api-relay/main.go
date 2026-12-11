// Command verify-api-relay 通过 eucli-inst 命名租约托管真实编译的 eucli-box.exe，
// 以黑盒方式端到端验收 API 中转：真实 HTTP 管理接口配置、真实 DPAPI 密钥持久化、
// 真实进程重启恢复、双协议双向转换、模型组故障兜底与运行中密钥停用断流。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"devtools/common/instclient"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 解析参数并执行完整验收；任何未通过项都以非零码退出。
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

// parseOptions 解析并校验仓库根与 eucli-inst 可执行文件。
func parseOptions(args []string) (options, error) {
	flags := flag.NewFlagSet(toolName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rootValue := flags.String("root", ".", "仓库根目录")
	instBinValue := flags.String("inst-bin", "", "eucli-inst 可执行文件路径（缺省依次读取 EUCLI_INST_BIN 与 PATH）")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("不接受位置参数")
	}
	root, err := instclient.FindRepoRoot(*rootValue)
	if err != nil {
		return options{}, err
	}
	instBin, err := instclient.ResolveBin(*instBinValue)
	if err != nil {
		return options{}, err
	}
	return options{root: root, instBin: instBin}, nil
}

// options 是本工具校验后的运行参数。
type options struct {
	root    string
	instBin string
}
