package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"devtools/general-verification-tools/verify-tool-import-boundary/toolimportboundaryverify"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 解析入口参数。本工具是只读静态扫描原子，-root 缺省为当前目录；
// 旧外壳传入的 -run-root 与 -mode 仅为兼容而接受，不再参与运行。
func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-tool-import-boundary", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	flags.String("run-root", "", "兼容旧入口的隔离运行目录，已忽略")
	flags.String("mode", "", "兼容旧入口的验证模式，已忽略")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root := strings.TrimSpace(*rootValue)
	if root == "" {
		return fmt.Errorf("仓库根目录不能为空")
	}
	return verify.Run(ctx, root)
}
