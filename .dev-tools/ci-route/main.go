// Command ci-route 是重型验证动作的默认云端 CI 路由器：
// 在本机先核验工作区干净且当前分支已推送到远端 origin，再接管或触发 GitHub Actions CI
// 并以安全低频（默认 30s）等待结果返回；绝不擅自推送草稿代码，也不在 CI 内部递归套娃。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(runCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ci-route", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootFlag := fs.String("root", ".", "仓库根目录路径")
	actionFlag := fs.String("action", "verify-all", "触发的顶层动作名（用于提示信息）")
	localActionFlag := fs.String("local-action", "verify-all-local", "离线/本机兜底动作名（用于拦截提示）")
	workflowFlag := fs.String("workflow", "ci.yml", "GitHub Actions 工作流文件名")
	intervalFlag := fs.Int("interval", 30, "gh run watch 轮询间隔（秒，最小 10）")
	rerunFlag := fs.Bool("rerun", false, "即使当前 HEAD 已有已完成的 CI 记录，也强制重新触发一次 workflow_dispatch")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "[ci-route] 不接受位置参数")
		return 2
	}

	absRoot, err := filepath.Abs(strings.TrimSpace(*rootFlag))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[ci-route] 无法解析仓库根目录：%v\n", err)
		return 2
	}

	interval := *intervalFlag
	if interval < 10 {
		interval = 10
	}

	router := newRouter(absRoot, stdout, stderr)
	return router.Run(ctx, routeOptions{
		Action:      strings.TrimSpace(*actionFlag),
		LocalAction: strings.TrimSpace(*localActionFlag),
		Workflow:    strings.TrimSpace(*workflowFlag),
		IntervalSec: interval,
		ForceRerun:  *rerunFlag,
	})
}
