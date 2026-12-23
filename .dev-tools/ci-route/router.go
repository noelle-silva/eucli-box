package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	initialQueueWait = 3 * time.Second
	dispatchPollStep = 5 * time.Second
	dispatchTimeout  = 45 * time.Second
	failedLogMaxLine = 80
)

type routeOptions struct {
	Action      string
	LocalAction string
	Workflow    string
	IntervalSec int
	ForceRerun  bool
}

type workflowRun struct {
	DatabaseID int64  `json:"databaseId"`
	HeadSHA    string `json:"headSha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
	Event      string `json:"event"`
}

type commandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type commandRunner interface {
	Capture(ctx context.Context, dir string, name string, args ...string) (commandResult, error)
	Stream(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) (int, error)
	LookPath(name string) (string, error)
}

type execRunner struct{}

func (execRunner) Capture(ctx context.Context, dir string, name string, args ...string) (commandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	res := commandResult{
		Stdout: outBuf.String(),
		Stderr: errBuf.String(),
	}
	if err == nil {
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	return res, err
}

func (execRunner) Stream(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) (int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, err
}

func (execRunner) LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

type ciRouter struct {
	root   string
	stdout io.Writer
	stderr io.Writer
	runner commandRunner
	getenv func(string) string
	wait   func(context.Context, time.Duration) error
}

func newRouter(root string, stdout, stderr io.Writer) *ciRouter {
	return &ciRouter{
		root:   root,
		stdout: stdout,
		stderr: stderr,
		runner: execRunner{},
		getenv: os.Getenv,
		wait:   waitContext,
	}
}

func waitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *ciRouter) Run(ctx context.Context, opts routeOptions) int {
	if opts.Action == "" {
		opts.Action = "verify-all"
	}
	if opts.LocalAction == "" {
		opts.LocalAction = opts.Action + "-local"
	}
	if opts.Workflow == "" {
		opts.Workflow = "ci.yml"
	}
	if opts.IntervalSec < 10 {
		opts.IntervalSec = 30
	}

	if r.isInsideCI() {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 拦截：检测到当前已处于云端 CI 环境（GITHUB_ACTIONS / CI），禁止在 CI 内部递归调用 %s。\n请改用本机动作 %s 或直接调用底层原子。\n",
			opts.Action, opts.LocalAction)
		return 2
	}

	branch, localSHA, code := r.verifyGitSynced(ctx, opts)
	if code != 0 {
		return code
	}

	if _, err := r.runner.LookPath("gh"); err != nil {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 未找到 GitHub CLI（gh），无法对接云端 CI。\n请安装并登录 gh，或离线改用本机兜底动作：%s\n",
			opts.LocalAction)
		return 2
	}

	_, _ = fmt.Fprintf(r.stdout, "[ci-route] 动作 %s 默认路由到云端 CI（分支=%s，提交=%s，工作流=%s）\n",
		opts.Action, branch, shortSHA(localSHA), opts.Workflow)

	run, found, err := r.findRunForSHA(ctx, opts.Workflow, branch, localSHA, 0)
	if err != nil {
		_, _ = fmt.Fprintf(r.stderr, "[ci-route] 查询云端 CI 记录失败：%v\n", err)
		return 1
	}
	if !found && !opts.ForceRerun {
		if waitErr := r.wait(ctx, initialQueueWait); waitErr != nil {
			_, _ = fmt.Fprintf(r.stderr, "[ci-route] 等待取消：%v\n", waitErr)
			return 1
		}
		run, found, err = r.findRunForSHA(ctx, opts.Workflow, branch, localSHA, 0)
		if err != nil {
			_, _ = fmt.Fprintf(r.stderr, "[ci-route] 复查云端 CI 记录失败：%v\n", err)
			return 1
		}
	}

	if found && run.Status == "completed" && !opts.ForceRerun {
		return r.reportCompleted(ctx, run)
	}

	if !found || opts.ForceRerun {
		excludeID := int64(0)
		if found {
			excludeID = run.DatabaseID
		}
		dispatched, dispErr := r.dispatchAndLocate(ctx, opts.Workflow, branch, localSHA, excludeID)
		if dispErr != nil {
			_, _ = fmt.Fprintf(r.stderr, "[ci-route] %v\n", dispErr)
			return 1
		}
		run = dispatched
	}

	return r.watchRun(ctx, run, opts.IntervalSec)
}

func (r *ciRouter) isInsideCI() bool {
	return strings.EqualFold(strings.TrimSpace(r.getenv("GITHUB_ACTIONS")), "true") ||
		strings.EqualFold(strings.TrimSpace(r.getenv("CI")), "true")
}

func (r *ciRouter) verifyGitSynced(ctx context.Context, opts routeOptions) (branch, localSHA string, exitCode int) {
	statusRes, err := r.runner.Capture(ctx, r.root, "git", "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil || statusRes.ExitCode != 0 {
		_, _ = fmt.Fprintf(r.stderr, "[ci-route] 读取 git status 失败：%v %s\n", err, strings.TrimSpace(statusRes.Stderr))
		return "", "", 2
	}
	if strings.TrimSpace(statusRes.Stdout) != "" {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 拦截：当前工作区存在未提交改动，云端 CI 无法验证本地草稿代码。\n"+
				"下一步（二选一）：\n"+
				"  1. 推荐走云端 CI：提交并推送分支（git add -A && git commit -m \"...\" && git push），再重新运行 %s\n"+
				"  2. 确需离线在本机运行：改用本机兜底动作 %s\n",
			opts.Action, opts.LocalAction)
		return "", "", 2
	}

	branchRes, err := r.runner.Capture(ctx, r.root, "git", "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || branchRes.ExitCode != 0 || strings.TrimSpace(branchRes.Stdout) == "" {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 拦截：当前处于游离 HEAD 状态，无法定位云端 CI 分支。\n请切到命名分支并推送，或离线改用 %s。\n",
			opts.LocalAction)
		return "", "", 2
	}
	branch = strings.TrimSpace(branchRes.Stdout)

	shaRes, err := r.runner.Capture(ctx, r.root, "git", "rev-parse", "HEAD")
	if err != nil || shaRes.ExitCode != 0 || strings.TrimSpace(shaRes.Stdout) == "" {
		_, _ = fmt.Fprintf(r.stderr, "[ci-route] 读取本地 HEAD 提交哈希失败：%v %s\n", err, strings.TrimSpace(shaRes.Stderr))
		return "", "", 2
	}
	localSHA = strings.TrimSpace(shaRes.Stdout)

	remoteRes, err := r.runner.Capture(ctx, r.root, "git", "ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil || remoteRes.ExitCode != 0 {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 无法查询远端 origin/%s（网络不可用或未配置 origin）：%v %s\n若需离线在本机验证，请改用 %s。\n",
			branch, err, strings.TrimSpace(remoteRes.Stderr), opts.LocalAction)
		return "", "", 2
	}
	remoteSHA := parseLsRemoteSHA(remoteRes.Stdout)
	if remoteSHA == "" {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 拦截：分支 %s 尚未推送到远端 origin。\n"+
				"请先执行：git push -u origin %s\n"+
				"推送完成后重新运行 %s 即可自动接管云端 CI；若确需离线本机运行，请改用 %s。\n",
			branch, branch, opts.Action, opts.LocalAction)
		return "", "", 2
	}
	if remoteSHA != localSHA {
		_, _ = fmt.Fprintf(r.stderr,
			"[ci-route] 拦截：本地 HEAD（%s）与远端 origin/%s（%s）不一致，存在未推送提交。\n"+
				"请先执行：git push origin %s\n"+
				"推送完成后重新运行 %s 即可自动接管云端 CI；若确需离线本机运行，请改用 %s。\n",
			shortSHA(localSHA), branch, shortSHA(remoteSHA), branch, opts.Action, opts.LocalAction)
		return "", "", 2
	}
	return branch, localSHA, 0
}

func parseLsRemoteSHA(out string) string {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 1 && len(fields[0]) >= 7 {
			return fields[0]
		}
	}
	return ""
}

func (r *ciRouter) findRunForSHA(ctx context.Context, workflow, branch, sha string, excludeID int64) (workflowRun, bool, error) {
	res, err := r.runner.Capture(ctx, r.root, "gh", "run", "list",
		"--workflow", workflow,
		"--branch", branch,
		"--limit", "10",
		"--json", "databaseId,headSha,status,conclusion,url,event",
	)
	if err != nil {
		return workflowRun{}, false, err
	}
	if res.ExitCode != 0 {
		return workflowRun{}, false, fmt.Errorf("gh run list 退出码 %d：%s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	var runs []workflowRun
	if err := json.Unmarshal([]byte(res.Stdout), &runs); err != nil {
		return workflowRun{}, false, fmt.Errorf("解析 gh run list 输出失败：%w", err)
	}
	for _, item := range runs {
		if item.HeadSHA == sha && item.DatabaseID != excludeID {
			return item, true, nil
		}
	}
	return workflowRun{}, false, nil
}

func (r *ciRouter) dispatchAndLocate(ctx context.Context, workflow, branch, sha string, excludeID int64) (workflowRun, error) {
	_, _ = fmt.Fprintf(r.stdout, "[ci-route] 未检测到当前提交的运行中 CI，正在手动触发 %s（分支 %s）...\n", workflow, branch)
	res, err := r.runner.Capture(ctx, r.root, "gh", "workflow", "run", workflow, "--ref", branch)
	if err != nil {
		return workflowRun{}, fmt.Errorf("触发 gh workflow run 失败：%w", err)
	}
	if res.ExitCode != 0 {
		return workflowRun{}, fmt.Errorf("gh workflow run 退出码 %d：%s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}

	deadline := time.Now().Add(dispatchTimeout)
	for {
		if waitErr := r.wait(ctx, dispatchPollStep); waitErr != nil {
			return workflowRun{}, fmt.Errorf("等待新 CI 记录入队被中断：%w", waitErr)
		}
		run, found, findErr := r.findRunForSHA(ctx, workflow, branch, sha, excludeID)
		if findErr != nil {
			return workflowRun{}, findErr
		}
		if found {
			return run, nil
		}
		if time.Now().After(deadline) {
			return workflowRun{}, fmt.Errorf("已触发 %s，但在 %s 内未查到提交 %s 的新 CI 记录，请稍后运行 ci-status 查看", workflow, dispatchTimeout, shortSHA(sha))
		}
	}
}

func (r *ciRouter) reportCompleted(ctx context.Context, run workflowRun) int {
	idStr := strconv.FormatInt(run.DatabaseID, 10)
	if viewRes, err := r.runner.Capture(ctx, r.root, "gh", "run", "view", idStr); err == nil && viewRes.ExitCode == 0 {
		_, _ = fmt.Fprint(r.stdout, viewRes.Stdout)
	}
	if run.Conclusion == "success" {
		_, _ = fmt.Fprintf(r.stdout, "[ci-route] 云端 CI 已通过！（Run #%d：%s）\n", run.DatabaseID, run.URL)
		return 0
	}
	_, _ = fmt.Fprintf(r.stderr, "[ci-route] 云端 CI 未通过（conclusion=%s，Run #%d：%s）\n", run.Conclusion, run.DatabaseID, run.URL)
	r.printFailedLogTail(ctx, idStr)
	return 1
}

func (r *ciRouter) watchRun(ctx context.Context, run workflowRun, intervalSec int) int {
	idStr := strconv.FormatInt(run.DatabaseID, 10)
	_, _ = fmt.Fprintf(r.stdout, "[ci-route] 已接管云端 CI Run #%d（每 %d 秒低频查询）：%s\n", run.DatabaseID, intervalSec, run.URL)
	code, err := r.runner.Stream(ctx, r.root, r.stdout, r.stderr,
		"gh", "run", "watch", idStr,
		"--interval", strconv.Itoa(intervalSec),
		"--exit-status",
	)
	if err != nil {
		_, _ = fmt.Fprintf(r.stderr, "[ci-route] 跟踪云端 CI 失败：%v\n", err)
		return 1
	}
	if code == 0 {
		_, _ = fmt.Fprintf(r.stdout, "[ci-route] 云端 CI 全部通过！（Run #%d：%s）\n", run.DatabaseID, run.URL)
		return 0
	}
	_, _ = fmt.Fprintf(r.stderr, "[ci-route] 云端 CI 失败（Run #%d：%s），以下为失败日志末尾：\n", run.DatabaseID, run.URL)
	r.printFailedLogTail(ctx, idStr)
	return code
}

func (r *ciRouter) printFailedLogTail(ctx context.Context, idStr string) {
	logRes, err := r.runner.Capture(ctx, r.root, "gh", "run", "view", idStr, "--log-failed")
	if err != nil || logRes.ExitCode != 0 {
		return
	}
	lines := strings.Split(strings.TrimRight(logRes.Stdout, "\n"), "\n")
	if len(lines) > failedLogMaxLine {
		lines = lines[len(lines)-failedLogMaxLine:]
	}
	_, _ = fmt.Fprintln(r.stderr, strings.Join(lines, "\n"))
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
