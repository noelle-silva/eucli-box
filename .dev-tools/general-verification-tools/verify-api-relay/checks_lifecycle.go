package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"devtools/common/instclient"
	"eucli-box/pkg/types"
)

// checkStopBeforeRestart 在真实重启前停止实例并要求零污染报告为 clean。
func (v *verifier) checkStopBeforeRestart() (string, error) {
	if !v.instanceRunning {
		return "", errors.New("真实业务端未在运行")
	}
	if err := v.stopInstance(); err != nil {
		return "", err
	}
	return "protect: clean", nil
}

// checkRestartInstance 在同一命名租约与同一隔离数据目录重新拉起真实进程。
func (v *verifier) checkRestartInstance() (string, error) {
	lease, err := instclient.Up(v.leaseOptions())
	if err != nil {
		return "", err
	}
	v.instanceRunning = true
	if err := v.applyLeasePorts(lease); err != nil {
		return "", err
	}
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	if err := v.waitRestartReady(); err != nil {
		return "", err
	}
	return fmt.Sprintf("api=%d long_term=%d 已重新就绪", v.apiPort, v.longTermPort), nil
}

// waitRestartReady 等待重启后的真实服务链路可用：
// 管理接口可读、长期端口可承载中转请求，才算真正恢复。
func (v *verifier) waitRestartReady() error {
	err := waitForCondition(v.ctx, 60*time.Second, 100*time.Millisecond, func() (bool, error) {
		directResult, requestErr := v.direct.request(v.ctx, http.MethodGet, "/api/access/relay-keys", nil)
		if requestErr != nil || directResult.Status != http.StatusOK {
			return false, errConditionPending
		}
		relayResult, relayErr := v.relayCall(v.longTerm, http.MethodGet, "/v1/models", credentialBearer, false, nil)
		if relayErr != nil {
			return false, errConditionPending
		}
		return relayResult.Status == http.StatusOK, nil
	})
	if err != nil {
		return fmt.Errorf("等待重启后的中转链路就绪失败：%w", err)
	}
	return nil
}

// checkRelayKeyRestored 核验重启后中转密钥记录保留且 DPAPI 明文一致。
func (v *verifier) checkRelayKeyRestored() (string, error) {
	if v.relayKeyID == "" {
		return "", errors.New("重启前未记录中转密钥 ID")
	}
	views, err := v.listRelayKeyViews()
	if err != nil {
		return "", err
	}
	found := false
	for _, view := range views {
		if view.ID == v.relayKeyID {
			if !view.Enabled {
				return "", errors.New("重启后中转密钥处于停用状态")
			}
			found = true
		}
	}
	if !found {
		return "", fmt.Errorf("重启后中转密钥列表缺少 %s", v.relayKeyID)
	}
	revealed, err := v.revealRelayKey(v.relayKeyID)
	if err != nil {
		return "", err
	}
	if revealed != v.relayPlainKey {
		return "", errors.New("重启后 DPAPI 解密明文与重启前不一致")
	}
	return "密钥记录保留且 DPAPI 明文完全一致", nil
}

// checkLongTermPortRestored 核验重启后长期端口自动恢复监听。
func (v *verifier) checkLongTermPortRestored() (string, error) {
	if v.longTermPortID == "" {
		return "", errors.New("未记录长期端口 ID")
	}
	ports, err := v.listPersistentPorts()
	if err != nil {
		return "", err
	}
	port, found := findPersistentPort(ports, v.longTermPortID)
	if !found {
		return "", fmt.Errorf("重启后长期端口记录缺少 %s", v.longTermPortID)
	}
	if port.ActualState != types.PersistentPortActualRunning {
		return "", fmt.Errorf("重启后长期端口实际状态 = %q（%s），期望 running", port.ActualState, port.FailureReason)
	}
	return "长期端口已自动恢复 running", nil
}

// checkRelayAvailableAfterRestart 直接使用重启前的中转密钥验证中转立即可用。
func (v *verifier) checkRelayAvailableAfterRestart() (string, error) {
	result, err := v.relayCall(v.longTerm, http.MethodPost, "/v1/chat/completions", credentialBearer, false,
		openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:basic"))
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("重启后中转请求", result)
	}
	completion, err := decodeOpenAICompletion(result)
	if err != nil {
		return "", err
	}
	message, err := completionMessage(completion)
	if err != nil {
		return "", err
	}
	if !strings.Contains(openAIMessageText(message), "基础仿真响应正常") {
		return "", fmt.Errorf("重启后中转响应正文 = %q", openAIMessageText(message))
	}
	return "重启后旧中转密钥立即返回 200", nil
}

// checkDisableCancelsStream 核验运行中停用中转密钥会立即断流并取消上游请求。
func (v *verifier) checkDisableCancelsStream() (string, error) {
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	if v.relayKeyID == "" {
		return "", errors.New("未记录中转密钥 ID")
	}
	v.mock.Server.Observer().Reset()
	body := openAIChatRequest("provider/mock-openai/"+mockOpenAIModel, "@mock:stream-hang")
	body["stream"] = true
	payload, err := encodeBody(body)
	if err != nil {
		return "", err
	}
	streamCtx, cancelStream := context.WithCancel(v.ctx)
	defer cancelStream()
	response, err := v.longTerm.send(streamCtx, http.MethodPost, "/v1/chat/completions",
		credentialBearer, v.longTerm.key, false, payload)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		responseBody, _ := io.ReadAll(response.Body)
		return "", fmt.Errorf("挂起流式请求返回 %d：%s", response.StatusCode, excerptText(responseBody))
	}
	reader := newSSEReader(response.Body)
	if err := waitForOpenAIContentEvent(reader, 20*time.Second); err != nil {
		return "", fmt.Errorf("确认流已在途失败：%w", err)
	}
	if err := v.disableRelayKey(v.relayKeyID); err != nil {
		return "", err
	}
	deadline := time.Now().Add(5 * time.Second)
	waitCtx, cancelWait := context.WithDeadline(v.ctx, deadline)
	defer cancelWait()
	cancelled := make(chan error, 1)
	go func() {
		_, waitErr := v.mock.Server.Observer().WaitCancelled(waitCtx, "stream-hang")
		cancelled <- waitErr
	}()
	ended, drainErr := drainSSEUntilEOF(reader, deadline)
	if drainErr != nil {
		return "", fmt.Errorf("读取断流后的 SSE 失败：%w", drainErr)
	}
	if !ended {
		return "", errors.New("停用中转密钥后 5 秒内客户端 SSE 流仍未结束")
	}
	if waitErr := <-cancelled; waitErr != nil {
		return "", fmt.Errorf("5 秒内未观测到上游连接取消：%w", waitErr)
	}
	return "客户端流立即结束，仿真上游同步收到取消事件", nil
}

// disableRelayKey 停用指定中转密钥。
func (v *verifier) disableRelayKey(id string) error {
	result, err := v.direct.request(v.ctx, http.MethodPut, "/api/access/relay-keys/"+id+"/disable", nil)
	if err != nil {
		return err
	}
	if result.Status != http.StatusOK {
		return statusError("PUT /api/access/relay-keys/"+id+"/disable", result)
	}
	payload, err := decodeData[map[string]bool](result)
	if err != nil {
		return err
	}
	if payload["enabled"] {
		return errors.New("停用中转密钥后 enabled 仍为 true")
	}
	return nil
}

// checkRelayKeyAccessControl 核验停用、重新启用与删除后的访问控制。
func (v *verifier) checkRelayKeyAccessControl() (string, error) {
	if v.relayKeyID == "" {
		return "", errors.New("未记录中转密钥 ID")
	}
	if err := v.requireModelsStatus(http.StatusUnauthorized); err != nil {
		return "", fmt.Errorf("停用后：%w", err)
	}
	if _, err := v.enableRelayKey(v.relayKeyID); err != nil {
		return "", err
	}
	if err := v.requireModelsStatus(http.StatusOK); err != nil {
		return "", fmt.Errorf("重新启用后：%w", err)
	}
	if err := v.deleteRelayKey(v.relayKeyID); err != nil {
		return "", err
	}
	if err := v.requireModelsStatus(http.StatusUnauthorized); err != nil {
		return "", fmt.Errorf("删除后：%w", err)
	}
	return "停用 401、启用 200、删除 401", nil
}

// requireModelsStatus 用当前中转密钥请求 /v1/models 并要求指定状态码。
func (v *verifier) requireModelsStatus(want int) error {
	result, err := v.relayCall(v.longTerm, http.MethodGet, "/v1/models", credentialBearer, false, nil)
	if err != nil {
		return err
	}
	if result.Status != want {
		return fmt.Errorf("GET /v1/models 返回 %d，期望 %d", result.Status, want)
	}
	return nil
}

// enableRelayKey 重新启用指定中转密钥。
func (v *verifier) enableRelayKey(id string) (bool, error) {
	result, err := v.direct.request(v.ctx, http.MethodPut, "/api/access/relay-keys/"+id+"/enable", nil)
	if err != nil {
		return false, err
	}
	if result.Status != http.StatusOK {
		return false, statusError("PUT /api/access/relay-keys/"+id+"/enable", result)
	}
	payload, err := decodeData[map[string]bool](result)
	if err != nil {
		return false, err
	}
	if !payload["enabled"] {
		return false, errors.New("重新启用中转密钥后 enabled 仍为 false")
	}
	return true, nil
}

// deleteRelayKey 删除指定中转密钥。
func (v *verifier) deleteRelayKey(id string) error {
	result, err := v.direct.request(v.ctx, http.MethodDelete, "/api/access/relay-keys/"+id, nil)
	if err != nil {
		return err
	}
	if result.Status != http.StatusNoContent {
		return statusError("DELETE /api/access/relay-keys/"+id, result)
	}
	return nil
}

// checkLeaseReleased 释放命名租约并确认 eucli-inst 清单不再包含它。
func (v *verifier) checkLeaseReleased() (string, error) {
	if v.instanceRunning {
		if err := v.stopInstance(); err != nil {
			return "", fmt.Errorf("释放租约前停止实例失败：%w", err)
		}
	}
	if !v.leaseReleased {
		if err := instclient.LeaseRelease(v.instBin, v.leaseName, true); err != nil {
			return "", err
		}
		v.leaseReleased = true
	}
	entries, err := listLeases(v.instBin)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Name == v.leaseName || entry.Instance == v.leaseName || entry.LeaseID == v.leaseName {
			return "", fmt.Errorf("eucli-inst ls 仍包含租约 %s", v.leaseName)
		}
	}
	return "eucli-inst ls 不含本次租约", nil
}

// leaseListEntry 是 eucli-inst ls --json 的单条租约摘要。
type leaseListEntry struct {
	LeaseID  string `json:"leaseId"`
	Name     string `json:"name"`
	Instance string `json:"instance"`
}

// listLeases 调用 eucli-inst --json ls 并解析稳定信封。
func listLeases(instBin string) ([]leaseListEntry, error) {
	command := exec.Command(instBin, "--json", "ls")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("调用 eucli-inst ls 失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	var envelope struct {
		OK    bool             `json:"ok"`
		Data  []leaseListEntry `json:"data"`
		Error json.RawMessage  `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		return nil, fmt.Errorf("解析 eucli-inst ls 输出失败：%w", err)
	}
	if !envelope.OK {
		return nil, fmt.Errorf("eucli-inst ls 返回错误：%s", excerptText(envelope.Error))
	}
	return envelope.Data, nil
}
