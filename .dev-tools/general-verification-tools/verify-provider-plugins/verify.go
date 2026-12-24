package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"devtools/common/localinst"
	"devtools/common/toolkit"
)

const directKey = "provider-plugins-verify-direct-key"

type verifier struct {
	ctx      context.Context
	root     string
	summary  *checkSummary
	workDir  string
	boxExe   string
	cleanBox func()

	archivePath     string
	session         *localinst.Session
	sessionRoot     string
	instanceRunning bool
	client          *apiClient
	relayKey        string

	dataBefore    string
	dataBeforeErr error
	gitBefore     string
	gitBeforeErr  error
}

func verify(ctx context.Context, opts options, out io.Writer) error {
	v := &verifier{
		ctx:     ctx,
		root:    opts.root,
		summary: newCheckSummary(out),
	}
	v.run()
	return v.summary.finish()
}

func (v *verifier) run() {
	defer v.cleanupAll()

	v.runCheck("记录真实数据初始状态", v.snapshotData)
	v.runCheck("记录源码初始状态", v.snapshotGit)
	if !v.runCheck("编译业务端与模拟供应商插件包", v.prepareBinaries) {
		return
	}
	if !v.runCheck("申请隔离会话", v.acquireSession) {
		return
	}
	if !v.runCheck("启动真实业务端", v.upInstance) {
		return
	}

	v.runCheck("初始供应商插件列表为空", v.checkInitialPluginsEmpty)
	if !v.runCheck("导入安装模拟供应商插件", v.checkImportMockPlugin) {
		return
	}
	v.runCheck("插件列表与详情核验", v.checkPluginListedAndDetail)
	v.runCheck("非法插件与越界配置快速失败", v.checkRejectInvalidPluginProvider)
	if !v.runCheck("创建双实例插件模式供应商", v.checkCreatePluginProviders) {
		return
	}
	v.runCheck("插件认证全流程与双实例隔离", v.checkPluginAuthFlowAndIsolation)
	if !v.runCheck("多协议模型发现与登记", v.checkModelDiscoveryAndRegister) {
		return
	}
	if v.runCheck("中转密钥与模型目录暴露", v.checkCreateRelayKeyAndCatalog) {
		v.runCheck("OpenAI 协议非流式对话调度", v.checkChatDispatchOpenAINonStream)
		v.runCheck("OpenAI 协议流式对话调度", v.checkChatDispatchOpenAIStream)
		v.runCheck("Anthropic 协议非流式与流式调度", v.checkChatDispatchAnthropic)
	}
	v.runCheck("Agent Runtime 真实会话调度", v.checkChatDispatchAgentRun)
	v.runCheck("停用插件快速失败边界", v.checkDisablePluginFailFast)
	v.runCheck("重新启用插件恢复服务", v.checkReEnablePluginRecovery)
	v.runCheck("删除供应商与插件实例目录回收", v.checkDeleteProvidersAndCleanup)

	v.finalize()
}

func (v *verifier) runCheck(name string, check func() (string, error)) bool {
	detail, err := check()
	if err != nil {
		v.summary.fail(name, err)
		return false
	}
	v.summary.pass(name, detail)
	return true
}

func (v *verifier) snapshotData() (string, error) {
	snap, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
	if err != nil {
		v.dataBeforeErr = err
		return "", err
	}
	v.dataBefore = snap
	return "已建立只读完整性快照", nil
}

func (v *verifier) snapshotGit() (string, error) {
	status, err := localinst.CaptureGitStatus(v.root)
	if err != nil {
		v.gitBeforeErr = err
		return "", err
	}
	v.gitBefore = status
	return "已记录当前工作区状态", nil
}

func (v *verifier) prepareBinaries() (string, error) {
	boxExe, cleanupBox, err := localinst.BuildTempBox(v.root, toolName)
	if err != nil {
		return "", err
	}
	v.boxExe = boxExe
	v.cleanBox = cleanupBox

	workDir, err := os.MkdirTemp("", "eucli-provider-plugins-verify-*")
	if err != nil {
		return "", fmt.Errorf("创建临时工作目录失败：%w", err)
	}
	v.workDir = workDir

	archivePath, err := buildMockPluginArchive(v.ctx, v.root, workDir)
	if err != nil {
		return "", err
	}
	v.archivePath = archivePath
	return "已编译 eucli-box 并生成跨平台模拟插件 ZIP 包", nil
}

func (v *verifier) acquireSession() (string, error) {
	name := fmt.Sprintf("provider-plugins-%d", time.Now().UnixNano())
	session, err := localinst.Acquire(localinst.SessionOptions{
		RepoRoot: v.root,
		Name:     name,
	})
	if err != nil {
		return "", err
	}
	v.session = session
	v.sessionRoot = session.Dirs.Root
	return "隔离会话 " + name + " 已建立", nil
}

func (v *verifier) upInstance() (string, error) {
	if err := v.session.Up(v.ctx, localinst.UpOptions{
		BoxExe: v.boxExe,
		Key:    directKey,
	}); err != nil {
		return "", err
	}
	v.instanceRunning = true
	client, err := newAPIClient(v.session.Ports["api"], directKey)
	if err != nil {
		return "", err
	}
	v.client = client
	if err := v.waitGatewayReady(); err != nil {
		return "", err
	}
	return fmt.Sprintf("api=%d 已就绪", v.session.Ports["api"]), nil
}

func (v *verifier) waitGatewayReady() error {
	deadline := time.Now().Add(30 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		res, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/provider-plugins", nil)
		if err == nil && res.Status == http.StatusOK {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待业务端供应商插件接口就绪超时")
		}
		select {
		case <-v.ctx.Done():
			return v.ctx.Err()
		case <-ticker.C:
		}
	}
}

func (v *verifier) finalize() {
	if v.instanceRunning {
		v.runCheck("停止实例、端口释放与哨兵零污染检查", func() (string, error) {
			report, err := v.session.Down(v.ctx)
			v.instanceRunning = false
			if err != nil {
				return "", err
			}
			if !report.Clean {
				return "", errors.New("停机零污染报告非 clean")
			}
			return "protect: clean (" + report.Detail + ")", nil
		})
	}
	if v.session != nil {
		v.runCheck("释放隔离会话目录", func() (string, error) {
			err := v.session.Release()
			v.session = nil
			if err != nil {
				return "", err
			}
			if _, statErr := os.Stat(v.sessionRoot); !errors.Is(statErr, os.ErrNotExist) {
				return "", fmt.Errorf("隔离目录 %s 未删除", v.sessionRoot)
			}
			return "隔离会话临时目录已彻底删除", nil
		})
	}
	if v.dataBeforeErr == nil {
		v.runCheck("真实 data 目录零污染", func() (string, error) {
			after, err := toolkit.DirectorySnapshot(filepath.Join(v.root, "data"))
			if err != nil {
				return "", err
			}
			if err := toolkit.CompareSnapshots("真实 data 目录", v.dataBefore, after); err != nil {
				return "", err
			}
			return "验证未写入真实 data 目录", nil
		})
	}
	if v.gitBeforeErr == nil {
		v.runCheck("源码工作区零改动", func() (string, error) {
			after, err := localinst.CaptureGitStatus(v.root)
			if err != nil {
				return "", err
			}
			if after != v.gitBefore {
				return "", errors.New("验证运行改写了源码工作区状态")
			}
			return "git status 前后一致", nil
		})
	}
}

func (v *verifier) cleanupAll() {
	if v.session != nil {
		if v.instanceRunning {
			_, _ = v.session.Down(context.Background())
			v.instanceRunning = false
		}
		_ = v.session.Release()
		v.session = nil
	}
	if v.workDir != "" {
		_ = os.RemoveAll(v.workDir)
		v.workDir = ""
	}
	if v.cleanBox != nil {
		v.cleanBox()
		v.cleanBox = nil
	}
}

type checkSummary struct {
	out      io.Writer
	passed   int
	failures []error
}

func newCheckSummary(out io.Writer) *checkSummary {
	return &checkSummary{out: out}
}

func (s *checkSummary) pass(name string, detail string) {
	s.passed++
	_, _ = fmt.Fprintf(s.out, "[检查] 通过：%s（%s）\n", name, detail)
}

func (s *checkSummary) fail(name string, err error) {
	if err == nil {
		err = errors.New("未知失败")
	}
	s.failures = append(s.failures, fmt.Errorf("%s：%w", name, err))
	_, _ = fmt.Fprintf(s.out, "[检查] 失败：%s（%v）\n", name, err)
}

func (s *checkSummary) finish() error {
	if len(s.failures) == 0 {
		_, _ = fmt.Fprintf(s.out, "[汇总] 全部 %d 项检查通过。\n", s.passed)
		return nil
	}
	_, _ = fmt.Fprintf(s.out, "[汇总] %d 项通过，%d 项失败。\n", s.passed, len(s.failures))
	return errors.Join(s.failures...)
}
