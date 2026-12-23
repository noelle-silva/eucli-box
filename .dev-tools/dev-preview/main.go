// Command dev-preview 是 eucli-box 的独立隔离预览启动工具：
// 负责创建隔离数据目录、自动编译与灌入测试数据、完成鉴权就绪探活并输出单行 JSON 状态，退出时优雅回收。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	opts, err := ParseOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		printUsage(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "参数错误："+err.Error())
		return 2
	}
	if err := runPreview(ctx, opts, stdin, stdout, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, err.Error())
		return 1
	}
	return 0
}
