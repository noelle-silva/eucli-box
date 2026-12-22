// Command verify-isolation 是 eucli-box 的完整隔离自检器：
// 无需外部租约服务，直接编译当前源码业务端并验证同机双实例并发隔离、
// 数据目录独占锁冲突拒绝、命令行与环境变量优先级、零宿主机越界写入与停机清零。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"devtools/common/localinst"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("verify-isolation", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	rootValue := flags.String("root", ".", "仓库根目录")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("不接受位置参数")
	}
	root, err := localinst.FindRepoRoot(*rootValue)
	if err != nil {
		return err
	}
	v := &verifier{root: root}
	return v.Run(ctx)
}
