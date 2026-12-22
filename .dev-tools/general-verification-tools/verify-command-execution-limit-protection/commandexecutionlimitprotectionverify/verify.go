// Package verify 是「命令执行上限保护」长期验证的端到端编排：
// 输出 1MB 上限与中间省略、输出更新通道与一万条上限、进程树终止统一出口。
package verify

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"devtools/common/toolkit"
)

const (
	toolName    = "verify-command-execution-limit-protection"
	defaultMode = "default"
)

// Run 执行端到端验证。RepositoryRoot 是主仓库根，RunRoot 是本次验证的运行目录：
// 入口缺省在仓库内创建专属临时目录，也可由旧入口显式传入。
func Run(ctx context.Context, repositoryRoot string, runRoot string, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = defaultMode
	}
	if mode != defaultMode {
		return fmt.Errorf("本工具只接受 %s", defaultMode)
	}
	run, err := prepareRun(repositoryRoot, runRoot)
	if err != nil {
		return err
	}
	root := run.RepositoryRoot
	recorder := toolkit.NewVerificationRecorder(toolName, mode, run.Root)
	fmt.Printf("命令执行上限保护验证目录：%s\n", run.Root)

	dataBefore, dataErr := toolkit.DirectorySnapshot(filepath.Join(root, "data"))
	if dataErr != nil {
		recorder.Fail("记录真实数据初始状态", dataErr)
	} else {
		recorder.Pass("记录真实数据初始状态", "已建立只读完整性快照")
	}
	gitBefore, gitErr := captureGitStatus(ctx, root, run)
	if gitErr != nil {
		recorder.Fail("记录源码初始状态", gitErr)
	} else {
		recorder.Pass("记录源码初始状态", "已记录当前工作区状态")
	}

	fixture, buildErr := buildFixture(ctx, root, run)
	if buildErr != nil {
		recorder.Fail("构建验证工具与测试替身", buildErr)
	} else if analyzerErr := prepareAnalyzer(ctx, root, run); analyzerErr != nil {
		recorder.Fail("准备命令安全分析器", analyzerErr)
	} else {
		recorder.Pass("构建验证工具与测试替身", "shell_command、假 provider 与命令安全分析器已就绪")
		runScenarios(ctx, root, run, recorder, fixture)
	}

	if dataErr == nil {
		dataAfter, snapshotErr := toolkit.DirectorySnapshot(filepath.Join(root, "data"))
		if snapshotErr != nil {
			recorder.Fail("确认真实数据未改变", snapshotErr)
		} else if err := toolkit.CompareSnapshots("真实 data 目录", dataBefore, dataAfter); err != nil {
			recorder.Fail("确认真实数据未改变", err)
		} else {
			recorder.Pass("确认真实数据未改变", "验证未写入真实 data 目录")
		}
	}
	if gitErr == nil {
		gitAfter, snapshotErr := captureGitStatus(ctx, root, run)
		if snapshotErr != nil {
			recorder.Fail("确认源码未被验证改写", snapshotErr)
		} else if err := toolkit.CompareSnapshots("源码工作区", gitBefore, gitAfter); err != nil {
			recorder.Fail("确认源码未被验证改写", err)
		} else {
			recorder.Pass("确认源码未被验证改写", "验证只在本次隔离目录产生运行内容")
		}
	}
	return recorder.Finish(run.Evidence, run.DisposableDirectories())
}

func runScenarios(ctx context.Context, root string, run *toolkit.VerificationRun, recorder *toolkit.VerificationRecorder, fixture fixture) {
	steps := []scenarioStep{
		{"输出中间省略", func() error { return scenarioElidedOutput(ctx, fixture) }},
		{"一万条更新上限", func() error { return scenarioUpdateFlood(ctx, fixture) }},
		{"进程树终止出口", func() error { return scenarioTreeTermination(ctx, fixture) }},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			recorder.Fail(step.name, err)
		} else {
			recorder.Pass(step.name, "断言全部成立")
		}
	}
}

type scenarioStep struct {
	name string
	run  func() error
}

// prepareRun 在给定运行目录内建立本次验证的标准资料目录。
// 运行目录由入口决定（缺省是仓库内的专属临时目录），工具不再依赖外部外壳。
func prepareRun(repositoryRoot string, runRoot string) (*toolkit.VerificationRun, error) {
	root, err := toolkit.ExistingPlainDirectory(repositoryRoot, "仓库根目录")
	if err != nil {
		return nil, err
	}
	trimmedRunRoot := strings.TrimSpace(runRoot)
	if trimmedRunRoot == "" {
		return nil, fmt.Errorf("验证运行目录不能为空")
	}
	absoluteRunRoot, err := filepath.Abs(trimmedRunRoot)
	if err != nil {
		return nil, fmt.Errorf("解析验证运行目录失败：%w", err)
	}
	if toolkit.SamePath(root, absoluteRunRoot) {
		return nil, fmt.Errorf("验证运行目录不能是仓库根目录")
	}
	if err := toolkit.EnsurePlainDirectoryPath(root, absoluteRunRoot, "验证运行目录"); err != nil {
		return nil, err
	}
	run := &toolkit.VerificationRun{
		RepositoryRoot: root,
		Root:           absoluteRunRoot,
		Inputs:         filepath.Join(absoluteRunRoot, "inputs"),
		Workspace:      filepath.Join(absoluteRunRoot, "workspace"),
		Environment:    filepath.Join(absoluteRunRoot, "environment"),
		Work:           filepath.Join(absoluteRunRoot, "work"),
		Temp:           filepath.Join(absoluteRunRoot, "temp"),
		Cache:          filepath.Join(absoluteRunRoot, "cache"),
		Evidence:       filepath.Join(absoluteRunRoot, "evidence"),
	}
	for _, directory := range []string{
		run.Inputs,
		run.Workspace,
		run.Environment,
		run.Work,
		run.Temp,
		run.Cache,
		run.Evidence,
	} {
		if err := toolkit.EnsurePlainDirectoryPath(root, directory, "验证运行资料目录"); err != nil {
			return nil, err
		}
	}
	return run, nil
}

// prepareAnalyzer 把命令安全分析器构建到本次现场的工具体内，
// 使验证不依赖本机既有的开发运行位，退出即随运行目录一并清理。
// Windows 工具链对超长路径敏感，构建产物落在系统临时区（短路径），复制后立即整体清理。
func prepareAnalyzer(ctx context.Context, root string, run *toolkit.VerificationRun) error {
	targetDir, err := os.MkdirTemp("", "verify-command-limit-cargo-*")
	if err != nil {
		return fmt.Errorf("创建分析器构建目录失败：%w", err)
	}
	defer func() { _ = os.RemoveAll(targetDir) }()
	manifest := filepath.Join(root, "tools", "shell_command", "analyzer", "Cargo.toml")
	cmd := exec.CommandContext(ctx, "cargo", "build", "--locked", "--manifest-path", manifest)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CARGO_TARGET_DIR="+targetDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cargo build 失败：%w", err)
	}
	analyzerName := "command-analyzer" + executableExtension()
	analyzerDir := filepath.Join(run.Work, "tool", "analyzer")
	if err := os.MkdirAll(analyzerDir, 0o755); err != nil {
		return fmt.Errorf("建立分析器目录失败：%w", err)
	}
	if err := copyFile(filepath.Join(targetDir, "debug", analyzerName), filepath.Join(analyzerDir, analyzerName)); err != nil {
		return fmt.Errorf("落位命令安全分析器失败：%w", err)
	}
	return nil
}

// copyFile 复制文件内容到目标路径。
func copyFile(source string, target string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	mode := os.FileMode(0o644)
	if info.Mode()&0o111 != 0 {
		mode = 0o755
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

type fixture struct {
	root     string
	shellExe string
}

func executableExtension() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}
