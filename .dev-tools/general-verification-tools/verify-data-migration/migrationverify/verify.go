// Package migrationverify 是阶段六数据迁移验证的场景编排。
package migrationverify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"devtools/common/instclient"
	"devtools/common/toolkit"
	"eucli-box/pkg/datapaths"
)

const (
	toolName            = "verify-data-migration"
	boxReadyMark        = "is ready"
	verifyProfile       = "verify"
	migrationKey        = "migration-verify-key"
	harnessTarget       = "1.2.0"
	harnessPackage      = "devtools/general-verification-tools/verify-data-migration/migrationverify/migrationharness"
	processFileName     = "process.json"
	backupDirectoryName = "backup"
)

var statusVocabulary = []string{"data-unchanged", "migrated", "recovered", "recovery-failed"}

// checkSummary 逐项记录验证结果并输出简短摘要。
type checkSummary struct {
	passed   int
	failures []error
}

// pass 记录一项通过。
func (s *checkSummary) pass(name string, summary string) {
	s.passed++
	fmt.Printf("[检查] 通过：%s（%s）\n", name, summary)
}

// fail 记录一项失败。
func (s *checkSummary) fail(name string, err error) {
	if err == nil {
		err = errors.New("未知失败")
	}
	s.failures = append(s.failures, fmt.Errorf("%s：%w", name, err))
	fmt.Printf("[检查] 失败：%s（%v）\n", name, err)
}

// finish 输出汇总并返回全部失败；全部通过时返回 nil。
func (s *checkSummary) finish() error {
	if len(s.failures) == 0 {
		fmt.Printf("[汇总] 全部 %d 项检查通过。\n", s.passed)
		return nil
	}
	fmt.Printf("[汇总] %d 项通过，%d 项失败。\n", s.passed, len(s.failures))
	return errors.Join(s.failures...)
}

// Run 执行阶段六数据迁移验证：场景编排、逐项检查、结果摘要。
func Run(ctx context.Context, repositoryRoot string, instBin string) error {
	root, err := filepath.Abs(strings.TrimSpace(repositoryRoot))
	if err != nil {
		return fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	workDir, err := os.MkdirTemp("", "eucli-box-migration-*")
	if err != nil {
		return fmt.Errorf("创建迁移验证临时目录失败：%w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	fmt.Printf("数据迁移验证临时目录：%s\n", workDir)

	summary := &checkSummary{}

	dataBefore, dataErr := toolkit.DirectorySnapshot(filepath.Join(root, "data"))
	if dataErr != nil {
		summary.fail("记录真实数据初始状态", dataErr)
	} else {
		summary.pass("记录真实数据初始状态", "已建立只读完整性快照")
	}
	gitBefore, gitErr := captureGitStatus(root)
	if gitErr != nil {
		summary.fail("记录源码初始状态", gitErr)
	} else {
		summary.pass("记录源码初始状态", "已记录当前工作区状态")
	}

	targetVersion, targetErr := readTargetDataVersion(root)
	if targetErr != nil {
		summary.fail("读取业务端目标数据版本", targetErr)
	} else {
		summary.pass("读取业务端目标数据版本", "目标数据版本 "+targetVersion)
		runVerifiedScenarios(ctx, root, instBin, workDir, summary, targetVersion)
	}

	if dataErr == nil {
		dataAfter, snapshotErr := toolkit.DirectorySnapshot(filepath.Join(root, "data"))
		if snapshotErr != nil {
			summary.fail("确认真实数据未改变", snapshotErr)
		} else if err := toolkit.CompareSnapshots("真实 data 目录", dataBefore, dataAfter); err != nil {
			summary.fail("确认真实数据未改变", err)
		} else {
			summary.pass("确认真实数据未改变", "数据迁移验证未写入真实 data 目录")
		}
	}
	if gitErr == nil {
		gitAfter, snapshotErr := captureGitStatus(root)
		if snapshotErr != nil {
			summary.fail("确认源码未被验证改写", snapshotErr)
		} else if err := toolkit.CompareSnapshots("源码工作区", gitBefore, gitAfter); err != nil {
			summary.fail("确认源码未被验证改写", err)
		} else {
			summary.pass("确认源码未被验证改写", "数据迁移验证只在本次隔离目录产生运行内容")
		}
	}
	return summary.finish()
}

// runVerifiedScenarios 编译业务端与迁移替身程序，编译成功后执行全部场景。
func runVerifiedScenarios(ctx context.Context, root string, instBin string, workDir string, summary *checkSummary, targetVersion string) {
	boxExe, cleanupBox, err := instclient.BuildTempBox(root, toolName)
	if err != nil {
		summary.fail("构建准备", err)
		return
	}
	defer cleanupBox()

	harnessPath, err := buildHarness(ctx, root, workDir)
	if err != nil {
		summary.fail("构建准备", err)
		return
	}
	summary.pass("构建准备", "业务端与迁移替身程序已编译")
	runScenarios(ctx, root, instBin, workDir, summary, boxExe, harnessPath, targetVersion)
}

// buildHarness 把迁移替身程序编译到本次专属临时目录。
func buildHarness(ctx context.Context, root string, workDir string) (string, error) {
	harnessName := "migrationharness"
	if runtime.GOOS == "windows" {
		harnessName += ".exe"
	}
	harnessPath := filepath.Join(workDir, harnessName)
	command := exec.CommandContext(ctx, "go", "build", "-o", harnessPath, harnessPackage)
	command.Dir = root
	command.Env = os.Environ()
	var stderr bytes.Buffer
	command.Stdout = &stderr
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("编译迁移替身程序失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	info, err := os.Stat(harnessPath)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("迁移替身程序可执行文件无效")
	}
	return harnessPath, nil
}

// captureGitStatus 读取源码工作区的完整状态。
func captureGitStatus(root string) (string, error) {
	command := exec.Command("git", "status", "--porcelain=v1", "--untracked-files=all")
	command.Dir = root
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("读取源码状态失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	return strings.ReplaceAll(stdout.String(), "\r\n", "\n"), nil
}

// readTargetDataVersion 读取业务端发布资料声明的目标数据版本。
func readTargetDataVersion(root string) (string, error) {
	payload, err := os.ReadFile(filepath.Join(root, "internal", "boxrelease", "release.json"))
	if err != nil {
		return "", fmt.Errorf("读取业务端发布资料失败：%w", err)
	}
	var release struct {
		DataVersion string `json:"dataVersion"`
	}
	if err := json.Unmarshal(payload, &release); err != nil {
		return "", fmt.Errorf("解析业务端发布资料失败：%w", err)
	}
	if strings.TrimSpace(release.DataVersion) == "" {
		return "", fmt.Errorf("业务端发布资料缺少 dataVersion")
	}
	return release.DataVersion, nil
}

// runScenarios 依次执行全部迁移场景；每个场景是逐项检查中的一项。
func runScenarios(ctx context.Context, root string, instBin string, workDir string, summary *checkSummary, boxExe string, harnessPath string, targetVersion string) {
	scenarios := []struct {
		name string
		run  func() error
	}{
		{"首装", func() error { return scenarioInitialInstall(root, instBin, boxExe, targetVersion) }},
		{"无迁移", func() error { return scenarioNoMigration(root, instBin, boxExe, targetVersion) }},
		{"连续迁移", func() error { return scenarioContinuousMigration(ctx, workDir, harnessPath) }},
		{"缺少步骤", func() error { return scenarioMissingStep(ctx, workDir, harnessPath) }},
		{"步骤执行失败", func() error { return scenarioStepFailure(ctx, workDir, harnessPath) }},
		{"步骤核对失败", func() error { return scenarioVerifyFailure(ctx, workDir, harnessPath) }},
		{"中断恢复", func() error { return scenarioCrashRecovery(ctx, workDir, harnessPath) }},
		{"恢复失败", func() error { return scenarioRecoveryFailure(ctx, workDir, harnessPath) }},
		{"版本过高", func() error { return scenarioVersionTooHigh(root, instBin, boxExe) }},
		{"边界检查", func() error { return scenarioBoundaryChecks(workDir) }},
	}
	for _, scenario := range scenarios {
		if err := scenario.run(); err != nil {
			summary.fail(scenario.name, err)
		} else {
			summary.pass(scenario.name, "场景断言全部成立")
		}
	}
}

// ---------- 真实业务端场景 ----------

// leaseOptions 构造命名租约的申请与启动参数，保证两阶段使用一致的画像与变量。
func leaseOptions(root string, instBin string, leaseName string, boxExe string) instclient.UpOptions {
	return instclient.UpOptions{
		InstBin:  instBin,
		RepoRoot: root,
		Profile:  verifyProfile,
		Name:     leaseName,
		Vars: map[string]string{
			"box_exe": boxExe,
			"key":     migrationKey,
		},
	}
}

// newLeaseName 生成带场景标记的唯一租约名。
func newLeaseName(tag string) string {
	return fmt.Sprintf("mig-%s-%d", tag, time.Now().UnixNano())
}

// runWithNamedLease 申请命名租约，执行场景回调，并保证结束后无条件释放租约；
// 释放失败与场景失败一并上报。
func runWithNamedLease(root string, instBin string, tag string, boxExe string, scenario func(leaseName string, lease instclient.LeaseRecord) error) (err error) {
	leaseName := newLeaseName(tag)
	lease, err := instclient.LeaseAcquire(leaseOptions(root, instBin, leaseName, boxExe))
	if err != nil {
		return err
	}
	defer func() {
		if releaseErr := instclient.LeaseRelease(instBin, leaseName, false); releaseErr != nil {
			err = errors.Join(err, releaseErr)
		}
	}()
	return scenario(leaseName, lease)
}

// upLease 用同一命名租约启动业务端并等待 ready。
func upLease(root string, instBin string, leaseName string, boxExe string) error {
	_, err := instclient.Up(leaseOptions(root, instBin, leaseName, boxExe))
	return err
}

// downLease 停止业务端并要求零污染报告为 clean；命名租约的数据目录保留供断言。
func downLease(instBin string, leaseName string) error {
	result, err := instclient.Down(instBin, leaseName, false)
	if err != nil {
		return err
	}
	if result.ProtectReport == nil || !result.ProtectReport.Clean {
		return fmt.Errorf("停止实例 %s 后未取得零污染报告", leaseName)
	}
	return nil
}

// scenarioInitialInstall 首装：命名租约启动、停机、保留数据目录后断言首装结果。
func scenarioInitialInstall(root string, instBin string, boxExe string, targetVersion string) error {
	return runWithNamedLease(root, instBin, "initial", boxExe, func(leaseName string, lease instclient.LeaseRecord) error {
		if err := upLease(root, instBin, leaseName, boxExe); err != nil {
			return err
		}
		if err := downLease(instBin, leaseName); err != nil {
			return err
		}
		version, err := readDataVersion(lease.Dirs.Data)
		if err != nil {
			return err
		}
		if version != targetVersion {
			return fmt.Errorf("首装后数据版本 = %s，期望 %s", version, targetVersion)
		}
		status, err := readMigrationStatus(lease.Dirs.Data)
		if err != nil {
			return err
		}
		if status.Outcome != "data-unchanged" || !status.Completed {
			return fmt.Errorf("首装状态记录 = %#v", status)
		}
		return nil
	})
}

// scenarioNoMigration 无迁移：预置目标版本与样例文件，断言启动停机后原样保留。
func scenarioNoMigration(root string, instBin string, boxExe string, targetVersion string) error {
	return runWithNamedLease(root, instBin, "no-migration", boxExe, func(leaseName string, lease instclient.LeaseRecord) error {
		dataDir := lease.Dirs.Data
		if err := writeDataVersion(dataDir, targetVersion); err != nil {
			return err
		}
		sample := filepath.Join(dataDir, "sessions", "keep.json")
		if err := os.MkdirAll(filepath.Dir(sample), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(sample, []byte(`{"keep":true}`+"\n"), 0o644); err != nil {
			return err
		}
		versionBefore, err := os.ReadFile(datapaths.VersionFile(dataDir))
		if err != nil {
			return err
		}
		if err := upLease(root, instBin, leaseName, boxExe); err != nil {
			return err
		}
		if err := downLease(instBin, leaseName); err != nil {
			return err
		}
		versionAfter, err := os.ReadFile(datapaths.VersionFile(dataDir))
		if err != nil {
			return err
		}
		if !bytes.Equal(versionBefore, versionAfter) {
			return fmt.Errorf("无迁移场景中 version.json 被改写")
		}
		sampleAfter, err := os.ReadFile(sample)
		if err != nil {
			return err
		}
		if string(sampleAfter) != `{"keep":true}`+"\n" {
			return fmt.Errorf("无迁移场景中样例文件被改写")
		}
		status, err := readMigrationStatus(dataDir)
		if err != nil {
			return err
		}
		if status.Outcome != "data-unchanged" || !status.Completed {
			return fmt.Errorf("无迁移状态记录 = %#v", status)
		}
		return nil
	})
}

// scenarioVersionTooHigh 版本过高：启动必须明确失败，且不写迁移状态记录。
func scenarioVersionTooHigh(root string, instBin string, boxExe string) error {
	return runWithNamedLease(root, instBin, "too-high", boxExe, func(leaseName string, lease instclient.LeaseRecord) error {
		dataDir := lease.Dirs.Data
		if err := writeDataVersion(dataDir, "2.0.0"); err != nil {
			return err
		}
		_, upErr := instclient.Up(leaseOptions(root, instBin, leaseName, boxExe))
		if upErr == nil {
			return fmt.Errorf("版本过高场景业务端正常启动，期望明确拒绝")
		}
		if !strings.Contains(upErr.Error(), "数据迁移准备失败") {
			return fmt.Errorf("版本过高场景错误缺少明确拒绝信息：%w", upErr)
		}
		if containsReadyMark(upErr.Error()) {
			return fmt.Errorf("版本过高场景业务端进入了 ready")
		}
		statusPath := filepath.Join(filepath.Dir(dataDir), "data.migration", "status.json")
		if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
			return fmt.Errorf("版本过高场景不应写状态记录")
		}
		return nil
	})
}

// containsReadyMark 判断业务端日志摘要是否已经进入 ready。
func containsReadyMark(content string) bool {
	return strings.Contains(content, boxReadyMark)
}

// ---------- 迁移替身场景 ----------

type harnessResult struct {
	stdout   string
	stderr   string
	exitCode int
}

// caseDataDir 返回替身场景在本次临时工作目录内的数据目录。
func caseDataDir(workDir string, caseName string) string {
	return filepath.Join(workDir, "cases", caseName, "data")
}

func runHarness(ctx context.Context, workDir string, harnessPath string, dataDir string, extraArgs ...string) (harnessResult, error) {
	args := append([]string{"-data-dir", dataDir, "-target", harnessTarget}, extraArgs...)
	command := exec.CommandContext(ctx, harnessPath, args...)
	command.Dir = workDir
	command.Env = os.Environ()
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	runErr := command.Run()
	result := harnessResult{stdout: stdout.String(), stderr: stderr.String(), exitCode: 0}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			result.exitCode = exitErr.ExitCode()
		} else {
			return result, fmt.Errorf("运行迁移替身失败：%w", runErr)
		}
	}
	return result, nil
}

func scenarioContinuousMigration(ctx context.Context, workDir string, harnessPath string) error {
	dataDir := caseDataDir(workDir, "case-migrate")
	if err := seedHarnessData(dataDir, "1.0.0"); err != nil {
		return err
	}
	result, err := runHarness(ctx, workDir, harnessPath, dataDir, "-chain", "ok")
	if err != nil {
		return err
	}
	if result.exitCode != 0 {
		return fmt.Errorf("连续迁移退出码 = %d：%s", result.exitCode, result.stderr)
	}
	if !strings.Contains(result.stdout, `"state":"migrated"`) {
		return fmt.Errorf("连续迁移结果 = %q", result.stdout)
	}
	version, err := readDataVersion(dataDir)
	if err != nil {
		return err
	}
	if version != harnessTarget {
		return fmt.Errorf("连续迁移后数据版本 = %s，期望 %s", version, harnessTarget)
	}
	count, err := readCounter(dataDir)
	if err != nil {
		return fmt.Errorf("连续迁移后读取 counter 失败：%w", err)
	}
	if count != 2 {
		return fmt.Errorf("连续迁移后 counter = %d，期望 2", count)
	}
	stamp, err := readStamp(dataDir)
	if err != nil {
		return fmt.Errorf("连续迁移后读取 stamp 失败：%w", err)
	}
	if stamp != "1.2.0" {
		return fmt.Errorf("连续迁移后 stamp = %q，期望 1.2.0", stamp)
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		return err
	}
	if status.Outcome != "migrated" || !status.Completed || status.FromVersion != "1.0.0" || status.TargetVersion != harnessTarget {
		return fmt.Errorf("连续迁移状态记录 = %#v", status)
	}
	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	if _, err := os.Stat(filepath.Join(workspaceDir, processFileName)); !os.IsNotExist(err) {
		return fmt.Errorf("连续迁移后 process.json 未清理")
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, backupDirectoryName)); !os.IsNotExist(err) {
		return fmt.Errorf("连续迁移后 backup 未清理")
	}
	return nil
}

func scenarioMissingStep(ctx context.Context, workDir string, harnessPath string) error {
	dataDir := caseDataDir(workDir, "case-gap")
	if err := seedHarnessData(dataDir, "1.0.0"); err != nil {
		return err
	}
	before, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	result, err := runHarness(ctx, workDir, harnessPath, dataDir, "-chain", "gap")
	if err != nil {
		return err
	}
	if result.exitCode == 0 {
		return fmt.Errorf("缺少步骤场景退出码 = 0，期望非零")
	}
	if !strings.Contains(result.stderr, "migration.step_missing") {
		return fmt.Errorf("缺少步骤场景未报告 step_missing：%s", result.stderr)
	}
	after, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	if err := toolkit.CompareSnapshots("缺少步骤场景数据目录", before, after); err != nil {
		return err
	}
	return nil
}

func scenarioStepFailure(ctx context.Context, workDir string, harnessPath string) error {
	return runRecoveredScenario(ctx, workDir, harnessPath, "case-step-failure", "-chain", "ok", "-fail-at", "2")
}

func scenarioVerifyFailure(ctx context.Context, workDir string, harnessPath string) error {
	return runRecoveredScenario(ctx, workDir, harnessPath, "case-verify-failure", "-chain", "ok", "-verify-fail-at", "2")
}

func runRecoveredScenario(ctx context.Context, workDir string, harnessPath string, caseName string, args ...string) error {
	dataDir := caseDataDir(workDir, caseName)
	if err := seedHarnessData(dataDir, "1.0.0"); err != nil {
		return err
	}
	before, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	result, err := runHarness(ctx, workDir, harnessPath, dataDir, args...)
	if err != nil {
		return err
	}
	if result.exitCode != 0 {
		return fmt.Errorf("替身退出码 = %d：%s", result.exitCode, result.stderr)
	}
	if !strings.Contains(result.stdout, `"state":"recovered"`) {
		return fmt.Errorf("替身结果 = %q", result.stdout)
	}
	version, err := readDataVersion(dataDir)
	if err != nil {
		return err
	}
	if version != "1.0.0" {
		return fmt.Errorf("恢复后数据版本 = %s，期望 1.0.0", version)
	}
	after, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	if err := toolkit.CompareSnapshots("恢复后数据目录", before, after); err != nil {
		return err
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		return err
	}
	if status.Outcome != "recovered" || !status.Completed {
		return fmt.Errorf("恢复状态记录 = %#v", status)
	}
	return nil
}

func scenarioCrashRecovery(ctx context.Context, workDir string, harnessPath string) error {
	dataDir := caseDataDir(workDir, "case-crash")
	if err := seedHarnessData(dataDir, "1.0.0"); err != nil {
		return err
	}
	before, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	crashResult, err := runHarness(ctx, workDir, harnessPath, dataDir, "-chain", "ok", "-crash-at", "2")
	if err != nil {
		return err
	}
	if crashResult.exitCode != 17 {
		return fmt.Errorf("中断替身退出码 = %d，期望 17", crashResult.exitCode)
	}
	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	if _, err := os.Stat(filepath.Join(workspaceDir, processFileName)); err != nil {
		return fmt.Errorf("中断后 process.json 缺失：%w", err)
	}
	rerunResult, err := runHarness(ctx, workDir, harnessPath, dataDir, "-chain", "ok")
	if err != nil {
		return err
	}
	if rerunResult.exitCode != 0 {
		return fmt.Errorf("中断后重跑退出码 = %d：%s", rerunResult.exitCode, rerunResult.stderr)
	}
	if !strings.Contains(rerunResult.stdout, `"state":"recovered"`) {
		return fmt.Errorf("中断恢复结果 = %q", rerunResult.stdout)
	}
	version, err := readDataVersion(dataDir)
	if err != nil {
		return err
	}
	if version != "1.0.0" {
		return fmt.Errorf("中断恢复后数据版本 = %s，期望 1.0.0", version)
	}
	after, err := toolkit.DirectorySnapshot(dataDir)
	if err != nil {
		return err
	}
	if err := toolkit.CompareSnapshots("中断恢复后数据目录", before, after); err != nil {
		return err
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		return err
	}
	if status.Outcome != "recovered" {
		return fmt.Errorf("中断恢复状态记录 = %#v", status)
	}
	return nil
}

func scenarioRecoveryFailure(ctx context.Context, workDir string, harnessPath string) error {
	dataDir := caseDataDir(workDir, "case-recovery-failure")
	if err := seedHarnessData(dataDir, "1.0.0"); err != nil {
		return err
	}
	result, err := runHarness(ctx, workDir, harnessPath, dataDir, "-chain", "ok", "-fail-at", "2", "-corrupt-backup")
	if err != nil {
		return err
	}
	if result.exitCode == 0 {
		return fmt.Errorf("恢复失败场景退出码 = 0，期望非零")
	}
	if !strings.Contains(result.stderr, "migration.recovery_failed") {
		return fmt.Errorf("恢复失败场景未报告 recovery_failed：%s", result.stderr)
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		return err
	}
	if status.Outcome != "recovery-failed" {
		return fmt.Errorf("恢复失败状态记录 = %#v", status)
	}
	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	if _, err := os.Stat(filepath.Join(workspaceDir, processFileName)); err != nil {
		return fmt.Errorf("恢复失败后 process.json 未保留：%w", err)
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, backupDirectoryName)); err != nil {
		return fmt.Errorf("恢复失败后备份目录未保留：%w", err)
	}
	version, err := readDataVersion(dataDir)
	if err != nil {
		return err
	}
	if version != "1.1.0" {
		return fmt.Errorf("恢复失败现场数据版本 = %s，期望保持第一步后的 1.1.0", version)
	}
	return nil
}

func scenarioBoundaryChecks(workDir string) error {
	for _, caseName := range []string{"case-migrate", "case-step-failure", "case-verify-failure", "case-crash", "case-recovery-failure"} {
		dataDir := caseDataDir(workDir, caseName)
		workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
		if filepath.Dir(workspaceDir) != filepath.Dir(dataDir) || filepath.Base(workspaceDir) != "data.migration" {
			return fmt.Errorf("替身工作区不是数据目录兄弟目录：%s", workspaceDir)
		}
		if toolkit.PathWithin(dataDir, workspaceDir) {
			return fmt.Errorf("替身工作区进入了活动数据目录内部：%s", workspaceDir)
		}
		if !toolkit.PathWithin(workDir, workspaceDir) {
			return fmt.Errorf("替身工作区越过验证运行目录：%s", workspaceDir)
		}
		status, err := readMigrationStatus(dataDir)
		if err != nil {
			return err
		}
		if !containsString(statusVocabulary, status.Outcome) {
			return fmt.Errorf("状态记录 outcome = %q 不在四态词表中", status.Outcome)
		}
	}
	return nil
}

// ---------- 数据断言辅助 ----------

type migrationStatusRecord struct {
	Outcome            string `json:"outcome"`
	FromVersion        string `json:"fromVersion"`
	TargetVersion      string `json:"targetVersion"`
	CurrentDataVersion string `json:"currentDataVersion"`
	Completed          bool   `json:"completed"`
}

func readMigrationStatus(dataDir string) (migrationStatusRecord, error) {
	statusPath := filepath.Join(filepath.Dir(dataDir), "data.migration", "status.json")
	payload, err := os.ReadFile(statusPath)
	if err != nil {
		return migrationStatusRecord{}, fmt.Errorf("读取状态记录失败：%w", err)
	}
	var record migrationStatusRecord
	if err := json.Unmarshal(payload, &record); err != nil {
		return migrationStatusRecord{}, fmt.Errorf("解析状态记录失败：%w", err)
	}
	return record, nil
}

func readDataVersion(dataDir string) (string, error) {
	payload, err := os.ReadFile(datapaths.VersionFile(dataDir))
	if err != nil {
		return "", fmt.Errorf("读取数据版本失败：%w", err)
	}
	var version struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(payload, &version); err != nil {
		return "", fmt.Errorf("解析数据版本失败：%w", err)
	}
	return version.Version, nil
}

// writeDataVersion 预置数据版本事实文件。
func writeDataVersion(dataDir string, version string) error {
	metaDir := datapaths.MetaDir(dataDir)
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	versionPayload := fmt.Sprintf("{\n  \"version\": %q,\n  \"createdAt\": %q,\n  \"updatedAt\": %q\n}\n", version, now, now)
	return os.WriteFile(datapaths.VersionFile(dataDir), []byte(versionPayload), 0o644)
}

func seedHarnessData(dataDir string, version string) error {
	if err := writeDataVersion(dataDir, version); err != nil {
		return err
	}
	counterPayload := "{\n  \"count\": 0\n}\n"
	return os.WriteFile(filepath.Join(datapaths.MetaDir(dataDir), "counter.json"), []byte(counterPayload), 0o644)
}

func readCounter(dataDir string) (int, error) {
	payload, err := os.ReadFile(filepath.Join(datapaths.MetaDir(dataDir), "counter.json"))
	if err != nil {
		return 0, err
	}
	var value struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(payload, &value); err != nil {
		return 0, err
	}
	return value.Count, nil
}

func readStamp(dataDir string) (string, error) {
	payload, err := os.ReadFile(filepath.Join(datapaths.MetaDir(dataDir), "stamp.json"))
	if err != nil {
		return "", err
	}
	var value struct {
		Stamp string `json:"stamp"`
	}
	if err := json.Unmarshal(payload, &value); err != nil {
		return "", err
	}
	return value.Stamp, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
