package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"devtools/common/localinst"
	"devtools/eucli-testdata/engine"
	_ "devtools/eucli-testdata/presets"
	_ "devtools/eucli-testdata/topics/base"
	_ "devtools/eucli-testdata/topics/bulksessions"
	_ "devtools/eucli-testdata/topics/catalog"
	_ "devtools/eucli-testdata/topics/custominject"
	_ "devtools/eucli-testdata/topics/legacymigration"
	_ "devtools/eucli-testdata/topics/prompts"
	_ "devtools/eucli-testdata/topics/richrender"
)

const (
	defaultPreviewSeed  int64 = 20261211
	authCheckTimeout          = 10 * time.Second
	shutdownGracePeriod       = 10 * time.Second
	randomKeyBytes            = 32
)

type previewWorkspace struct {
	Root        string
	Data        string
	Home        string
	Logs        string
	LogPath     string
	autoCreated bool
	keepData    bool
}

func (w previewWorkspace) shouldDeleteOnExit() bool {
	return w.autoCreated && !w.keepData
}

// runPreview 编排 dev-preview 完整生命周期：准备隔离环境 -> 构建/复用二进制 -> 灌数 -> 启动 -> 鉴权就绪检查 -> 输出状态 -> 等停机 -> 彻底清理。
func runPreview(ctx context.Context, opts Options, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	repoRoot, err := localinst.FindRepoRoot(opts.Root)
	if err != nil {
		return err
	}
	branch := detectGitBranch(repoRoot)

	workspace, err := prepareWorkspace(opts.DataDir, opts.KeepData)
	if err != nil {
		return err
	}
	defer cleanupWorkspace(workspace, stderr)

	boxExe, cleanupBuild, err := resolveBoxBinary(repoRoot, opts, stderr)
	if err != nil {
		return err
	}
	defer cleanupBuild()

	port, err := resolvePort(opts.Port)
	if err != nil {
		return err
	}
	instance, err := resolveInstance(opts.Instance)
	if err != nil {
		return err
	}

	accessKey, err := seedAndConfigureAccess(ctx, repoRoot, workspace.Data, port, opts.Preset, stderr)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(stderr, "[dev-preview] launching eucli-box (instance=%s, port=%d, preset=%s)\n", instance, port, opts.Preset)
	proc, err := startBox(ctx, boxStartConfig{
		BoxExe:   boxExe,
		RootDir:  workspace.Root,
		DataDir:  workspace.Data,
		HomeDir:  workspace.Home,
		LogPath:  workspace.LogPath,
		Instance: instance,
		Port:     port,
	})
	if err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
		defer cancel()
		if stopErr := proc.Stop(stopCtx); stopErr != nil {
			_, _ = fmt.Fprintf(stderr, "[dev-preview] stop eucli-box warning: %v\n", stopErr)
		}
	}()

	if err := verifyAuthenticatedReady(ctx, proc.Endpoint(), accessKey); err != nil {
		return fmt.Errorf("鉴权就绪门禁未通过：%w\n%s", err, proc.LogExcerpt())
	}

	status := ReadyStatus{
		App:       AppName,
		Branch:    branch,
		Instance:  instance,
		PID:       proc.PID(),
		DataDir:   workspace.Data,
		URL:       proc.Endpoint(),
		Port:      proc.Port(),
		AccessKey: accessKey,
		Preset:    opts.Preset,
	}
	if opts.ReadyFile != "" {
		if err := WriteReadyFileAtomic(opts.ReadyFile, status); err != nil {
			return err
		}
	}
	payload, err := MarshalStatusCompact(status)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, string(payload)); err != nil {
		return fmt.Errorf("写入 stdout 就绪状态失败：%w", err)
	}

	return waitForShutdown(ctx, proc, opts.StopOnStdinEOF, stdin, stderr)
}

func prepareWorkspace(explicitRoot string, keepData bool) (previewWorkspace, error) {
	var (
		rootDir     string
		autoCreated bool
		err         error
	)
	if explicitRoot == "" {
		rootDir, err = os.MkdirTemp("", "eucli-box-preview-*")
		if err != nil {
			return previewWorkspace{}, fmt.Errorf("创建临时预览目录失败：%w", err)
		}
		autoCreated = true
	} else {
		rootDir = explicitRoot
		if err := os.MkdirAll(rootDir, 0o755); err != nil {
			return previewWorkspace{}, fmt.Errorf("创建隔离根目录 %s 失败：%w", rootDir, err)
		}
	}

	ws := previewWorkspace{
		Root:        rootDir,
		Data:        filepath.Join(rootDir, "data"),
		Home:        filepath.Join(rootDir, "home"),
		Logs:        filepath.Join(rootDir, "logs"),
		LogPath:     filepath.Join(rootDir, "logs", "box.log"),
		autoCreated: autoCreated,
		keepData:    keepData,
	}
	for _, dir := range []string{ws.Data, ws.Home, ws.Logs} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			if autoCreated {
				_ = os.RemoveAll(rootDir)
			}
			return previewWorkspace{}, fmt.Errorf("创建隔离目录 %s 失败：%w", dir, err)
		}
	}
	return ws, nil
}

func cleanupWorkspace(ws previewWorkspace, stderr io.Writer) {
	if !ws.shouldDeleteOnExit() {
		return
	}
	if err := removeDirWithRetry(context.Background(), ws.Root); err != nil {
		_, _ = fmt.Fprintf(stderr, "[dev-preview] cleanup temp dir %s failed: %v\n", ws.Root, err)
	}
}

func resolveBoxBinary(repoRoot string, opts Options, stderr io.Writer) (string, func(), error) {
	if opts.Exe != "" {
		_, _ = fmt.Fprintf(stderr, "[dev-preview] using prebuilt eucli-box: %s\n", opts.Exe)
		return opts.Exe, func() {}, nil
	}
	_, _ = fmt.Fprintf(stderr, "[dev-preview] building eucli-box from %s...\n", repoRoot)
	boxExe, cleanup, err := localinst.BuildTempBox(repoRoot, "eucli-box-preview-bin")
	if err != nil {
		return "", nil, err
	}
	return boxExe, cleanup, nil
}

func resolvePort(requested int) (int, error) {
	if requested != 0 {
		return requested, nil
	}
	return localinst.ReservePort()
}

func resolveInstance(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("生成实例标识失败：%w", err)
	}
	return "preview-" + hex.EncodeToString(buf), nil
}

func seedAndConfigureAccess(
	ctx context.Context,
	repoRoot string,
	dataDir string,
	port int,
	preset string,
	stderr io.Writer,
) (string, error) {
	if preset == PresetNone {
		accessKey, err := generateRandomAccessKey()
		if err != nil {
			return "", err
		}
		if err := localinst.WriteServiceProfile(dataDir, port, accessKey); err != nil {
			return "", err
		}
		return accessKey, nil
	}

	_, _ = fmt.Fprintf(stderr, "[dev-preview] seeding preset %q into %s...\n", preset, dataDir)
	result, err := engine.Generate(ctx, engine.GenerateRequest{
		OutDir:   dataDir,
		RepoRoot: repoRoot,
		Seed:     defaultPreviewSeed,
		Preset:   preset,
		Mode:     engine.WriteModeFresh,
		Scale:    1,
	})
	if err != nil {
		return "", fmt.Errorf("灌入测试数据预设 %q 失败：%w", preset, err)
	}
	accessKey := strings.TrimSpace(result.AccessKey)
	if accessKey == "" {
		return "", errors.New("测试数据生成器未返回有效的 accessKey")
	}
	if err := localinst.WriteServiceProfile(dataDir, port, accessKey); err != nil {
		return "", err
	}
	return accessKey, nil
}

func generateRandomAccessKey() (string, error) {
	buf := make([]byte, randomKeyBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("生成随机访问钥匙失败：%w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func verifyAuthenticatedReady(ctx context.Context, endpoint string, accessKey string) error {
	checkCtx, cancel := context.WithTimeout(ctx, authCheckTimeout)
	defer cancel()

	targetURL := strings.TrimRight(endpoint, "/") + "/api/release"
	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return fmt.Errorf("构造就绪探活请求失败：%w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessKey)

	client := &http.Client{Timeout: authCheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 %s 失败：%w", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s 返回 HTTP %d：%s", targetURL, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func waitForShutdown(
	ctx context.Context,
	proc *boxProcess,
	stopOnStdinEOF bool,
	stdin io.Reader,
	stderr io.Writer,
) error {
	var stdinStop <-chan struct{}
	if stopOnStdinEOF && stdin != nil {
		stdinStop = watchStdinStop(stdin)
	}

	select {
	case <-ctx.Done():
		_, _ = fmt.Fprintln(stderr, "[dev-preview] received shutdown signal, stopping eucli-box...")
		return stopProcessCleanly(proc)
	case <-stdinStop:
		_, _ = fmt.Fprintln(stderr, "[dev-preview] received stdin stop/EOF, stopping eucli-box...")
		return stopProcessCleanly(proc)
	case <-proc.Done():
		if waitErr := proc.WaitErr(); waitErr != nil {
			return fmt.Errorf("eucli-box 意外退出：%w\n%s", waitErr, proc.LogExcerpt())
		}
		return errors.New("eucli-box 在收到停机指令前提前退出")
	}
}

func stopProcessCleanly(proc *boxProcess) error {
	stopCtx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
	defer cancel()
	return proc.Stop(stopCtx)
}

func watchStdinStop(stdin io.Reader) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == "stop" {
				return
			}
		}
	}()
	return ch
}

func detectGitBranch(repoRoot string) string {
	if branch := runGitQuery(repoRoot, "branch", "--show-current"); branch != "" {
		return branch
	}
	if sha := runGitQuery(repoRoot, "rev-parse", "--short", "HEAD"); sha != "" {
		return sha
	}
	return "unknown"
}

func runGitQuery(repoRoot string, args ...string) string {
	fullArgs := append([]string{"-C", repoRoot, "--no-optional-locks"}, args...)
	cmd := exec.Command("git", fullArgs...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(stdout.String())
}
