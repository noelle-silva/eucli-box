package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"devtools/common/localinst"
)

const (
	readyPollInterval   = 50 * time.Millisecond
	defaultReadyTimeout = 60 * time.Second
	defaultStopTimeout  = 5 * time.Second
	tcpDialTimeout      = 200 * time.Millisecond
)

type boxStartConfig struct {
	BoxExe       string
	RootDir      string
	DataDir      string
	HomeDir      string
	LogPath      string
	Instance     string
	Port         int
	ReadyTimeout time.Duration
}

type boxProcess struct {
	endpoint string
	port     int
	logPath  string

	cmd     *exec.Cmd
	logFile *os.File
	done    chan struct{}

	mu       sync.Mutex
	waitErr  error
	stopOnce sync.Once
	stopErr  error
}

// startBox 启动隔离 eucli-box 子进程并等待其输出 is ready 且端口开始监听。
func startBox(ctx context.Context, cfg boxStartConfig) (*boxProcess, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.LogPath), 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败：%w", err)
	}
	logFile, err := os.OpenFile(cfg.LogPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件 %s 失败：%w", cfg.LogPath, err)
	}

	args := []string{
		"-data-dir", cfg.DataDir,
		"-instance", cfg.Instance,
		"-port", strconv.Itoa(cfg.Port),
	}
	envAdditions := localinst.BuildIsolatedEnvAdditions(cfg.HomeDir, cfg.DataDir, "", nil)
	cmd := exec.Command(cfg.BoxExe, args...)
	cmd.Dir = cfg.RootDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = mergeEnv(os.Environ(), envAdditions)
	configureBoxCommand(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("启动 eucli-box 失败：%w", err)
	}

	proc := &boxProcess{
		port:    cfg.Port,
		logPath: cfg.LogPath,
		cmd:     cmd,
		logFile: logFile,
		done:    make(chan struct{}),
	}
	go func() {
		waitErr := cmd.Wait()
		proc.mu.Lock()
		proc.waitErr = waitErr
		proc.mu.Unlock()
		close(proc.done)
	}()

	timeout := cfg.ReadyTimeout
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	endpoint, err := waitForReadyLog(ctx, cfg.LogPath, proc.done, proc.WaitErr, timeout)
	if err != nil {
		_ = proc.Stop(context.Background())
		return nil, err
	}
	parsedPort, ok := parsePortFromEndpoint(endpoint)
	if !ok {
		_ = proc.Stop(context.Background())
		return nil, fmt.Errorf("无法从就绪地址 %q 解析端口", endpoint)
	}
	proc.endpoint = endpoint
	proc.port = parsedPort
	return proc, nil
}

func (p *boxProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *boxProcess) Endpoint() string {
	return p.endpoint
}

func (p *boxProcess) Port() int {
	return p.port
}

func (p *boxProcess) Done() <-chan struct{} {
	return p.done
}

func (p *boxProcess) WaitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

func (p *boxProcess) LogExcerpt() string {
	payload, err := os.ReadFile(p.logPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(payload))
}

// Stop 终止子进程树、关闭日志文件并等待监听端口释放；重复调用幂等。
func (p *boxProcess) Stop(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.stopOnce.Do(func() {
		terminateProcessTree(p.cmd, p.done)
		if p.logFile != nil {
			_ = p.logFile.Close()
			p.logFile = nil
		}
		if p.port > 0 {
			p.stopErr = localinst.WaitPortClosed(ctx, p.port, defaultStopTimeout)
		}
	})
	return p.stopErr
}

func waitForReadyLog(
	ctx context.Context,
	logPath string,
	done <-chan struct{},
	waitErrFn func() error,
	timeout time.Duration,
) (string, error) {
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-done:
			logBytes, _ := os.ReadFile(logPath)
			return "", fmt.Errorf("eucli-box 实例提前退出：%w\n%s", waitErrFn(), strings.TrimSpace(string(logBytes)))
		default:
		}

		if endpoint, ready := probeReadyFromLog(logPath); ready {
			return endpoint, nil
		}
		if time.Now().After(deadline) {
			logBytes, _ := os.ReadFile(logPath)
			return "", fmt.Errorf("等待 eucli-box 就绪超时（%s）：\n%s", timeout, strings.TrimSpace(string(logBytes)))
		}
		if err := waitTimer(ctx, readyPollInterval); err != nil {
			return "", err
		}
	}
}

func probeReadyFromLog(logPath string) (string, bool) {
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		return "", false
	}
	endpoint, ok := localinst.ParseReadyEndpoint(string(logBytes))
	if !ok {
		return "", false
	}
	port, valid := parsePortFromEndpoint(endpoint)
	if !valid || !portAcceptsTCP(port) {
		return "", false
	}
	return endpoint, true
}

func parsePortFromEndpoint(endpoint string) (int, bool) {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")
	_, portText, err := net.SplitHostPort(trimmed)
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func portAcceptsTCP(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, tcpDialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitTimer(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func mergeEnv(base []string, additions []string) []string {
	merged := make([]string, 0, len(base)+len(additions))
	for _, item := range base {
		name, _, ok := strings.Cut(item, "=")
		if ok && envListContains(additions, name) {
			continue
		}
		merged = append(merged, item)
	}
	return append(merged, additions...)
}

func envListContains(items []string, key string) bool {
	for _, item := range items {
		name, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(name, key) {
			return true
		}
	}
	return false
}

func removeDirWithRetry(ctx context.Context, dir string) error {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		err := os.RemoveAll(dir)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		lastErr = err
		if waitErr := waitTimer(ctx, 100*time.Millisecond); waitErr != nil {
			return lastErr
		}
	}
	return lastErr
}
