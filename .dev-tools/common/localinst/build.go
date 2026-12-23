// Package localinst 提供零外部依赖的 eucli-box 仓内隔离实例管理、临时编译与零污染校验。
//
// 仅依赖 Go 标准库与 .dev-tools/common/toolkit，支持 Linux 与 Windows 双端本机及 CI 共用。
package localinst

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultBoxPrefix = "eucli-box"

func boxExecutableName() string {
	if runtime.GOOS == "windows" {
		return "eucli-box.exe"
	}
	return "eucli-box"
}

// FindRepoRoot 把 start 转为绝对路径，并校验仓库根同时存在 go.mod 与 fw-app.json。
func FindRepoRoot(start string) (string, error) {
	candidate := strings.TrimSpace(start)
	if candidate == "" {
		candidate = "."
	}
	root, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	for _, relative := range []string{"go.mod", "fw-app.json"} {
		info, statErr := os.Stat(filepath.Join(root, relative))
		if statErr != nil || info.IsDir() {
			return "", fmt.Errorf("仓库根目录 %s 缺少 %s", root, filepath.ToSlash(relative))
		}
	}
	return root, nil
}

// BuildTempBox 在系统临时目录中创建专属临时目录并编译当前源码的 eucli-box，避免触碰源码工作区。
func BuildTempBox(repoRoot string, prefix string) (boxExe string, cleanup func(), err error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", nil, fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	pattern := strings.TrimSpace(prefix)
	if pattern == "" {
		pattern = defaultBoxPrefix
	}
	tempDir, err := os.MkdirTemp("", pattern+"-*")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时构建目录失败：%w", err)
	}
	boxExe = filepath.Join(tempDir, boxExecutableName())
	build := exec.Command("go", "build", "-trimpath", "-o", boxExe, "./cmd/eucli-box")
	build.Dir = root
	build.Env = mergeEnv(os.Environ(), []string{"CGO_ENABLED=0"})
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		_ = os.RemoveAll(tempDir)
		return "", nil, fmt.Errorf("编译 eucli-box 失败：%w", err)
	}
	return boxExe, func() { _ = os.RemoveAll(tempDir) }, nil
}

// ReservePort 向操作系统申请一个当前空闲的 127.0.0.1 TCP 端口。
func ReservePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("申请空闲端口失败：%w", err)
	}
	defer func() { _ = listener.Close() }()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || addr.Port < 1 || addr.Port > 65535 {
		return 0, errors.New("申请空闲端口失败：无效地址")
	}
	return addr.Port, nil
}

// WaitPortClosed 在有限时间内等待 127.0.0.1:<port> 不再接受 TCP 连接。
func WaitPortClosed(ctx context.Context, port int, timeout time.Duration) error {
	if port < 1 || port > 65535 {
		return nil
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(timeout)
	for {
		if !portAcceptsConnection(address) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("端口 %s 在实例停止后仍在监听", address)
		}
		if err := sleepWithContext(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
}

func portAcceptsConnection(address string) bool {
	conn, err := net.DialTimeout("tcp", address, 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// CaptureGitStatus 读取仓库工作区的只读状态快照（归一化换行符）。
func CaptureGitStatus(root string) (string, error) {
	cmd := exec.Command("git", "-C", root, "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=all")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("读取源码状态失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	return strings.ReplaceAll(stdout.String(), "\r\n", "\n"), nil
}

// EnsureDirEmpty 断言哨兵主目录（HOME / XDG_* / APPDATA）在运行结束后仍为空目录。
func EnsureDirEmpty(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("读取哨兵目录 %s 失败：%w", dir, err)
	}
	if len(entries) == 0 {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return fmt.Errorf("检测到宿主机越界写入：哨兵目录 %s 不为空（包含 %v）", dir, names)
}

func mergeEnv(base []string, additions []string) []string {
	merged := make([]string, 0, len(base)+len(additions))
	for _, item := range base {
		name, _, ok := strings.Cut(item, "=")
		if ok && envContainsKey(additions, name) {
			continue
		}
		merged = append(merged, item)
	}
	return append(merged, additions...)
}

func envContainsKey(items []string, key string) bool {
	for _, item := range items {
		name, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(name, key) {
			return true
		}
	}
	return false
}

func sleepWithContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
