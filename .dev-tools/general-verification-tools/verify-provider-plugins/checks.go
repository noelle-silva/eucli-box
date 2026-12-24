package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
)

const (
	primaryProviderID   = "prov-mock-primary"
	secondaryProviderID = "prov-mock-secondary"
	regModelGPT         = "reg-mock-gpt"
	regModelClaude      = "reg-mock-claude"
	agentRoleID         = "role-mock-plugin-agent"
	relayKeyName        = "inst-provider-plugin-relay"

	installPollTimeout = 30 * time.Second
	runPollTimeout     = 30 * time.Second
)

func (v *verifier) checkInitialPluginsEmpty() (string, error) {
	res, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/provider-plugins", nil)
	if err != nil {
		return "", err
	}
	list, err := decodeEnvelopeData[[]types.ProviderPluginSummary](res, http.MethodGet, "/api/provider-plugins")
	if err != nil {
		return "", err
	}
	if len(list) != 0 {
		return "", fmt.Errorf("冷启动初始供应商插件列表非空：%d 个", len(list))
	}
	return "初始列表为空数组", nil
}

func (v *verifier) checkImportMockPlugin() (string, error) {
	archiveBytes, err := os.ReadFile(v.archivePath)
	if err != nil {
		return "", fmt.Errorf("读取模拟插件包失败：%w", err)
	}
	res, err := v.client.uploadArchive(v.ctx, "/api/provider-plugins/import", archiveBytes)
	if err != nil {
		return "", err
	}
	state, err := decodeEnvelopeData[types.ArtifactInstallState](res, http.MethodPost, "/api/provider-plugins/import")
	if err != nil {
		return "", err
	}
	if state.Artifact.ID != mockPluginID {
		return "", fmt.Errorf("导入响应插件 ID = %q，期望 %q", state.Artifact.ID, mockPluginID)
	}

	finalState, err := v.waitPluginInstallActive(mockPluginID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("id=%s version=%s status=%s", mockPluginID, finalState.CurrentVersion, finalState.Status), nil
}

func (v *verifier) waitPluginInstallActive(pluginID string) (types.ArtifactInstallState, error) {
	path := "/api/provider-plugins/" + pluginID + "/install-state"
	deadline := time.Now().Add(installPollTimeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		res, err := v.client.doJSON(v.ctx, http.MethodGet, path, nil)
		if err != nil {
			return types.ArtifactInstallState{}, err
		}
		state, err := decodeEnvelopeData[types.ArtifactInstallState](res, http.MethodGet, path)
		if err != nil {
			return types.ArtifactInstallState{}, err
		}
		switch state.Status {
		case types.ArtifactStatusActive:
			if !state.Installed || state.CurrentVersion != mockPluginVersion {
				return types.ArtifactInstallState{}, fmt.Errorf("插件安装终态异常：%#v", state)
			}
			return state, nil
		case types.ArtifactStatusFailed, types.ArtifactStatusBlocked, types.ArtifactStatusCancelled, types.ArtifactStatusUnavailable:
			return types.ArtifactInstallState{}, fmt.Errorf("插件导入失败（status=%s phase=%s error=%s）", state.Status, state.Phase, state.Error.Message)
		}
		if time.Now().After(deadline) {
			return types.ArtifactInstallState{}, fmt.Errorf("等待插件 %s 激活超时（最后状态：%#v）", pluginID, state)
		}
		select {
		case <-v.ctx.Done():
			return types.ArtifactInstallState{}, v.ctx.Err()
		case <-ticker.C:
		}
	}
}

func (v *verifier) checkPluginListedAndDetail() (string, error) {
	listRes, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/provider-plugins", nil)
	if err != nil {
		return "", err
	}
	list, err := decodeEnvelopeData[[]types.ProviderPluginSummary](listRes, http.MethodGet, "/api/provider-plugins")
	if err != nil {
		return "", err
	}
	found := false
	for _, item := range list {
		if item.ID != mockPluginID {
			continue
		}
		found = true
		if item.Status != types.ProviderPluginStatusActive || !item.Enabled || !item.Installed || item.CurrentVersion != mockPluginVersion {
			return "", fmt.Errorf("插件列表摘要异常：%#v", item)
		}
	}
	if !found {
		return "", fmt.Errorf("GET /api/provider-plugins 未包含 %s", mockPluginID)
	}

	detailPath := "/api/provider-plugins/" + mockPluginID
	detailRes, err := v.client.doJSON(v.ctx, http.MethodGet, detailPath, nil)
	if err != nil {
		return "", err
	}
	view, err := decodeEnvelopeData[types.ProviderPluginView](detailRes, http.MethodGet, detailPath)
	if err != nil {
		return "", err
	}
	if view.Status != types.ProviderPluginStatusActive || !view.Enabled || view.DefaultProtocol != types.ProviderProtocolOpenAI {
		return "", fmt.Errorf("插件详情异常：%#v", view)
	}
	if len(view.AuthMethods) != 1 || view.AuthMethods[0].ID != "browser" {
		return "", fmt.Errorf("插件认证方式声明异常：%#v", view.AuthMethods)
	}
	return fmt.Sprintf("列表与详情均就绪（defaultProtocol=%s，authMethods=1）", view.DefaultProtocol), nil
}

func (v *verifier) checkRejectInvalidPluginProvider() (string, error) {
	unknownPlugin := types.Provider{
		ID:             "prov-bad-plugin",
		Name:           "prov-bad-plugin",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "nonexistent-plugin-id",
	}
	res1, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers", unknownPlugin)
	if err != nil {
		return "", err
	}
	if res1.Status != http.StatusBadRequest {
		return "", fmt.Errorf("绑定不存在插件返回 HTTP %d，期望 400（%s）", res1.Status, excerpt(res1.Body))
	}

	badConfig := types.Provider{
		ID:             "prov-bad-cfg",
		Name:           "prov-bad-cfg",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       mockPluginID,
		PluginConfig:   map[string]any{"region": "mars"},
	}
	res2, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers", badConfig)
	if err != nil {
		return "", err
	}
	if res2.Status != http.StatusBadRequest {
		return "", fmt.Errorf("非法枚举配置返回 HTTP %d，期望 400（%s）", res2.Status, excerpt(res2.Body))
	}
	return "未知插件与越界枚举配置均返回 400 快速失败", nil
}

func (v *verifier) checkCreatePluginProviders() (string, error) {
	providers := []types.Provider{
		{
			ID:             primaryProviderID,
			Name:           primaryProviderID,
			ConnectionMode: types.ProviderConnectionModePlugin,
			PluginID:       mockPluginID,
			PluginConfig:   map[string]any{"region": "cn"},
		},
		{
			ID:             secondaryProviderID,
			Name:           secondaryProviderID,
			ConnectionMode: types.ProviderConnectionModePlugin,
			PluginID:       mockPluginID,
			PluginConfig:   map[string]any{"region": "intl"},
		},
	}
	for _, prov := range providers {
		res, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers", prov)
		if err != nil {
			return "", err
		}
		if res.Status != http.StatusNoContent {
			return "", fmt.Errorf("保存插件模式供应商 %s 返回 HTTP %d：%s", prov.ID, res.Status, excerpt(res.Body))
		}
	}

	res, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/providers/"+primaryProviderID, nil)
	if err != nil {
		return "", err
	}
	loaded, err := decodeEnvelopeData[types.Provider](res, http.MethodGet, "/api/providers/"+primaryProviderID)
	if err != nil {
		return "", err
	}
	if loaded.ConnectionMode != types.ProviderConnectionModePlugin || loaded.PluginID != mockPluginID || loaded.Protocol != types.ProviderProtocolOpenAI {
		return "", fmt.Errorf("回读主插件供应商字段异常：%#v", loaded)
	}
	return "已创建主/副双实例插件供应商并默认回填协议", nil
}

func (v *verifier) checkPluginAuthFlowAndIsolation() (string, error) {
	// 1. 初始未认证
	st0, err := v.getAuthStatus(primaryProviderID)
	if err != nil {
		return "", err
	}
	if st0.Authenticated {
		return "", fmt.Errorf("主实例初始不应已认证：%#v", st0)
	}

	// 2. 启动认证 -> 轮询完成 -> 核验状态
	if err := v.authenticateProvider(primaryProviderID, "mock-user@cn:"+primaryProviderID); err != nil {
		return "", err
	}

	// 3. 核验副实例凭据完全隔离（仍未认证）
	stSecondary, err := v.getAuthStatus(secondaryProviderID)
	if err != nil {
		return "", err
	}
	if stSecondary.Authenticated {
		return "", fmt.Errorf("副实例未认证却读取到已认证态（凭据隔离失效）：%#v", stSecondary)
	}

	// 4. 注销后状态归零，随后重新认证供后续对话调度验证使用
	logoutPath := "/api/providers/" + primaryProviderID + "/plugin-auth/logout"
	logoutRes, err := v.client.doJSON(v.ctx, http.MethodPost, logoutPath, map[string]any{})
	if err != nil {
		return "", err
	}
	if logoutRes.Status != http.StatusOK {
		return "", fmt.Errorf("注销返回 HTTP %d：%s", logoutRes.Status, excerpt(logoutRes.Body))
	}
	stAfterLogout, err := v.getAuthStatus(primaryProviderID)
	if err != nil {
		return "", err
	}
	if stAfterLogout.Authenticated {
		return "", fmt.Errorf("注销后仍处于已认证状态：%#v", stAfterLogout)
	}

	if err := v.authenticateProvider(primaryProviderID, "mock-user@cn:"+primaryProviderID); err != nil {
		return "", err
	}
	return "start→poll→status→logout→重登录闭环与双实例隔离全部成立", nil
}

func (v *verifier) getAuthStatus(providerID string) (types.ProviderPluginAuthStatus, error) {
	path := "/api/providers/" + providerID + "/plugin-auth/status"
	res, err := v.client.doJSON(v.ctx, http.MethodGet, path, nil)
	if err != nil {
		return types.ProviderPluginAuthStatus{}, err
	}
	return decodeEnvelopeData[types.ProviderPluginAuthStatus](res, http.MethodGet, path)
}

func (v *verifier) authenticateProvider(providerID string, wantLabel string) error {
	startPath := "/api/providers/" + providerID + "/plugin-auth/start"
	startRes, err := v.client.doJSON(v.ctx, http.MethodPost, startPath, types.ProviderPluginAuthStartRequest{MethodID: "browser"})
	if err != nil {
		return err
	}
	started, err := decodeEnvelopeData[types.ProviderPluginAuthResult](startRes, http.MethodPost, startPath)
	if err != nil {
		return err
	}
	if started.Status != types.ProviderPluginAuthStatePending || started.AuthSessionID == "" || started.VerificationURL == "" {
		return fmt.Errorf("start auth 响应异常：%#v", started)
	}

	pollPath := "/api/providers/" + providerID + "/plugin-auth/poll"
	pollRes, err := v.client.doJSON(v.ctx, http.MethodPost, pollPath, types.ProviderPluginAuthPollRequest{AuthSessionID: started.AuthSessionID})
	if err != nil {
		return err
	}
	polled, err := decodeEnvelopeData[types.ProviderPluginAuthResult](pollRes, http.MethodPost, pollPath)
	if err != nil {
		return err
	}
	if polled.Status != types.ProviderPluginAuthStateCompleted || !polled.Authenticated || polled.AccountLabel != wantLabel {
		return fmt.Errorf("poll auth 响应异常：%#v，期望 label=%q", polled, wantLabel)
	}

	status, err := v.getAuthStatus(providerID)
	if err != nil {
		return err
	}
	if !status.Authenticated || status.AccountLabel != wantLabel {
		return fmt.Errorf("认证后 status 异常：%#v，期望 label=%q", status, wantLabel)
	}
	return nil
}

func (v *verifier) checkModelDiscoveryAndRegister() (string, error) {
	refreshPath := "/api/providers/" + primaryProviderID + "/models/refresh"
	res, err := v.client.doJSON(v.ctx, http.MethodPost, refreshPath, nil)
	if err != nil {
		return "", err
	}
	models, err := decodeEnvelopeData[[]types.ModelInfo](res, http.MethodPost, refreshPath)
	if err != nil {
		return "", err
	}
	if len(models) != 2 {
		return "", fmt.Errorf("发现模型数量 = %d，期望 2（%#v）", len(models), models)
	}
	protocols := map[string]types.ProviderProtocol{}
	for _, m := range models {
		protocols[m.ID] = m.Protocol
	}
	if protocols["mock-gpt-fast"] != types.ProviderProtocolOpenAI || protocols["mock-claude-pro"] != types.ProviderProtocolAnthropicLatest {
		return "", fmt.Errorf("模型协议清单异常：%#v", protocols)
	}

	loadRes, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/providers/"+primaryProviderID, nil)
	if err != nil {
		return "", err
	}
	loaded, err := decodeEnvelopeData[types.Provider](loadRes, http.MethodGet, "/api/providers/"+primaryProviderID)
	if err != nil {
		return "", err
	}
	loaded.RegisteredModels = []types.ProviderRegisteredModel{
		{
			ID:                     regModelGPT,
			SourceModelID:          "mock-gpt-fast",
			Protocol:               types.ProviderProtocolOpenAI,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
		},
		{
			ID:                     regModelClaude,
			SourceModelID:          "mock-claude-pro",
			Protocol:               types.ProviderProtocolAnthropicLatest,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortHigh,
		},
	}
	saveRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers", loaded)
	if err != nil {
		return "", err
	}
	if saveRes.Status != http.StatusNoContent {
		return "", fmt.Errorf("登记插件模型失败 HTTP %d：%s", saveRes.Status, excerpt(saveRes.Body))
	}
	return "已发现并登记 openai + anthropic_latest 双协议模型", nil
}

func (v *verifier) checkCreateRelayKeyAndCatalog() (string, error) {
	res, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/access/relay-keys", map[string]any{"name": relayKeyName})
	if err != nil {
		return "", err
	}
	created, err := decodeEnvelopeData[types.RelayKeyCreated](res, http.MethodPost, "/api/access/relay-keys")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(created.PlainKey) == "" {
		return "", errors.New("中转密钥缺少 plainKey")
	}
	v.relayKey = created.PlainKey

	modelsRes, err := v.client.doJSONWithHeaders(v.ctx, http.MethodGet, "/v1/models", map[string]string{
		"Authorization": "Bearer " + v.relayKey,
	}, nil)
	if err != nil {
		return "", err
	}
	if modelsRes.Status != http.StatusOK {
		return "", fmt.Errorf("GET /v1/models 返回 HTTP %d：%s", modelsRes.Status, excerpt(modelsRes.Body))
	}
	var catalog struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(modelsRes.Body, &catalog); err != nil {
		return "", fmt.Errorf("解析 /v1/models 失败：%w", err)
	}
	wantGPT := "provider/" + primaryProviderID + "/" + regModelGPT
	wantClaude := "provider/" + primaryProviderID + "/" + regModelClaude
	seen := map[string]bool{}
	for _, item := range catalog.Data {
		seen[item.ID] = true
	}
	if !seen[wantGPT] || !seen[wantClaude] {
		return "", fmt.Errorf("/v1/models 缺少插件登记模型（got=%v）", seen)
	}
	return "中转模型目录已暴露全部插件模型", nil
}

func (v *verifier) checkChatDispatchOpenAINonStream() (string, error) {
	want := "plugin-openai-ok:mock-gpt-fast:cn:mock-user@cn:" + primaryProviderID
	res, err := v.client.doJSONWithHeaders(v.ctx, http.MethodPost, "/v1/chat/completions", map[string]string{
		"Authorization": "Bearer " + v.relayKey,
	}, map[string]any{
		"model":    "provider/" + primaryProviderID + "/" + regModelGPT,
		"stream":   false,
		"messages": []map[string]any{{"role": "user", "content": "ping non-stream"}},
	})
	if err != nil {
		return "", err
	}
	if res.Status != http.StatusOK {
		return "", fmt.Errorf("OpenAI 非流式调度返回 HTTP %d：%s", res.Status, excerpt(res.Body))
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(res.Body, &resp); err != nil {
		return "", fmt.Errorf("解析 OpenAI 非流式响应失败：%w", err)
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != want {
		return "", fmt.Errorf("OpenAI 非流式内容 = %#v，期望 %q", resp.Choices, want)
	}
	return "非流式回复精确匹配插件回执", nil
}

func (v *verifier) checkChatDispatchOpenAIStream() (string, error) {
	want := "plugin-openai-ok:mock-gpt-fast:cn:mock-user@cn:" + primaryProviderID
	res, err := v.client.doJSONWithHeaders(v.ctx, http.MethodPost, "/v1/chat/completions", map[string]string{
		"Authorization": "Bearer " + v.relayKey,
	}, map[string]any{
		"model":    "provider/" + primaryProviderID + "/" + regModelGPT,
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "ping stream"}},
	})
	if err != nil {
		return "", err
	}
	if res.Status != http.StatusOK {
		return "", fmt.Errorf("OpenAI 流式调度返回 HTTP %d：%s", res.Status, excerpt(res.Body))
	}
	events, err := parseSSEEvents(res.Body)
	if err != nil {
		return "", err
	}
	var assembled strings.Builder
	sawDone := false
	for _, ev := range events {
		if ev.Data == "[DONE]" {
			sawDone = true
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
			return "", fmt.Errorf("解析 OpenAI SSE 帧失败：%w（%s）", err, ev.Data)
		}
		for _, choice := range chunk.Choices {
			assembled.WriteString(choice.Delta.Content)
		}
	}
	if !sawDone || assembled.String() != want {
		return "", fmt.Errorf("OpenAI 流式拼接 = %q（done=%v），期望 %q", assembled.String(), sawDone, want)
	}
	return "流式 SSE 增量拼接与 [DONE] 收尾均精确匹配", nil
}

func (v *verifier) checkChatDispatchAnthropic() (string, error) {
	want := "plugin-anthropic-ok:mock-claude-pro:cn:mock-user@cn:" + primaryProviderID
	headers := map[string]string{
		"x-api-key":         v.relayKey,
		"anthropic-version": "2023-06-01",
	}
	// 非流式 Anthropic Messages
	res, err := v.client.doJSONWithHeaders(v.ctx, http.MethodPost, "/v1/messages", headers, map[string]any{
		"model":      "provider/" + primaryProviderID + "/" + regModelClaude,
		"max_tokens": 128,
		"stream":     false,
		"messages":   []map[string]any{{"role": "user", "content": "ping anthropic"}},
	})
	if err != nil {
		return "", err
	}
	if res.Status != http.StatusOK {
		return "", fmt.Errorf("Anthropic 非流式调度返回 HTTP %d：%s", res.Status, excerpt(res.Body))
	}
	var msg struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(res.Body, &msg); err != nil {
		return "", fmt.Errorf("解析 Anthropic 响应失败：%w", err)
	}
	if len(msg.Content) == 0 || msg.Content[0].Text != want {
		return "", fmt.Errorf("Anthropic 非流式回复 = %#v，期望 %q", msg.Content, want)
	}

	// 流式 Anthropic Messages
	streamRes, err := v.client.doJSONWithHeaders(v.ctx, http.MethodPost, "/v1/messages", headers, map[string]any{
		"model":      "provider/" + primaryProviderID + "/" + regModelClaude,
		"max_tokens": 128,
		"stream":     true,
		"messages":   []map[string]any{{"role": "user", "content": "ping anthropic stream"}},
	})
	if err != nil {
		return "", err
	}
	if streamRes.Status != http.StatusOK {
		return "", fmt.Errorf("Anthropic 流式调度返回 HTTP %d：%s", streamRes.Status, excerpt(streamRes.Body))
	}
	events, err := parseSSEEvents(streamRes.Body)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	sawStop := false
	for _, ev := range events {
		if ev.Name == "message_stop" {
			sawStop = true
			continue
		}
		if ev.Name != "content_block_delta" {
			continue
		}
		var delta struct {
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &delta); err == nil {
			text.WriteString(delta.Delta.Text)
		}
	}
	if !sawStop || text.String() != want {
		return "", fmt.Errorf("Anthropic 流式回复 = %q（stop=%v），期望 %q", text.String(), sawStop, want)
	}
	return "Anthropic 非流式与流式代理均精确匹配", nil
}

func (v *verifier) checkChatDispatchAgentRun() (string, error) {
	coord := types.ModelCoordinate{
		Kind:       types.ModelCoordinateKindProvider,
		ProviderID: primaryProviderID,
		ModelID:    regModelGPT,
	}
	candidateID := types.ModelCandidateKey(coord)
	role := types.Role{
		ID:          agentRoleID,
		Name:        "插件验收角色",
		Description: "用于验证 Agent Runtime 经供应商插件真实对话",
		Prompts: []types.PromptMessage{{
			ID:      "sys-1",
			Role:    "system",
			Content: "你是供应商插件真机验收助手。",
			Order:   0,
		}},
		ModelConfig: types.ModelConfig{
			Candidates:         []types.RoleModelCandidate{{ID: candidateID, Coordinate: coord}},
			DefaultCandidateID: candidateID,
		},
	}
	saveRoleRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/roles", role)
	if err != nil {
		return "", err
	}
	if saveRoleRes.Status != http.StatusNoContent {
		return "", fmt.Errorf("创建验收角色返回 HTTP %d：%s", saveRoleRes.Status, excerpt(saveRoleRes.Body))
	}

	streamTrue := true
	runRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/runs", types.RunRequest{
		RoleID:  agentRoleID,
		Message: "通过插件完成一次真实对话",
		Stream:  &streamTrue,
	})
	if err != nil {
		return "", err
	}
	runState, err := decodeEnvelopeData[types.RunState](runRes, http.MethodPost, "/api/runs")
	if err != nil {
		return "", err
	}

	finalRun, err := v.waitRunCompleted(runState.ID)
	if err != nil {
		return "", err
	}
	sessPath := "/api/roles/" + agentRoleID + "/sessions/" + finalRun.SessionID
	sessRes, err := v.client.doJSON(v.ctx, http.MethodGet, sessPath, nil)
	if err != nil {
		return "", err
	}
	session, err := decodeEnvelopeData[types.Session](sessRes, http.MethodGet, sessPath)
	if err != nil {
		return "", err
	}

	want := "plugin-openai-ok:mock-gpt-fast:cn:mock-user@cn:" + primaryProviderID
	for _, msg := range session.Messages {
		if msg.Type == "assistant" && msg.Content == want {
			return "Agent Runtime 真实会话完成并落盘插件回复", nil
		}
	}
	return "", fmt.Errorf("会话消息未包含期望的插件回复 %q（messages=%d）", want, len(session.Messages))
}

func (v *verifier) waitRunCompleted(runID string) (types.RunState, error) {
	path := "/api/runs/" + runID
	deadline := time.Now().Add(runPollTimeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		res, err := v.client.doJSON(v.ctx, http.MethodGet, path, nil)
		if err != nil {
			return types.RunState{}, err
		}
		state, err := decodeEnvelopeData[types.RunState](res, http.MethodGet, path)
		if err != nil {
			return types.RunState{}, err
		}
		switch state.Status {
		case types.RunStatusCompleted:
			return state, nil
		case types.RunStatusFailed, types.RunStatusCancelled:
			return types.RunState{}, fmt.Errorf("Agent 运行未成功（status=%s reason=%s err=%#v）", state.Status, state.Reason, state.Error)
		}
		if time.Now().After(deadline) {
			return types.RunState{}, fmt.Errorf("等待 Agent 运行 %s 完成超时（最后状态=%s）", runID, state.Status)
		}
		select {
		case <-v.ctx.Done():
			return types.RunState{}, v.ctx.Err()
		case <-ticker.C:
		}
	}
}

func (v *verifier) checkDisablePluginFailFast() (string, error) {
	disablePath := "/api/provider-plugins/" + mockPluginID + "/disable"
	res, err := v.client.doJSON(v.ctx, http.MethodPut, disablePath, nil)
	if err != nil {
		return "", err
	}
	view, err := decodeEnvelopeData[types.ProviderPluginView](res, http.MethodPut, disablePath)
	if err != nil {
		return "", err
	}
	if view.Enabled {
		return "", errors.New("停用后插件 enabled 仍为 true")
	}

	// 停用后刷新模型、认证状态查询、对话调度均必须快速失败
	refreshRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers/"+primaryProviderID+"/models/refresh", nil)
	if err != nil {
		return "", err
	}
	if refreshRes.Status == http.StatusOK {
		return "", errors.New("停用插件后刷新模型意外成功")
	}

	authRes, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/providers/"+primaryProviderID+"/plugin-auth/status", nil)
	if err != nil {
		return "", err
	}
	if authRes.Status == http.StatusOK {
		return "", errors.New("停用插件后认证状态查询意外成功")
	}

	chatRes, err := v.client.doJSONWithHeaders(v.ctx, http.MethodPost, "/v1/chat/completions", map[string]string{
		"Authorization": "Bearer " + v.relayKey,
	}, map[string]any{
		"model":    "provider/" + primaryProviderID + "/" + regModelGPT,
		"stream":   false,
		"messages": []map[string]any{{"role": "user", "content": "should fail while disabled"}},
	})
	if err != nil {
		return "", err
	}
	if chatRes.Status == http.StatusOK {
		return "", errors.New("停用插件后对话调度意外成功")
	}
	return fmt.Sprintf("停用后刷新(%d)/认证(%d)/对话(%d)全部快速失败", refreshRes.Status, authRes.Status, chatRes.Status), nil
}

func (v *verifier) checkReEnablePluginRecovery() (string, error) {
	enablePath := "/api/provider-plugins/" + mockPluginID + "/enable"
	res, err := v.client.doJSON(v.ctx, http.MethodPut, enablePath, nil)
	if err != nil {
		return "", err
	}
	view, err := decodeEnvelopeData[types.ProviderPluginView](res, http.MethodPut, enablePath)
	if err != nil {
		return "", err
	}
	if !view.Enabled {
		return "", errors.New("重新启用后插件 enabled 仍为 false")
	}
	refreshRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers/"+primaryProviderID+"/models/refresh", nil)
	if err != nil {
		return "", err
	}
	models, err := decodeEnvelopeData[[]types.ModelInfo](refreshRes, http.MethodPost, "/api/providers/"+primaryProviderID+"/models/refresh")
	if err != nil {
		return "", err
	}
	if len(models) != 2 {
		return "", fmt.Errorf("重新启用后刷新模型数 = %d，期望 2", len(models))
	}
	return "重新启用后插件常驻进程恢复且模型刷新成功", nil
}

func (v *verifier) checkDeleteProvidersAndCleanup() (string, error) {
	instanceDir := filepath.Join(datapaths.ProviderPluginsDataDir(v.session.Dirs.Data), mockPluginID, "instances", primaryProviderID)
	if _, err := os.Stat(filepath.Join(instanceDir, "auth.json")); err != nil {
		return "", fmt.Errorf("删除前缺少主实例凭据文件：%w", err)
	}

	for _, id := range []string{primaryProviderID, secondaryProviderID} {
		delRes, err := v.client.doJSON(v.ctx, http.MethodDelete, "/api/providers/"+id, nil)
		if err != nil {
			return "", err
		}
		if delRes.Status != http.StatusNoContent {
			return "", fmt.Errorf("删除供应商 %s 返回 HTTP %d：%s", id, delRes.Status, excerpt(delRes.Body))
		}
	}

	// 删除后回读与刷新均必须快速失败，且隔离实例目录已清理
	getRes, err := v.client.doJSON(v.ctx, http.MethodGet, "/api/providers/"+primaryProviderID, nil)
	if err != nil {
		return "", err
	}
	if getRes.Status != http.StatusNotFound {
		return "", fmt.Errorf("删除后回读供应商返回 HTTP %d，期望 404", getRes.Status)
	}
	refreshRes, err := v.client.doJSON(v.ctx, http.MethodPost, "/api/providers/"+primaryProviderID+"/models/refresh", nil)
	if err != nil {
		return "", err
	}
	if refreshRes.Status == http.StatusOK {
		return "", errors.New("删除供应商后刷新模型意外成功")
	}
	if _, err := os.Stat(instanceDir); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("删除供应商后插件实例隔离目录未清理：%s", instanceDir)
	}

	// 停用插件验证常驻子进程干净退出
	disableRes, err := v.client.doJSON(v.ctx, http.MethodPut, "/api/provider-plugins/"+mockPluginID+"/disable", nil)
	if err != nil {
		return "", err
	}
	if disableRes.Status != http.StatusOK {
		return "", fmt.Errorf("收尾停用插件返回 HTTP %d：%s", disableRes.Status, excerpt(disableRes.Body))
	}
	return "供应商删除、404 快速失败与插件实例隔离目录回收均成立", nil
}
