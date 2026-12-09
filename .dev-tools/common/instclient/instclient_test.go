package instclient

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const (
	// instclientHelperEnv 是 callJSON 子进程回归夹具的模式开关环境变量。
	instclientHelperEnv = "INSTCLIENT_TEST_HELPER_MODE"
	// helperModeSuccess 让夹具输出成功信封并正常退出。
	helperModeSuccess = "success"
	// helperModeErrorEnvelope 让夹具输出失败信封与 stderr，并以非零码退出。
	helperModeErrorEnvelope = "error-envelope"
	// helperRunArg 在子进程中只运行夹具测试函数。
	helperRunArg = "-test.run=^TestCallJSONHelperProcess$"
)

// TestCallJSONHelperProcess 是 callJSON 子进程回归测试的夹具函数：
// 未被父测试唤起时直接返回；被唤起时输出 JSON 信封并立即退出，
// 避免测试框架的 PASS 输出混入 stdout 信封。
func TestCallJSONHelperProcess(t *testing.T) {
	switch mode := os.Getenv(instclientHelperEnv); mode {
	case "":
		return
	case helperModeSuccess:
		os.Stdout.WriteString(`{"ok":true,"data":{"leaseId":"lease-a1b2c3","app":"eucli-box","instance":"eucli-box-a1b2c3","ports":{"api":42001,"long_term":42002},"dirs":{"root":"root","data":"data","temp":"temp","logs":"logs","userData":"user","evidence":"evidence"},"state":"running"}}`)
		os.Exit(0)
	case helperModeErrorEnvelope:
		os.Stdout.WriteString(`{"ok":false,"error":{"code":"PROCESS_FAILED","message":"process 'box' exited before becoming ready; log tail:\nboom"}}`)
		fmt.Fprint(os.Stderr, "warning: heartbeat failed")
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "未知的夹具模式 %q", mode)
		os.Exit(2)
	}
}

// callJSONHelperBin 返回当前测试二进制路径，供子进程夹具复用。
func callJSONHelperBin(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("定位测试二进制失败：%v", err)
	}
	return exe
}

// writeStub 在目录内写一个可执行桩文件，Windows 下自动补 .exe 后缀。
func writeStub(t *testing.T, dir string, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("stub"), 0o755); err != nil {
		t.Fatalf("写入桩文件 %s 失败：%v", path, err)
	}
	return path
}

func TestResolveBin(t *testing.T) {
	dir := t.TempDir()
	explicitBin := writeStub(t, dir, "explicit-eucli-inst")
	envBin := writeStub(t, dir, "env-eucli-inst")

	t.Run("显式路径优先于环境变量", func(t *testing.T) {
		t.Setenv(instBinEnv, envBin)
		got, err := ResolveBin(explicitBin)
		if err != nil {
			t.Fatalf("ResolveBin() 失败：%v", err)
		}
		if got != explicitBin {
			t.Fatalf("ResolveBin() = %s，期望 %s", got, explicitBin)
		}
	})

	t.Run("缺省时读取环境变量", func(t *testing.T) {
		t.Setenv(instBinEnv, envBin)
		got, err := ResolveBin("")
		if err != nil {
			t.Fatalf("ResolveBin() 失败：%v", err)
		}
		if got != envBin {
			t.Fatalf("ResolveBin() = %s，期望 %s", got, envBin)
		}
	})

	t.Run("环境变量缺失时回退 PATH", func(t *testing.T) {
		pathDir := t.TempDir()
		pathBin := writeStub(t, pathDir, "eucli-inst")
		t.Setenv(instBinEnv, "")
		t.Setenv("PATH", pathDir)
		got, err := ResolveBin("")
		if err != nil {
			t.Fatalf("ResolveBin() 失败：%v", err)
		}
		if got != pathBin {
			t.Fatalf("ResolveBin() = %s，期望 %s", got, pathBin)
		}
	})

	t.Run("全部缺失时快速失败", func(t *testing.T) {
		t.Setenv(instBinEnv, "")
		t.Setenv("PATH", t.TempDir())
		_, err := ResolveBin("")
		if err == nil {
			t.Fatal("期望未找到 eucli-inst 时返回错误")
		}
		if !strings.Contains(err.Error(), instBinEnv) {
			t.Fatalf("错误信息应给出 %s 指引：%v", instBinEnv, err)
		}
	})
}

func TestFindRepoRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "launch"), 0o755); err != nil {
		t.Fatalf("创建 launch 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "launch", "eucli-inst.toml"), []byte("version = 1\n"), 0o644); err != nil {
		t.Fatalf("写入清单失败：%v", err)
	}

	got, err := FindRepoRoot(root)
	if err != nil {
		t.Fatalf("FindRepoRoot() 失败：%v", err)
	}
	if got != root {
		t.Fatalf("FindRepoRoot() = %s，期望 %s", got, root)
	}

	incomplete := t.TempDir()
	if err := os.WriteFile(filepath.Join(incomplete, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if _, err := FindRepoRoot(incomplete); err == nil || !strings.Contains(err.Error(), "eucli-inst.toml") {
		t.Fatalf("期望缺少清单时返回明确错误，实际：%v", err)
	}
}

func TestBuildRunArgs(t *testing.T) {
	root := filepath.Join("tmp", "repo")
	boxExe := filepath.Join("tmp", "eucli-box.exe")
	command := []string{
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test", "-count=1", "./...",
	}

	got := BuildRunArgs(RunOptions{
		RepoRoot: root,
		Profile:  "verify",
		Vars:     map[string]string{"key": "secret", "box_exe": boxExe},
		JSON:     true,
		Command:  command,
	})
	want := []string{
		"--json",
		"run",
		"--repo", root,
		"--profile", "verify",
		"--var", "box_exe=" + boxExe,
		"--var", "key=secret",
		"--",
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test", "-count=1", "./...",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildRunArgs() = %q，期望 %q", got, want)
	}

	plain := BuildRunArgs(RunOptions{RepoRoot: root, Command: command})
	plainWant := append([]string{"run", "--repo", root, "--"}, command...)
	if !reflect.DeepEqual(plain, plainWant) {
		t.Fatalf("BuildRunArgs(plain) = %q，期望 %q", plain, plainWant)
	}
}

func TestAppendLaunchArgs(t *testing.T) {
	opts := UpOptions{
		RepoRoot: "repo",
		Profile:  "background_access",
		Name:     "named-lease",
		TTLSecs:  90,
		Vars:     map[string]string{"beta": "2", "alpha": "1"},
	}
	got := appendLaunchArgs([]string{"--json", "lease", "acquire"}, opts)
	want := []string{
		"--json", "lease", "acquire",
		"--repo", "repo",
		"--profile", "background_access",
		"--name", "named-lease",
		"--ttl", "90",
		"--var", "alpha=1",
		"--var", "beta=2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("appendLaunchArgs() = %q，期望 %q", got, want)
	}

	omitted := appendLaunchArgs([]string{"--json", "up"}, UpOptions{RepoRoot: "repo"})
	omittedWant := []string{"--json", "up", "--repo", "repo"}
	if !reflect.DeepEqual(omitted, omittedWant) {
		t.Fatalf("appendLaunchArgs(omitted) = %q，期望 %q", omitted, omittedWant)
	}
}

func TestMergeEnvOverridesExistingKeys(t *testing.T) {
	base := []string{"PATH=/bin", "cgo_enabled=1", "SPECIAL=kept"}
	got := mergeEnv(base, []string{"CGO_ENABLED=0", "EUCLI_DEV_BOX_KEY=secret"})
	want := []string{"PATH=/bin", "SPECIAL=kept", "CGO_ENABLED=0", "EUCLI_DEV_BOX_KEY=secret"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeEnv() = %q，期望 %q", got, want)
	}
}

func TestDecodeJSONCallSuccess(t *testing.T) {
	stdout := []byte(`{"ok":true,"data":{"leaseId":"lease-a1b2c3","app":"eucli-box","instance":"eucli-box-a1b2c3","name":null,"ports":{"api":42001,"long_term":42002},"dirs":{"root":"root","data":"data","temp":"temp","logs":"logs","userData":"user","evidence":"evidence"},"state":"running"}}`)
	var lease LeaseRecord
	if err := decodeJSONCall(stdout, nil, nil, &lease); err != nil {
		t.Fatalf("decodeJSONCall() 失败：%v", err)
	}
	if lease.LeaseID != "lease-a1b2c3" || lease.Instance != "eucli-box-a1b2c3" {
		t.Fatalf("租约字段解析错误：%+v", lease)
	}
	if lease.Ports["api"] != 42001 || lease.Ports["long_term"] != 42002 {
		t.Fatalf("端口解析错误：%+v", lease.Ports)
	}
	if lease.Dirs.UserData != "user" || lease.Dirs.Evidence != "evidence" {
		t.Fatalf("目录解析错误：%+v", lease.Dirs)
	}
	if lease.State != "running" {
		t.Fatalf("状态解析错误：%+v", lease)
	}
}

func TestDecodeJSONCallErrorEnvelope(t *testing.T) {
	stdout := []byte(`{"ok":false,"error":{"code":"PROCESS_FAILED","message":"process 'box' exited before becoming ready; log tail:\nboom"}}`)
	stderr := []byte("warning: heartbeat failed")
	err := decodeJSONCall(stdout, stderr, errors.New("exit status 1"), &LeaseRecord{})
	if err == nil {
		t.Fatal("期望错误信封返回错误")
	}
	for _, want := range []string{"PROCESS_FAILED", "exited before becoming ready", "boom", "stderr: warning: heartbeat failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息缺少 %q：%v", want, err)
		}
	}
}

func TestDecodeJSONCallDownResult(t *testing.T) {
	stdout := []byte(`{"ok":true,"data":{"lease":{"leaseId":"lease-a1b2c3","state":"stopped"},"protectReport":{"clean":false}}}`)
	var result DownResult
	if err := decodeJSONCall(stdout, nil, nil, &result); err != nil {
		t.Fatalf("decodeJSONCall() 失败：%v", err)
	}
	if result.ProtectReport == nil || result.ProtectReport.Clean {
		t.Fatalf("零污染报告解析错误：%+v", result.ProtectReport)
	}
	if result.Lease.LeaseID != "lease-a1b2c3" {
		t.Fatalf("租约终态解析错误：%+v", result.Lease)
	}
}

func TestDecodeJSONCallRejectsMalformedOutput(t *testing.T) {
	dataErr := decodeJSONCall([]byte(`{"ok":true,"data":[]}`), nil, nil, &LeaseRecord{})
	if dataErr == nil || !strings.Contains(dataErr.Error(), "解析 eucli-inst JSON 数据失败") {
		t.Fatalf("期望数据解码失败返回明确错误，实际：%v", dataErr)
	}

	runErr := decodeJSONCall([]byte("not json"), []byte("human error"), errors.New("exit status 2"), nil)
	if runErr == nil {
		t.Fatal("期望非信封输出返回错误")
	}
	for _, want := range []string{"调用 eucli-inst 失败", "exit status 2", "stderr: human error"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("错误信息缺少 %q：%v", want, runErr)
		}
	}
}

// TestCallJSONReadsRealSubprocessOutput 以本测试二进制为夹具子进程，
// 真正走 exec.Command 执行 callJSON，锁死 stdout/stderr 读取必须在子进程结束后进行。
func TestCallJSONReadsRealSubprocessOutput(t *testing.T) {
	helper := callJSONHelperBin(t)

	t.Run("成功信封解码", func(t *testing.T) {
		t.Setenv(instclientHelperEnv, helperModeSuccess)
		var lease LeaseRecord
		if err := callJSON(helper, []string{helperRunArg}, &lease); err != nil {
			t.Fatalf("callJSON() 失败：%v", err)
		}
		if lease.LeaseID != "lease-a1b2c3" || lease.Instance != "eucli-box-a1b2c3" {
			t.Fatalf("租约字段解析错误：%+v", lease)
		}
		if lease.Ports["api"] != 42001 || lease.Ports["long_term"] != 42002 {
			t.Fatalf("端口解析错误：%+v", lease.Ports)
		}
		if lease.Dirs.UserData != "user" || lease.Dirs.Evidence != "evidence" {
			t.Fatalf("目录解析错误：%+v", lease.Dirs)
		}
		if lease.State != "running" {
			t.Fatalf("状态解析错误：%+v", lease)
		}
	})

	t.Run("失败信封透传错误码与 stderr", func(t *testing.T) {
		t.Setenv(instclientHelperEnv, helperModeErrorEnvelope)
		err := callJSON(helper, []string{helperRunArg}, &LeaseRecord{})
		if err == nil {
			t.Fatal("期望失败信封返回错误")
		}
		for _, want := range []string{"PROCESS_FAILED", "exited before becoming ready", "boom", "stderr: warning: heartbeat failed"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("错误信息缺少 %q：%v", want, err)
			}
		}
	})
}
