package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type recordedCall struct {
	name string
	args []string
}

type fakeRunner struct {
	captures   map[string][]commandResult
	streamCode int
	ghMissing  bool
	calls      []recordedCall
}

func (f *fakeRunner) key(name string, args ...string) string {
	return name + " " + strings.Join(args, " ")
}

func (f *fakeRunner) Capture(_ context.Context, _ string, name string, args ...string) (commandResult, error) {
	f.calls = append(f.calls, recordedCall{name: name, args: append([]string(nil), args...)})
	k := f.key(name, args...)
	queue := f.captures[k]
	if len(queue) == 0 {
		return commandResult{ExitCode: 1, Stderr: "unexpected command: " + k}, nil
	}
	res := queue[0]
	if len(queue) > 1 {
		f.captures[k] = queue[1:]
	}
	return res, nil
}

func (f *fakeRunner) Stream(_ context.Context, _ string, stdout, _ io.Writer, name string, args ...string) (int, error) {
	f.calls = append(f.calls, recordedCall{name: name, args: append([]string(nil), args...)})
	_, _ = io.WriteString(stdout, "watching...\n")
	return f.streamCode, nil
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if f.ghMissing && name == "gh" {
		return "", errors.New("not found")
	}
	return "/usr/bin/" + name, nil
}

func newTestRouter(runner *fakeRunner, env map[string]string) (*ciRouter, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	return &ciRouter{
		root:   "/tmp/repo",
		stdout: &stdout,
		stderr: &stderr,
		runner: runner,
		getenv: func(k string) string { return env[k] },
		wait:   func(context.Context, time.Duration) error { return nil },
	}, &stdout, &stderr
}

func syncedGitCaptures(branch, sha string) map[string][]commandResult {
	return map[string][]commandResult{
		"git --no-optional-locks status --porcelain=v1 --untracked-files=all": {{Stdout: ""}},
		"git symbolic-ref --short -q HEAD":                                    {{Stdout: branch + "\n"}},
		"git rev-parse HEAD":                                                  {{Stdout: sha + "\n"}},
		"git ls-remote --heads origin refs/heads/" + branch:                   {{Stdout: sha + "\trefs/heads/" + branch + "\n"}},
	}
}

func TestAntiRecursionInGitHubActions(t *testing.T) {
	r, _, stderr := newTestRouter(&fakeRunner{}, map[string]string{"GITHUB_ACTIONS": "true"})
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "verify-all-local") {
		t.Fatalf("stderr = %q, want hint for verify-all-local", stderr.String())
	}
}

func TestBlocksDirtyWorkingTree(t *testing.T) {
	runner := &fakeRunner{captures: map[string][]commandResult{
		"git --no-optional-locks status --porcelain=v1 --untracked-files=all": {{Stdout: " M server/main.go\n"}},
	}}
	r, _, stderr := newTestRouter(runner, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "未提交改动") || !strings.Contains(stderr.String(), "verify-all-local") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestBlocksUnpushedBranch(t *testing.T) {
	runner := &fakeRunner{captures: map[string][]commandResult{
		"git --no-optional-locks status --porcelain=v1 --untracked-files=all": {{Stdout: ""}},
		"git symbolic-ref --short -q HEAD":                                    {{Stdout: "feat/demo\n"}},
		"git rev-parse HEAD":                                                  {{Stdout: "1111111222222233333334444444555555566666\n"}},
		"git ls-remote --heads origin refs/heads/feat/demo":                   {{Stdout: ""}},
	}}
	r, _, stderr := newTestRouter(runner, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-instances", LocalAction: "verify-instances-local"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "git push -u origin feat/demo") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestBlocksAheadLocalCommit(t *testing.T) {
	runner := &fakeRunner{captures: map[string][]commandResult{
		"git --no-optional-locks status --porcelain=v1 --untracked-files=all": {{Stdout: ""}},
		"git symbolic-ref --short -q HEAD":                                    {{Stdout: "feat/demo\n"}},
		"git rev-parse HEAD":                                                  {{Stdout: "aaaaaaa222222233333334444444555555566666\n"}},
		"git ls-remote --heads origin refs/heads/feat/demo":                   {{Stdout: "bbbbbbb222222233333334444444555555566666\trefs/heads/feat/demo\n"}},
	}}
	r, _, stderr := newTestRouter(runner, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "不一致") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestReusesCompletedSuccessRun(t *testing.T) {
	sha := "abcdef1234567890abcdef1234567890abcdef12"
	caps := syncedGitCaptures("feat/demo", sha)
	caps["gh run list --workflow ci.yml --branch feat/demo --limit 10 --json databaseId,headSha,status,conclusion,url,event"] = []commandResult{
		{Stdout: `[{"databaseId":999,"headSha":"` + sha + `","status":"completed","conclusion":"success","url":"https://example.test/runs/999","event":"push"}]`},
	}
	caps["gh run view 999"] = []commandResult{{Stdout: "✓ Verify (ubuntu-latest)\n✓ Verify (windows-latest)\n"}}
	r, stdout, _ := newTestRouter(&fakeRunner{captures: caps}, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local", Workflow: "ci.yml", IntervalSec: 30})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "云端 CI 已通过") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
}

func TestReportsCompletedFailureWithLogs(t *testing.T) {
	sha := "abcdef1234567890abcdef1234567890abcdef12"
	caps := syncedGitCaptures("feat/demo", sha)
	caps["gh run list --workflow ci.yml --branch feat/demo --limit 10 --json databaseId,headSha,status,conclusion,url,event"] = []commandResult{
		{Stdout: `[{"databaseId":888,"headSha":"` + sha + `","status":"completed","conclusion":"failure","url":"https://example.test/runs/888","event":"push"}]`},
	}
	caps["gh run view 888"] = []commandResult{{Stdout: "X Verify (windows-latest)\n"}}
	caps["gh run view 888 --log-failed"] = []commandResult{{Stdout: "FAIL TestBrokenThing\n"}}
	r, _, stderr := newTestRouter(&fakeRunner{captures: caps}, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local", Workflow: "ci.yml", IntervalSec: 30})
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "FAIL TestBrokenThing") {
		t.Fatalf("expected failed log tail in stderr, got %q", stderr.String())
	}
}

func TestWatchesInProgressRunWith30sInterval(t *testing.T) {
	sha := "abcdef1234567890abcdef1234567890abcdef12"
	caps := syncedGitCaptures("feat/demo", sha)
	caps["gh run list --workflow ci.yml --branch feat/demo --limit 10 --json databaseId,headSha,status,conclusion,url,event"] = []commandResult{
		{Stdout: `[{"databaseId":777,"headSha":"` + sha + `","status":"in_progress","conclusion":"","url":"https://example.test/runs/777","event":"push"}]`},
	}
	runner := &fakeRunner{captures: caps, streamCode: 0}
	r, stdout, _ := newTestRouter(runner, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local", Workflow: "ci.yml", IntervalSec: 30})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "已接管云端 CI Run #777") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	last := runner.calls[len(runner.calls)-1]
	want := "gh run watch 777 --interval 30 --exit-status"
	if got := runner.key(last.name, last.args...); got != want {
		t.Fatalf("last call = %q, want %q", got, want)
	}
}

func TestDispatchesWhenNoRunExistsAndWatches(t *testing.T) {
	sha := "abcdef1234567890abcdef1234567890abcdef12"
	caps := syncedGitCaptures("topic/custom", sha)
	listKey := "gh run list --workflow ci.yml --branch topic/custom --limit 10 --json databaseId,headSha,status,conclusion,url,event"
	caps[listKey] = []commandResult{
		{Stdout: `[]`},
		{Stdout: `[]`},
		{Stdout: `[{"databaseId":555,"headSha":"` + sha + `","status":"queued","conclusion":"","url":"https://example.test/runs/555","event":"workflow_dispatch"}]`},
	}
	caps["gh workflow run ci.yml --ref topic/custom"] = []commandResult{{Stdout: ""}}
	runner := &fakeRunner{captures: caps, streamCode: 0}
	r, stdout, _ := newTestRouter(runner, nil)
	code := r.Run(context.Background(), routeOptions{Action: "verify-all", LocalAction: "verify-all-local", Workflow: "ci.yml", IntervalSec: 30})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "正在手动触发 ci.yml") || !strings.Contains(stdout.String(), "Run #555") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
}
