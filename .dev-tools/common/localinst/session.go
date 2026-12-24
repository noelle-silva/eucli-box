package localinst

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"devtools/common/toolkit"
	"eucli-box/pkg/datapaths"
)

const (
	defaultReadyTimeout = 60 * time.Second
	defaultStopTimeout  = 5 * time.Second
	readyPollInterval   = 50 * time.Millisecond
)

var readyEndpointPattern = regexp.MustCompile(`is ready\s*(?:—|--|-)\s*listening on (https?://\S+)`)

// SessionDirs 是隔离会话独占的目录集合。
type SessionDirs struct {
	Root string
	Data string
	Temp string
	Logs string
	Home string
}

// ProtectReport 是停机后的零污染与零越界核验结果。
type ProtectReport struct {
	Clean  bool
	Detail string
}

// SessionOptions 描述一次隔离会话的资源申请选项。
type SessionOptions struct {
	RepoRoot   string
	Name       string
	ExtraPorts []string
}

// UpOptions 描述在会话内启动 eucli-box 进程的运行参数。
type UpOptions struct {
	BoxExe       string
	Key          string
	ReleaseBase  string
	ExtraEnv     []string
	ReadyTimeout time.Duration
}

// RunOptions 描述「申请 -> 启动 -> 执行测试命令 -> 停机 -> 释放」的一站式调用。
type RunOptions struct {
	RepoRoot   string
	Name       string
	BoxExe     string
	Key        string
	ExtraPorts []string
	ExtraEnv   []string
	Command    []string
}

// Session 管理一次具名隔离实例的目录、端口与进程生命周期，支持同目录多次 Up/Down 重启验证。
type Session struct {
	Name     string
	RepoRoot string
	Ports    map[string]int
	Dirs     SessionDirs

	dataBefore string
	gitBefore  string

	mu       sync.Mutex
	running  bool
	cmd      *exec.Cmd
	logFile  *os.File
	logPath  string
	done     chan struct{}
	waitErr  error
	released bool
}

// Acquire 建立隔离临时目录、预分配空闲端口并采样仓库零污染基线。
func Acquire(opts SessionOptions) (*Session, error) {
	repoRoot, err := FindRepoRoot(opts.RepoRoot)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = fmt.Sprintf("box-%d", time.Now().UnixNano())
	}
	rootDir, err := os.MkdirTemp("", "eucli-box-inst-"+sanitizeName(name)+"-*")
	if err != nil {
		return nil, fmt.Errorf("创建隔离会话目录失败：%w", err)
	}
	dirs := SessionDirs{
		Root: rootDir,
		Data: filepath.Join(rootDir, "data"),
		Temp: filepath.Join(rootDir, "temp"),
		Logs: filepath.Join(rootDir, "logs"),
		Home: filepath.Join(rootDir, "home"),
	}
	for _, dir := range []string{dirs.Data, dirs.Temp, dirs.Logs, dirs.Home} {
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			_ = os.RemoveAll(rootDir)
			return nil, fmt.Errorf("创建隔离目录 %s 失败：%w", dir, mkErr)
		}
	}

	ports, err := allocatePorts(opts.ExtraPorts)
	if err != nil {
		_ = os.RemoveAll(rootDir)
		return nil, err
	}
	dataBefore, err := toolkit.DirectorySnapshot(filepath.Join(repoRoot, "data"))
	if err != nil {
		_ = os.RemoveAll(rootDir)
		return nil, fmt.Errorf("采样仓库 data 目录失败：%w", err)
	}
	gitBefore, err := CaptureGitStatus(repoRoot)
	if err != nil {
		_ = os.RemoveAll(rootDir)
		return nil, err
	}

	return &Session{
		Name:       name,
		RepoRoot:   repoRoot,
		Ports:      ports,
		Dirs:       dirs,
		dataBefore: dataBefore,
		gitBefore:  gitBefore,
		logPath:    filepath.Join(dirs.Logs, "box.log"),
	}, nil
}

func allocatePorts(extra []string) (map[string]int, error) {
	ports := make(map[string]int, 1+len(extra))
	apiPort, err := ReservePort()
	if err != nil {
		return nil, err
	}
	ports["api"] = apiPort
	for _, rawName := range extra {
		portName := strings.TrimSpace(rawName)
		if portName == "" || portName == "api" {
			continue
		}
		port, err := ReservePort()
		if err != nil {
			return nil, err
		}
		ports[portName] = port
	}
	return ports, nil
}

// StartAsync 在当前隔离会话中启动 eucli-box 子进程后立即返回（不等待 is ready 日志），
// 供需要在启动早期（例如数据迁移进度闸门阶段）立即探活 HTTP 端口的场景使用；
// 返回的 done 通道在子进程退出时关闭，停止与零污染校验仍统一交由 Down / Release 完成。
func (s *Session) StartAsync(opts UpOptions) (<-chan struct{}, error) {
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return nil, errors.New("隔离会话已释放，无法再次启动")
	}
	if s.running {
		s.mu.Unlock()
		return nil, errors.New("隔离实例已在运行中")
	}
	s.mu.Unlock()

	if strings.TrimSpace(opts.BoxExe) == "" {
		return nil, errors.New("eucli-box 可执行文件路径不能为空")
	}
	if opts.Key != "" {
		if err := WriteServiceProfile(s.Dirs.Data, s.Ports["api"], opts.Key); err != nil {
			return nil, err
		}
	}

	logFile, err := os.OpenFile(s.logPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开实例日志 %s 失败：%w", s.logPath, err)
	}

	args := []string{
		"-data-dir", s.Dirs.Data,
		"-instance", sanitizeName(s.Name),
		"-port", strconv.Itoa(s.Ports["api"]),
	}
	envAdditions := BuildIsolatedEnvAdditions(s.Dirs.Home, s.Dirs.Data, opts.ReleaseBase, opts.ExtraEnv)
	cmd := exec.Command(opts.BoxExe, args...)
	cmd.Dir = s.Dirs.Root
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = mergeEnv(os.Environ(), envAdditions)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("启动 eucli-box 失败：%w", err)
	}

	done := make(chan struct{})
	s.mu.Lock()
	s.running = true
	s.cmd = cmd
	s.logFile = logFile
	s.done = done
	s.waitErr = nil
	s.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		s.mu.Lock()
		s.waitErr = waitErr
		s.mu.Unlock()
		close(done)
	}()

	return done, nil
}

// Up 在当前隔离会话中启动 eucli-box 并等待其输出 is ready 且端口可连通。
func (s *Session) Up(ctx context.Context, opts UpOptions) error {
	done, err := s.StartAsync(opts)
	if err != nil {
		return err
	}
	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	if _, err := waitBoxReady(ctx, s.logPath, done, s.readWaitErr, timeout); err != nil {
		_, _ = s.Down(context.Background())
		return err
	}
	return nil
}

func (s *Session) readWaitErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitErr
}

// Down 停止当前实例、确认所有端口关闭并执行零越界与零污染核验（保留 Data 与 Logs 供后续断言或重启）。
func (s *Session) Down(ctx context.Context) (ProtectReport, error) {
	s.mu.Lock()
	running := s.running
	cmd := s.cmd
	done := s.done
	logFile := s.logFile
	s.running = false
	s.cmd = nil
	s.done = nil
	s.logFile = nil
	s.mu.Unlock()

	if running {
		terminateProcess(cmd, done)
	}
	if logFile != nil {
		_ = logFile.Close()
	}

	for _, port := range s.Ports {
		if err := WaitPortClosed(ctx, port, defaultStopTimeout); err != nil {
			return ProtectReport{Clean: false, Detail: err.Error()}, err
		}
	}

	report := s.verifyProtect()
	if !report.Clean {
		return report, fmt.Errorf("停止实例 %s 后零污染检查未通过：%s", s.Name, report.Detail)
	}
	return report, nil
}

func (s *Session) verifyProtect() ProtectReport {
	if err := EnsureDirEmpty(s.Dirs.Home); err != nil {
		return ProtectReport{Clean: false, Detail: err.Error()}
	}
	dataAfter, err := toolkit.DirectorySnapshot(filepath.Join(s.RepoRoot, "data"))
	if err != nil {
		return ProtectReport{Clean: false, Detail: fmt.Sprintf("采样仓库 data 失败：%v", err)}
	}
	if err := toolkit.CompareSnapshots("仓库 data 目录", s.dataBefore, dataAfter); err != nil {
		return ProtectReport{Clean: false, Detail: err.Error()}
	}
	gitAfter, err := CaptureGitStatus(s.RepoRoot)
	if err != nil {
		return ProtectReport{Clean: false, Detail: err.Error()}
	}
	if gitAfter != s.gitBefore {
		return ProtectReport{Clean: false, Detail: "源码工作区 git status 发生变化"}
	}
	return ProtectReport{Clean: true, Detail: "home=empty data=unchanged git=unchanged"}
}

// Logs 返回最近 tail 行实例日志文本；tail <= 0 时返回完整日志。
func (s *Session) Logs(tail int) (string, error) {
	payload, err := os.ReadFile(s.logPath)
	if err != nil {
		return "", fmt.Errorf("读取实例日志 %s 失败：%w", s.logPath, err)
	}
	text := string(payload)
	if tail <= 0 {
		return text, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) <= tail {
		return text, nil
	}
	return strings.Join(lines[len(lines)-tail:], "\n"), nil
}

// Release 停止实例（若仍在运行）并删除隔离会话目录；重复调用幂等。
func (s *Session) Release() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return nil
	}
	running := s.running
	s.mu.Unlock()

	if running {
		_, _ = s.Down(context.Background())
	}
	s.mu.Lock()
	s.released = true
	s.mu.Unlock()

	if err := os.RemoveAll(s.Dirs.Root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("清理隔离会话目录 %s 失败：%w", s.Dirs.Root, err)
	}
	return nil
}

// Run 执行一站式托管测试：启动隔离实例 -> 注入端口环境变量执行子命令 -> 停机零污染核验 -> 清理。
func Run(ctx context.Context, opts RunOptions) int {
	if len(opts.Command) == 0 {
		fmt.Fprintln(os.Stderr, "托管执行命令不能为空")
		return 1
	}
	session, err := Acquire(SessionOptions{
		RepoRoot:   opts.RepoRoot,
		Name:       opts.Name,
		ExtraPorts: opts.ExtraPorts,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = session.Release() }()

	if err := session.Up(ctx, UpOptions{BoxExe: opts.BoxExe, Key: opts.Key}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	childEnv := make([]string, 0, len(opts.ExtraEnv)+len(session.Ports)+1)
	for name, port := range session.Ports {
		envKey := "EUCLI_BOX_PORT_" + strings.ToUpper(name)
		childEnv = append(childEnv, envKey+"="+strconv.Itoa(port))
	}
	childEnv = append(childEnv, "EUCLI_BOX_DATA_DIR="+session.Dirs.Data)
	childEnv = append(childEnv, opts.ExtraEnv...)

	cmd := exec.CommandContext(ctx, opts.Command[0], opts.Command[1:]...)
	cmd.Dir = opts.RepoRoot
	cmd.Env = mergeEnv(os.Environ(), childEnv)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	runErr := cmd.Run()

	if _, downErr := session.Down(context.Background()); downErr != nil {
		fmt.Fprintln(os.Stderr, downErr)
		if runErr == nil {
			return 1
		}
	}
	if runErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() >= 0 {
		return exitErr.ExitCode()
	}
	fmt.Fprintf(os.Stderr, "执行托管命令失败：%v\n", runErr)
	return 1
}

// DirectOptions 描述直接通过命令行或环境变量启动隔离 eucli-box 进程的选项（供完整隔离自检器使用）。
type DirectOptions struct {
	BoxExe       string
	WorkDir      string
	HomeDir      string
	DataDirFlag  string
	InstanceFlag string
	PortFlag     string
	ExtraEnv     []string
	ReadyTimeout time.Duration
}

// DirectHandle 表示直接启动的隔离 eucli-box 进程句柄。
type DirectHandle struct {
	Endpoint string
	Port     int
	HomeDir  string
	LogPath  string

	cmd      *exec.Cmd
	logFile  *os.File
	done     chan struct{}
	waitErr  error
	stopOnce sync.Once
	stopErr  error
}

// StartDirect 直接以指定命令行参数和环境变量启动 eucli-box，并从 is ready 日志解析实际监听端口。
func StartDirect(ctx context.Context, opts DirectOptions) (*DirectHandle, error) {
	if err := os.MkdirAll(opts.WorkDir, 0o755); err != nil {
		return nil, err
	}
	if opts.HomeDir != "" {
		if err := os.MkdirAll(opts.HomeDir, 0o755); err != nil {
			return nil, err
		}
	}
	logPath := filepath.Join(opts.WorkDir, "box.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}

	args := make([]string, 0, 6)
	if opts.DataDirFlag != "" {
		args = append(args, "-data-dir", opts.DataDirFlag)
	}
	if opts.InstanceFlag != "" {
		args = append(args, "-instance", opts.InstanceFlag)
	}
	if opts.PortFlag != "" {
		args = append(args, "-port", opts.PortFlag)
	}

	envAdditions := BuildHomeEnvAdditions(opts.HomeDir, opts.ExtraEnv)
	cmd := exec.Command(opts.BoxExe, args...)
	cmd.Dir = opts.WorkDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = mergeEnv(os.Environ(), envAdditions)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("启动 eucli-box 失败：%w", err)
	}

	handle := &DirectHandle{
		HomeDir: opts.HomeDir,
		LogPath: logPath,
		cmd:     cmd,
		logFile: logFile,
		done:    make(chan struct{}),
	}
	go func() {
		handle.waitErr = cmd.Wait()
		close(handle.done)
	}()

	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	endpoint, err := waitBoxReady(ctx, logPath, handle.done, func() error { return handle.waitErr }, timeout)
	if err != nil {
		_ = handle.Stop(context.Background())
		return nil, err
	}
	port, ok := parsePortFromEndpoint(endpoint)
	if !ok {
		_ = handle.Stop(context.Background())
		return nil, fmt.Errorf("无法从就绪地址 %q 解析端口", endpoint)
	}
	handle.Endpoint = endpoint
	handle.Port = port
	return handle, nil
}

// LogText 读取进程日志全文。
func (h *DirectHandle) LogText() (string, error) {
	payload, err := os.ReadFile(h.LogPath)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// Stop 停止进程并等待端口关闭；重复调用幂等。
func (h *DirectHandle) Stop(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.stopOnce.Do(func() {
		terminateProcess(h.cmd, h.done)
		if h.logFile != nil {
			_ = h.logFile.Close()
			h.logFile = nil
		}
		if h.Port > 0 {
			h.stopErr = WaitPortClosed(ctx, h.Port, defaultStopTimeout)
		}
	})
	return h.stopErr
}

// WriteServiceProfile 把隔离端口与访问钥匙写入数据目录的 service-profile.json。
func WriteServiceProfile(dataDir string, port int, key string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	payload, err := json.MarshalIndent(map[string]any{"port": port, "key": key}, "", "  ")
	if err != nil {
		return err
	}
	path := datapaths.ServiceProfileFile(dataDir)
	if err := os.WriteFile(path, append(payload, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入服务画像 %s 失败：%w", path, err)
	}
	return nil
}

// BuildIsolatedEnvAdditions 构造隔离实例所需的环境变量覆盖（含哨兵主目录与实例内主密钥路径）。
func BuildIsolatedEnvAdditions(homeDir string, dataDir string, releaseBase string, extra []string) []string {
	additions := BuildHomeEnvAdditions(homeDir, nil)
	additions = append(additions,
		"EUCLI_BOX_DATA_DIR="+dataDir,
		"EUCLI_BOX_SECRET_KEY_PATH="+filepath.Join(dataDir, "secret.key"),
	)
	if strings.TrimSpace(releaseBase) != "" {
		additions = append(additions,
			"EUCLI_BOX_RELEASE_INDEX_BASE="+releaseBase,
			"EUCLI_BOX_RELEASE_DOWNLOAD_BASE="+releaseBase,
		)
	}
	return append(additions, extra...)
}

// BuildHomeEnvAdditions 把用户主目录相关环境变量全部指向哨兵目录，不预设数据目录与主密钥路径。
func BuildHomeEnvAdditions(homeDir string, extra []string) []string {
	var additions []string
	if strings.TrimSpace(homeDir) != "" {
		for _, key := range []string{
			"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
			"USERPROFILE", "APPDATA", "LOCALAPPDATA",
		} {
			additions = append(additions, key+"="+homeDir)
		}
	}
	return append(additions, extra...)
}

// ParseReadyEndpoint 从 eucli-box 日志中解析 is ready 对应的监听地址。
func ParseReadyEndpoint(logText string) (string, bool) {
	match := readyEndpointPattern.FindStringSubmatch(logText)
	if len(match) < 2 {
		return "", false
	}
	return strings.TrimSpace(match[1]), true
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

func waitBoxReady(ctx context.Context, logPath string, done <-chan struct{}, waitErrFn func() error, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-done:
			logBytes, _ := os.ReadFile(logPath)
			return "", fmt.Errorf("业务端实例提前退出：%w\n%s", waitErrFn(), strings.TrimSpace(string(logBytes)))
		default:
		}

		if logBytes, err := os.ReadFile(logPath); err == nil {
			if endpoint, ok := ParseReadyEndpoint(string(logBytes)); ok {
				if port, valid := parsePortFromEndpoint(endpoint); valid && portAcceptsConnection(fmt.Sprintf("127.0.0.1:%d", port)) {
					return endpoint, nil
				}
			}
		}

		if time.Now().After(deadline) {
			logBytes, _ := os.ReadFile(logPath)
			return "", fmt.Errorf("等待业务端就绪超时（%s）：\n%s", timeout, strings.TrimSpace(string(logBytes)))
		}
		if err := sleepWithContext(ctx, readyPollInterval); err != nil {
			return "", err
		}
	}
}

func sanitizeName(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-'
		if ok {
			b.WriteByte(ch)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.TrimLeft(b.String(), "._-")
	if out == "" {
		return "box"
	}
	return out
}
