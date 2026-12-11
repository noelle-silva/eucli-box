package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"devtools/common/instclient"
	"devtools/common/toolkit"
	"devtools/eucli-mock-llm/engine"
	"devtools/eucli-mock-llm/scenarios"
	"devtools/eucli-mock-llm/server"
)

const (
	// toolName 是本验证原子的稳定标识，同时用作编译临时目录前缀。
	toolName = "verify-api-relay"
	// leaseProfile 是与 launch/eucli-inst.toml 对齐的命名租约画像。
	leaseProfile = "api_relay"
	// apiPortName 是租约分配的直连管理端口名。
	apiPortName = "api"
	// longTermPortName 是租约额外分配的长期端口名。
	longTermPortName = "long_term"

	// directKey 是网关直连管理密钥。
	directKey = "api-relay-verify-direct-key"
	// mockOpenAIKey 是仿真上游 OpenAI 协议的校验密钥；故障节点同样使用它。
	mockOpenAIKey = "mock-openai-upstream-key"
	// mockAnthropicKey 是仿真上游 Anthropic 协议的校验密钥。
	mockAnthropicKey = "mock-anthropic-upstream-key"

	// relayKeyName 是验收创建的中转密钥名称。
	relayKeyName = "inst-relay-key"
	// tempBusinessKeyName 是身份隔离验收临时创建的长期 Key 名称。
	tempBusinessKeyName = "inst-temp-business-key"
	// longTermPortLabel 是验收创建的长期端口名称。
	longTermPortLabel = "inst-long-term"

	// mockOpenAIModel 是 OpenAI 上游供应商暴露的模型 ID。
	mockOpenAIModel = "mock-gpt"
	// mockAnthropicModel 是 Anthropic 上游供应商暴露的模型 ID。
	mockAnthropicModel = "mock-claude"
	// mockFailModel 是故障节点暴露的模型 ID。
	mockFailModel = "fail-primary"
	// mockFailSourceModel 是故障节点实际发往上游的模型名。
	mockFailSourceModel = "mock-fail-primary"

	// routingGroupName 是跨协议路由模型组的名称。
	routingGroupName = "routing"
	// routingModelName 是路由模型组对外暴露的模型 ID。
	routingModelName = "assistant"
	// fallbackGroupName 是故障兜底模型组的名称。
	fallbackGroupName = "fallback"
	// fallbackModelName 是兜底模型组对外暴露的模型 ID。
	fallbackModelName = "auto"

	// mockImageBase64 是 1×1 PNG 的 base64 内容，用于多模态链路验收。
	mockImageBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
)

// verifier 汇总一次完整验收所需的运行现场与断言状态。
type verifier struct {
	ctx      context.Context
	root     string
	instBin  string
	summary  *checkSummary
	mock     *server.RunningServer
	boxExe   string
	cleanBox func()

	leaseName       string
	leaseAcquired   bool
	leaseReleased   bool
	instanceRunning bool

	apiPort      int
	longTermPort int
	direct       *directClient
	directRelay  *relayClient
	longTerm     *relayClient

	relayKeyID     string
	relayPlainKey  string
	longTermPortID string
	relayReady     bool

	dataBefore    string
	dataBeforeErr error
	gitBefore     string
	gitBeforeErr  error
}

// verify 建立验证现场并返回全部检查结果。
func verify(ctx context.Context, opts options, out io.Writer) error {
	v := &verifier{
		ctx:     ctx,
		root:    opts.root,
		instBin: opts.instBin,
		summary: newCheckSummary(out),
	}
	v.run()
	return v.summary.finish()
}

// run 编排准备、Phase 1、Phase 2 与收尾；任何返回路径都保证租约被回收。
func (v *verifier) run() {
	defer v.cleanupLease()
	defer v.finalize()

	v.runCheck("记录真实数据初始状态", v.snapshotData)
	v.runCheck("记录源码初始状态", v.snapshotGit)
	if !v.runCheck("构建真实业务端", v.buildBox) {
		return
	}
	defer v.cleanupBox()
	if !v.runCheck("启动双协议仿真上游", v.startMockUpstream) {
		return
	}
	defer v.closeMockUpstream()
	if !v.runCheck("申请命名租约", v.acquireLease) {
		return
	}
	if !v.runCheck("启动真实业务端", v.upInstance) {
		return
	}

	v.runPhaseOne()
	v.runPhaseTwo()
}

// runCheck 执行一项检查并记录通过或失败，返回是否通过。
func (v *verifier) runCheck(name string, check func() (string, error)) bool {
	detail, err := check()
	if err != nil {
		v.summary.fail(name, err)
		return false
	}
	v.summary.pass(name, detail)
	return true
}

// runConditionalCheck 在初始状态可用时执行检查。
func (v *verifier) runConditionalCheck(name string, enabled bool, check func() (string, error)) bool {
	if !enabled {
		return false
	}
	return v.runCheck(name, check)
}

// snapshotData 记录仓库真实 data 目录的完整性快照。
func (v *verifier) snapshotData() (string, error) {
	snapshot, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
	if err != nil {
		v.dataBeforeErr = err
		return "", fmt.Errorf("建立真实 data 目录快照失败：%w", err)
	}
	v.dataBefore = snapshot
	return "已建立只读完整性快照", nil
}

// snapshotGit 记录源码工作区的完整状态。
func (v *verifier) snapshotGit() (string, error) {
	status, err := captureGitStatus(v.root)
	if err != nil {
		v.gitBeforeErr = err
		return "", err
	}
	v.gitBefore = status
	return "已记录当前工作区状态", nil
}

// buildBox 编译当前源码的真实 eucli-box.exe，并在验证结束后清理临时目录。
func (v *verifier) buildBox() (string, error) {
	boxExe, cleanup, err := instclient.BuildTempBox(v.root, toolName)
	if err != nil {
		return "", err
	}
	v.boxExe = boxExe
	v.cleanBox = cleanup
	return "已编译当前源码的 eucli-box.exe", nil
}

// cleanupBox 清理本次编译的临时产物。
func (v *verifier) cleanupBox() {
	if v.cleanBox == nil {
		return
	}
	v.cleanBox()
	v.cleanBox = nil
}

// startMockUpstream 在进程内启动真实 HTTP/SSE 双协议仿真上游。
func (v *verifier) startMockUpstream() (string, error) {
	mockEngine, err := engine.New(scenarios.DefaultModels(), scenarios.Builtin())
	if err != nil {
		return "", fmt.Errorf("构造仿真上游引擎失败：%w", err)
	}
	running, err := server.Start("127.0.0.1:0", server.Config{
		Engine:       mockEngine,
		OpenAIKey:    mockOpenAIKey,
		AnthropicKey: mockAnthropicKey,
	})
	if err != nil {
		return "", fmt.Errorf("启动仿真上游失败：%w", err)
	}
	v.mock = running
	return "OpenAI 与 Anthropic 双协议监听 " + running.Addr, nil
}

// closeMockUpstream 优雅关闭仿真上游。
func (v *verifier) closeMockUpstream() {
	if v.mock == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := v.mock.Close(closeCtx); err != nil {
		v.summary.fail("关闭仿真上游", err)
	}
}

// acquireLease 申请本次唯一的命名租约。
func (v *verifier) acquireLease() (string, error) {
	v.leaseName = fmt.Sprintf("api-relay-%d", time.Now().UnixNano())
	if _, err := instclient.LeaseAcquire(v.leaseOptions()); err != nil {
		return "", err
	}
	v.leaseAcquired = true
	return "租约 " + v.leaseName + " 已申请", nil
}

// leaseOptions 构造申请与启动共用的命名租约参数。
func (v *verifier) leaseOptions() instclient.UpOptions {
	return instclient.UpOptions{
		InstBin:  v.instBin,
		RepoRoot: v.root,
		Profile:  leaseProfile,
		Name:     v.leaseName,
		Vars: map[string]string{
			"box_exe": v.boxExe,
			"key":     directKey,
		},
	}
}

// upInstance 用命名租约启动真实业务端并记录分配到的端口。
func (v *verifier) upInstance() (string, error) {
	lease, err := instclient.Up(v.leaseOptions())
	if err != nil {
		return "", err
	}
	v.instanceRunning = true
	if err := v.applyLeasePorts(lease); err != nil {
		return "", err
	}
	if err := v.waitDirectReady(); err != nil {
		return "", err
	}
	return fmt.Sprintf("api=%d long_term=%d", v.apiPort, v.longTermPort), nil
}

// waitDirectReady 等待管理接口真正可用。
// eucli-inst 的日志就绪探针会读到租约日志中的历史 is ready 行，
// 因此重启场景必须以真实 HTTP 可用作为就绪判据。
func (v *verifier) waitDirectReady() error {
	err := waitForCondition(v.ctx, 60*time.Second, 100*time.Millisecond, func() (bool, error) {
		result, requestErr := v.direct.request(v.ctx, http.MethodGet, "/api/access/relay-keys", nil)
		if requestErr != nil {
			return false, errConditionPending
		}
		return result.Status == http.StatusOK, nil
	})
	if err != nil {
		return fmt.Errorf("等待业务端管理接口就绪失败：%w", err)
	}
	return nil
}

// applyLeasePorts 校验租约端口并重建直连客户端；中转客户端在密钥创建后惰性建立。
func (v *verifier) applyLeasePorts(lease instclient.LeaseRecord) error {
	apiPort, ok := lease.Ports[apiPortName]
	if !ok {
		return fmt.Errorf("租约缺少 %s 端口", apiPortName)
	}
	longTermPort, ok := lease.Ports[longTermPortName]
	if !ok {
		return fmt.Errorf("租约缺少 %s 端口", longTermPortName)
	}
	direct, err := newDirectClient(apiPort, directKey)
	if err != nil {
		return err
	}
	v.apiPort = apiPort
	v.longTermPort = longTermPort
	v.direct = direct
	v.longTerm = nil
	v.directRelay = nil
	return nil
}

// cleanupLease 是异常路径的兜底收尾：无条件停止实例并释放租约。
func (v *verifier) cleanupLease() {
	if !v.leaseAcquired || v.leaseReleased {
		return
	}
	if _, err := instclient.Down(v.instBin, v.leaseName, false); err != nil {
		v.summary.fail("异常收尾：停止实例", err)
	}
	v.instanceRunning = false
	if err := instclient.LeaseRelease(v.instBin, v.leaseName, true); err != nil {
		v.summary.fail("异常收尾：释放租约", err)
		return
	}
	v.leaseReleased = true
}

// runPhaseOne 执行首次冷启动真实进程的全功能验收。
func (v *verifier) runPhaseOne() {
	v.runCheck("配置请求留痕", v.checkRequestRecordConfig)
	v.runCheck("配置供应商", v.checkProviders)
	v.runCheck("配置模型组", v.checkModelGroups)
	v.runCheck("访问身份初始为空", v.checkInitialAccessEmpty)
	v.runCheck("添加长期端口", v.checkAddPersistentPort)
	v.runCheck("无 Key 时拒绝启用长期端口", v.checkEnableWithoutKeyRejected)
	v.runCheck("创建中转密钥并 DPAPI 回读", v.checkCreateRelayKey)
	v.runCheck("仅凭中转密钥启用长期端口", v.checkEnableLongTermPort)
	v.runCheck("业务长期 Key 与中转端点隔离", v.checkBusinessKeyIsolation)
	v.runCheck("直连管理 Key 与中转端点隔离", v.checkDirectKeyIsolation)
	v.runCheck("缺失与错误 Key 的原生错误格式", v.checkRelayAuthErrorFormats)
	v.runCheck("中转密钥无权访问管理路由", v.checkRelayKeyCannotManage)
	v.runCheck("OpenAI 模型目录", v.checkOpenAIModelCatalog)
	v.runCheck("Anthropic 模型目录", v.checkAnthropicModelCatalog)
	v.runCheck("OpenAI→OpenAI 基础非流式", v.checkOpenAIBasic)
	v.runCheck("OpenAI→OpenAI 流式高频", v.checkOpenAIStreamFast)
	v.runCheck("OpenAI→OpenAI 推理", v.checkOpenAIReasoning)
	v.runCheck("Anthropic→Anthropic 基础非流式", v.checkAnthropicBasic)
	v.runCheck("Anthropic→Anthropic 流式事件序列", v.checkAnthropicStreamFast)
	v.runCheck("Anthropic→Anthropic 加密思考块", v.checkAnthropicRedactedThinking)
	v.runCheck("OpenAI 客户端→Anthropic 上游多模态", v.checkOpenAIToAnthropicMultimodal)
	v.runCheck("OpenAI 客户端→Anthropic 上游推理流式", v.checkOpenAIToAnthropicReasoning)
	v.runCheck("OpenAI 客户端→Anthropic 上游多轮工具闭环", v.checkOpenAIToAnthropicToolChain)
	v.runCheck("Anthropic 客户端→OpenAI 上游多模态", v.checkAnthropicToOpenAIMultimodal)
	v.runCheck("Anthropic 客户端→OpenAI 上游推理流式", v.checkAnthropicToOpenAIReasoning)
	v.runCheck("Anthropic 客户端→OpenAI 上游并行工具（非流式）", v.checkAnthropicToOpenAIToolParallel)
	v.runCheck("Anthropic 客户端→OpenAI 上游并行工具（流式）", v.checkAnthropicToOpenAIToolParallelStream)
	v.runCheck("模型组自动故障兜底", v.checkModelGroupFallback)
	v.runCheck("前置 429 错误透传（OpenAI）", v.checkUpstream429OpenAI)
	v.runCheck("前置 429 错误透传（Anthropic）", v.checkUpstream429Anthropic)
	v.runCheck("流式中途错误（OpenAI）", v.checkMidStreamErrorOpenAI)
	v.runCheck("流式中途错误（Anthropic）", v.checkMidStreamErrorAnthropic)
	v.runCheck("请求留痕包含上游调用记录", v.checkRequestRecordsPresent)
	v.runCheck("请求留痕不含明文密钥", v.checkRequestRecordsRedacted)
}

// runPhaseTwo 执行真实进程重启、DPAPI 恢复与在途流式断流验收。
func (v *verifier) runPhaseTwo() {
	v.runCheck("重启前停止实例并保持零污染", v.checkStopBeforeRestart)
	v.runCheck("同一租约重新拉起真实进程", v.checkRestartInstance)
	v.runCheck("重启后中转密钥与 DPAPI 明文恢复", v.checkRelayKeyRestored)
	v.runCheck("重启后长期端口自动恢复监听", v.checkLongTermPortRestored)
	v.runCheck("重启后中转立即可用", v.checkRelayAvailableAfterRestart)
	v.runCheck("停用中转密钥立即断流并取消上游", v.checkDisableCancelsStream)
	v.runCheck("停用、启用与删除中转密钥的访问控制", v.checkRelayKeyAccessControl)
}

// finalize 执行最终停止、租约交还与零污染核对。
func (v *verifier) finalize() {
	if v.leaseAcquired {
		if v.instanceRunning {
			v.runCheck("最终停止实例与零污染检查", v.checkFinalStop)
		}
		v.runCheck("命名租约已交还", v.checkLeaseReleased)
	}
	v.runConditionalCheck("真实 data 目录零污染", v.dataBeforeErr == nil, v.checkDataUnchanged)
	v.runConditionalCheck("源码工作区零改动", v.gitBeforeErr == nil, v.checkGitUnchanged)
}

// checkFinalStop 停止实例并要求零污染报告为 clean。
func (v *verifier) checkFinalStop() (string, error) {
	if err := v.stopInstance(); err != nil {
		return "", err
	}
	return "protect: clean", nil
}

// stopInstance 调用 eucli-inst down 并检查零污染报告。
// 只有停机命令成功返回才把实例标记为已停止；失败时保留状态供收尾重试。
func (v *verifier) stopInstance() error {
	if !v.instanceRunning {
		return nil
	}
	result, err := instclient.Down(v.instBin, v.leaseName, false)
	if err != nil {
		return err
	}
	v.instanceRunning = false
	if result.ProtectReport == nil || !result.ProtectReport.Clean {
		return errors.New("停止实例后未取得 clean 零污染报告")
	}
	return nil
}

// checkDataUnchanged 比较验证前后的真实 data 目录快照。
func (v *verifier) checkDataUnchanged() (string, error) {
	after, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
	if err != nil {
		return "", fmt.Errorf("建立验证后 data 目录快照失败：%w", err)
	}
	if err := toolkit.CompareSnapshots("真实 data 目录", v.dataBefore, after); err != nil {
		return "", err
	}
	return "验证未写入真实 data 目录", nil
}

// checkGitUnchanged 比较验证前后的源码工作区状态。
func (v *verifier) checkGitUnchanged() (string, error) {
	after, err := captureGitStatus(v.root)
	if err != nil {
		return "", err
	}
	if after != v.gitBefore {
		return "", errors.New("验证运行改写了源码工作区状态")
	}
	return "git status 前后一致", nil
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

// errConditionPending 是轮询探针的「条件尚未满足」信号，收到后继续等待。
var errConditionPending = errors.New("条件尚未满足")

// waitForCondition 以固定轮询间隔等待条件成立；绝不使用不可取消的延迟。
func waitForCondition(ctx context.Context, timeout time.Duration, interval time.Duration, probe func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		ok, err := probe()
		if err != nil && !errors.Is(err, errConditionPending) {
			return err
		}
		if err == nil && ok {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("等待超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// checkSummary 逐项记录验证结果并输出简短摘要。
type checkSummary struct {
	out      io.Writer
	passed   int
	failures []error
}

// newCheckSummary 建立结果记录器。
func newCheckSummary(out io.Writer) *checkSummary {
	return &checkSummary{out: out}
}

// pass 记录一项通过。
func (s *checkSummary) pass(name string, detail string) {
	s.passed++
	_, _ = fmt.Fprintf(s.out, "[检查] 通过：%s（%s）\n", name, detail)
}

// fail 记录一项失败。
func (s *checkSummary) fail(name string, err error) {
	if err == nil {
		err = errors.New("未知失败")
	}
	s.failures = append(s.failures, fmt.Errorf("%s：%w", name, err))
	_, _ = fmt.Fprintf(s.out, "[检查] 失败：%s（%v）\n", name, err)
}

// finish 输出汇总并返回全部失败；全部通过时返回 nil。
func (s *checkSummary) finish() error {
	if len(s.failures) == 0 {
		_, _ = fmt.Fprintf(s.out, "[汇总] 全部 %d 项检查通过。\n", s.passed)
		return nil
	}
	_, _ = fmt.Fprintf(s.out, "[汇总] %d 项通过，%d 项失败。\n", s.passed, len(s.failures))
	return errors.Join(s.failures...)
}
