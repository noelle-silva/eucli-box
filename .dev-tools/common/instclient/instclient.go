// Package instclient 是全仓真实实例验证原子调用 eucli-inst 薄 CLI 的唯一事实源。
//
// 各验证工具统一通过本包定位 eucli-inst、编译当前源码的 eucli-box、构造托管运行参数
// 并解析 eucli-inst --json 的稳定信封，不再各自手写进程、端口与编译辅助逻辑。
package instclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const (
	// instBinEnv 是 eucli-inst 可执行文件的环境变量名。
	instBinEnv = "EUCLI_INST_BIN"
	// defaultBoxPrefix 是调用方未给出构建目录前缀时的回退值。
	defaultBoxPrefix = "eucli-box"
)

func boxExecutableName() string {
	if runtime.GOOS == "windows" {
		return "eucli-box.exe"
	}
	return "eucli-box"
}

// LeaseDirs 是租约独占的隔离目录集合，与 eucli-inst JSON 的 dirs 字段对齐。
type LeaseDirs struct {
	Root     string `json:"root"`
	Data     string `json:"data"`
	Temp     string `json:"temp"`
	Logs     string `json:"logs"`
	UserData string `json:"userData"`
	Evidence string `json:"evidence"`
}

// LeaseRecord 是 eucli-inst 返回的租约记录核心字段。
type LeaseRecord struct {
	LeaseID  string         `json:"leaseId"`
	App      string         `json:"app"`
	Instance string         `json:"instance"`
	Name     string         `json:"name,omitempty"`
	Ports    map[string]int `json:"ports"`
	Dirs     LeaseDirs      `json:"dirs"`
	State    string         `json:"state"`
}

// ProtectReport 是零污染检查的结论。
type ProtectReport struct {
	Clean bool `json:"clean"`
}

// DownResult 是 down 命令返回的租约终态与零污染报告。
type DownResult struct {
	Lease         LeaseRecord    `json:"lease"`
	ProtectReport *ProtectReport `json:"protectReport,omitempty"`
}

// RunOptions 描述一次 eucli-inst run 托管调用。
type RunOptions struct {
	InstBin  string
	RepoRoot string
	Profile  string
	Vars     map[string]string
	ExtraEnv []string
	JSON     bool
	Command  []string
}

// UpOptions 描述一次 lease acquire 或 up 启动调用。
type UpOptions struct {
	InstBin  string
	RepoRoot string
	Profile  string
	Name     string
	TTLSecs  int
	Vars     map[string]string
}

// envelope 是 eucli-inst --json 的稳定输出信封。
type envelope struct {
	OK    bool               `json:"ok"`
	Data  json.RawMessage    `json:"data"`
	Error *envelopeErrorBody `json:"error"`
}

// envelopeErrorBody 是失败信封中的错误载荷。
type envelopeErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ResolveBin 按 -inst-bin（explicit）、EUCLI_INST_BIN、PATH 的顺序定位 eucli-inst，
// 不内置任何本机绝对路径回退。
func ResolveBin(explicit string) (string, error) {
	candidate := strings.TrimSpace(explicit)
	if candidate == "" {
		candidate = strings.TrimSpace(os.Getenv(instBinEnv))
	}
	if candidate != "" {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			return "", fmt.Errorf("解析 eucli-inst 路径失败：%w", err)
		}
		info, statErr := os.Stat(absolute)
		if statErr != nil || info.IsDir() {
			return "", fmt.Errorf("eucli-inst 可执行文件 %s 不存在", absolute)
		}
		return absolute, nil
	}
	path, err := exec.LookPath("eucli-inst")
	if err != nil {
		return "", fmt.Errorf("未找到 eucli-inst，请将 eucli-inst 加入 PATH，或通过 -inst-bin / %s 指定可执行文件路径", instBinEnv)
	}
	return path, nil
}

// FindRepoRoot 把 start 转为绝对路径，并校验仓库根同时存在 go.mod 与 launch/eucli-inst.toml。
func FindRepoRoot(start string) (string, error) {
	candidate := strings.TrimSpace(start)
	if candidate == "" {
		candidate = "."
	}
	root, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	for _, relative := range []string{"go.mod", filepath.Join("launch", "eucli-inst.toml")} {
		info, statErr := os.Stat(filepath.Join(root, relative))
		if statErr != nil || info.IsDir() {
			return "", fmt.Errorf("仓库根目录 %s 缺少 %s", root, filepath.ToSlash(relative))
		}
	}
	return root, nil
}

// BuildTempBox 在仓库运行区创建并发安全的专属临时目录，并把当前源码编译成 eucli-box。
// 构建失败会立即清理临时目录；成功时返回可执行文件绝对路径与幂等清理函数。
func BuildTempBox(repoRoot string, prefix string) (boxExe string, cleanup func(), err error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", nil, fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	pattern := strings.TrimSpace(prefix)
	if pattern == "" {
		pattern = defaultBoxPrefix
	}
	stagingParent := filepath.Join(root, ".dev-workspace", ".dev-runtime", "eucli-inst-bin")
	if err := os.MkdirAll(stagingParent, 0o755); err != nil {
		return "", nil, fmt.Errorf("创建临时构建目录失败：%w", err)
	}
	tempDir, err := os.MkdirTemp(stagingParent, pattern+"-*")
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

// BuildRunArgs 构造 eucli-inst run 的完整参数：--json 前置，变量按键排序输出，最后以 -- 分隔托管命令。
func BuildRunArgs(opts RunOptions) []string {
	args := make([]string, 0, 7+2*len(opts.Vars)+len(opts.Command))
	if opts.JSON {
		args = append(args, "--json")
	}
	args = append(args, "run", "--repo", opts.RepoRoot)
	if opts.Profile != "" {
		args = append(args, "--profile", opts.Profile)
	}
	args = appendVarArgs(args, opts.Vars)
	args = append(args, "--")
	return append(args, opts.Command...)
}

// Run 执行 eucli-inst run，透传标准输出、标准错误与精确退出码。
func Run(opts RunOptions) int {
	cmd := exec.Command(opts.InstBin, BuildRunArgs(opts)...)
	cmd.Dir = opts.RepoRoot
	cmd.Env = mergeEnv(os.Environ(), opts.ExtraEnv)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
	}
	fmt.Fprintf(os.Stderr, "调用 eucli-inst run 失败：%v\n", err)
	return 1
}

// LeaseAcquire 调用 eucli-inst --json lease acquire 并返回租约记录。
func LeaseAcquire(opts UpOptions) (LeaseRecord, error) {
	args := appendLaunchArgs([]string{"--json", "lease", "acquire"}, opts)
	var lease LeaseRecord
	if err := callJSON(opts.InstBin, args, &lease); err != nil {
		return LeaseRecord{}, fmt.Errorf("获取实例租约失败：%w", err)
	}
	return lease, nil
}

// Up 调用 eucli-inst --json up 启动实例并返回租约记录；启动失败时完整透传错误码与错误信息。
func Up(opts UpOptions) (LeaseRecord, error) {
	args := appendLaunchArgs([]string{"--json", "up"}, opts)
	var lease LeaseRecord
	if err := callJSON(opts.InstBin, args, &lease); err != nil {
		return LeaseRecord{}, fmt.Errorf("启动实例失败：%w", err)
	}
	return lease, nil
}

// Down 调用 eucli-inst --json down 停止实例；零污染检查未通过时返回明确错误。
func Down(instBin string, idOrName string, purgeEvidence bool) (DownResult, error) {
	args := []string{"--json", "down", idOrName}
	if purgeEvidence {
		args = append(args, "--purge-evidence")
	}
	var result DownResult
	if err := callJSON(instBin, args, &result); err != nil {
		return DownResult{}, fmt.Errorf("停止实例 %s 失败：%w", idOrName, err)
	}
	if result.ProtectReport != nil && !result.ProtectReport.Clean {
		return result, fmt.Errorf("停止实例 %s 后零污染检查未通过", idOrName)
	}
	return result, nil
}

// LeaseRelease 调用 eucli-inst --json lease release 释放租约。
func LeaseRelease(instBin string, idOrName string, purgeEvidence bool) error {
	args := []string{"--json", "lease", "release", idOrName}
	if purgeEvidence {
		args = append(args, "--purge-evidence")
	}
	var lease LeaseRecord
	if err := callJSON(instBin, args, &lease); err != nil {
		return fmt.Errorf("释放租约 %s 失败：%w", idOrName, err)
	}
	return nil
}

// Logs 调用 eucli-inst logs 返回实例的文本日志。
func Logs(instBin string, idOrName string, tail int) (string, error) {
	args := []string{"logs", idOrName, "--tail", strconv.Itoa(tail)}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd := exec.Command(instBin, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", withExcerpts(fmt.Errorf("读取实例 %s 日志失败：%w", idOrName, err), stdout.Bytes(), stderr.Bytes())
	}
	return stdout.String(), nil
}

// appendLaunchArgs 追加 lease acquire 与 up 共用的启动参数。
func appendLaunchArgs(args []string, opts UpOptions) []string {
	args = append(args, "--repo", opts.RepoRoot)
	if opts.Profile != "" {
		args = append(args, "--profile", opts.Profile)
	}
	if opts.Name != "" {
		args = append(args, "--name", opts.Name)
	}
	if opts.TTLSecs > 0 {
		args = append(args, "--ttl", strconv.Itoa(opts.TTLSecs))
	}
	return appendVarArgs(args, opts.Vars)
}

// appendVarArgs 按键排序追加确定性的 --var K=V 参数。
func appendVarArgs(args []string, vars map[string]string) []string {
	keys := make([]string, 0, len(vars))
	for key := range vars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--var", key+"="+vars[key])
	}
	return args
}

// callJSON 执行一次 --json 调用并把稳定信封中的 data 解码到 target。
func callJSON(instBin string, args []string, target any) error {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd := exec.Command(instBin, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	return decodeJSONCall(stdout.Bytes(), stderr.Bytes(), runErr, target)
}

// decodeJSONCall 解析稳定 JSON 信封；失败时透传 error.code、error.message 与原始输出片段。
func decodeJSONCall(stdout []byte, stderr []byte, runErr error, target any) error {
	var response envelope
	if err := json.Unmarshal(stdout, &response); err != nil {
		return callFailure(runErr, stdout, stderr)
	}
	if !response.OK {
		if response.Error != nil {
			return withExcerpts(
				fmt.Errorf("eucli-inst 返回错误 [%s]：%s", response.Error.Code, response.Error.Message),
				stdout,
				stderr,
			)
		}
		return callFailure(runErr, stdout, stderr)
	}
	if target == nil {
		return nil
	}
	if err := json.Unmarshal(response.Data, target); err != nil {
		return withExcerpts(fmt.Errorf("解析 eucli-inst JSON 数据失败：%w", err), stdout, stderr)
	}
	return nil
}

// callFailure 汇总无效信封的失败原因：优先透传进程执行错误，否则视为协议不符。
func callFailure(runErr error, stdout []byte, stderr []byte) error {
	if runErr != nil {
		return withExcerpts(fmt.Errorf("调用 eucli-inst 失败：%w", runErr), stdout, stderr)
	}
	return withExcerpts(errors.New("eucli-inst 输出不是预期的 JSON 信封"), stdout, stderr)
}

// mergeEnv 返回以 additions 覆盖同键后的完整环境变量列表，键名比较不区分大小写。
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

// envContainsKey 判断环境变量列表中是否存在指定键。
func envContainsKey(items []string, key string) bool {
	for _, item := range items {
		name, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(name, key) {
			return true
		}
	}
	return false
}

// withExcerpts 把原始输出片段追加到错误信息末尾，便于定位 CLI 失败原因。
func withExcerpts(err error, stdout []byte, stderr []byte) error {
	suffix := ""
	if excerpt := strings.TrimSpace(string(stdout)); excerpt != "" {
		suffix += "\nstdout: " + excerpt
	}
	if excerpt := strings.TrimSpace(string(stderr)); excerpt != "" {
		suffix += "\nstderr: " + excerpt
	}
	if suffix == "" {
		return err
	}
	return fmt.Errorf("%w%s", err, suffix)
}
