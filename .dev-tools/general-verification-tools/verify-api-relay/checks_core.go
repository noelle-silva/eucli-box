package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

// providerFixtures 返回本次验收写入的 3 个真实供应商。
func (v *verifier) providerFixtures() []types.Provider {
	return []types.Provider{
		{
			ID:             "mock-openai",
			Name:           "mock-openai",
			ConnectionMode: types.ProviderConnectionModeAPI,
			BaseURL:        v.mock.OpenAIBaseURL,
			Protocol:       types.ProviderProtocolOpenAI,
			APIKeyStrategy: types.RotationStrategySequential,
			APIKeys: []types.ProviderAPIKey{{
				ID: "k1", Name: "main", Key: mockOpenAIKey, Enabled: true, Weight: 1,
			}},
			RegisteredModels: []types.ProviderRegisteredModel{{
				ID:                     mockOpenAIModel,
				SourceModelID:          mockOpenAIModel,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
			}},
		},
		{
			ID:             "mock-anthropic",
			Name:           "mock-anthropic",
			ConnectionMode: types.ProviderConnectionModeAPI,
			BaseURL:        v.mock.AnthropicBaseURL,
			Protocol:       types.ProviderProtocolAnthropicLatest,
			APIKeyStrategy: types.RotationStrategySequential,
			APIKeys: []types.ProviderAPIKey{{
				ID: "k1", Name: "main", Key: mockAnthropicKey, Enabled: true, Weight: 1,
			}},
			RegisteredModels: []types.ProviderRegisteredModel{{
				ID:                     mockAnthropicModel,
				SourceModelID:          mockAnthropicModel,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
			}},
		},
		{
			ID:             "mock-fail",
			Name:           "mock-fail",
			ConnectionMode: types.ProviderConnectionModeAPI,
			BaseURL:        v.mock.OpenAIBaseURL,
			Protocol:       types.ProviderProtocolOpenAI,
			APIKeyStrategy: types.RotationStrategySequential,
			APIKeys: []types.ProviderAPIKey{{
				ID: "k1", Name: "main", Key: mockOpenAIKey, Enabled: true, Weight: 1,
			}},
			RegisteredModels: []types.ProviderRegisteredModel{{
				ID:            mockFailModel,
				SourceModelID: mockFailSourceModel,
			}},
		},
	}
}

// modelGroupFixtures 返回本次验收写入的 2 个真实模型组。
func modelGroupFixtures() []types.ModelGroup {
	return []types.ModelGroup{
		{
			ID:   "routing-group",
			Name: routingGroupName,
			Models: []types.ModelGroupModel{{
				ID:                     routingModelName,
				Strategy:               types.RotationStrategySequential,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
				Members: []types.ModelGroupMember{{
					ProviderID: "mock-anthropic", ModelID: mockAnthropicModel, Weight: 1,
				}},
			}},
		},
		{
			ID:   "fallback-group",
			Name: fallbackGroupName,
			Models: []types.ModelGroupModel{{
				ID:       fallbackModelName,
				Strategy: types.RotationStrategyFallback,
				Members: []types.ModelGroupMember{
					{ProviderID: "mock-fail", ModelID: mockFailModel, Weight: 1},
					{ProviderID: "mock-openai", ModelID: mockOpenAIModel, Weight: 1},
				},
			}},
		},
	}
}

// checkRequestRecordConfig 通过真实管理接口开启请求留痕。
func (v *verifier) checkRequestRecordConfig() (string, error) {
	result, err := v.direct.request(v.ctx, http.MethodPut, "/api/request-records/config",
		map[string]any{"enabled": true, "limit": 200})
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("PUT /api/request-records/config", result)
	}
	config, err := decodeData[types.RequestRecordConfig](result)
	if err != nil {
		return "", err
	}
	if !config.Enabled || config.Limit != 200 {
		return "", fmt.Errorf("请求留痕配置 = %#v", config)
	}
	return "已开启，上限 200 条", nil
}

// checkProviders 通过真实管理接口写入 3 个供应商并回读列表。
func (v *verifier) checkProviders() (string, error) {
	for _, provider := range v.providerFixtures() {
		result, err := v.direct.request(v.ctx, http.MethodPost, "/api/providers", provider)
		if err != nil {
			return "", err
		}
		if result.Status != http.StatusNoContent {
			return "", statusError("POST /api/providers "+provider.ID, result)
		}
	}
	summaries, err := v.listProviderSummaries()
	if err != nil {
		return "", err
	}
	wanted := map[string]bool{"mock-openai": false, "mock-anthropic": false, "mock-fail": false}
	for _, summary := range summaries {
		if _, exists := wanted[summary.Name]; exists {
			wanted[summary.Name] = true
		}
	}
	for name, found := range wanted {
		if !found {
			return "", fmt.Errorf("供应商列表缺少 %s", name)
		}
	}
	return "已写入 mock-openai、mock-anthropic、mock-fail", nil
}

// listProviderSummaries 读取当前供应商摘要列表。
func (v *verifier) listProviderSummaries() ([]types.ProviderSummary, error) {
	result, err := v.direct.request(v.ctx, http.MethodGet, "/api/providers", nil)
	if err != nil {
		return nil, err
	}
	if result.Status != http.StatusOK {
		return nil, statusError("GET /api/providers", result)
	}
	return decodeData[[]types.ProviderSummary](result)
}

// checkModelGroups 通过真实管理接口写入 2 个模型组并回读。
func (v *verifier) checkModelGroups() (string, error) {
	groups := modelGroupFixtures()
	result, err := v.direct.request(v.ctx, http.MethodPut, "/api/model-groups", groups)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("PUT /api/model-groups", result)
	}
	saved, err := decodeData[[]types.ModelGroup](result)
	if err != nil {
		return "", err
	}
	if len(saved) != 2 {
		return "", fmt.Errorf("模型组数量 = %d，期望 2", len(saved))
	}
	names := []string{saved[0].Name, saved[1].Name}
	sort.Strings(names)
	if names[0] != fallbackGroupName || names[1] != routingGroupName {
		return "", fmt.Errorf("模型组名称 = %v", names)
	}
	return "已写入 routing 与 fallback 模型组", nil
}

// checkInitialAccessEmpty 核验长期 Key 与中转密钥列表初始均为空数组。
func (v *verifier) checkInitialAccessEmpty() (string, error) {
	for _, path := range []string{"/api/access/relay-keys", "/api/access/persistent-keys"} {
		data, err := v.direct.data(v.ctx, http.MethodGet, path, nil, http.StatusOK)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(data)) != "[]" {
			return "", fmt.Errorf("%s 初始 data = %s，期望空数组", path, strings.TrimSpace(string(data)))
		}
	}
	return "中转密钥与长期 Key 列表均为空数组", nil
}

// checkAddPersistentPort 添加一个指向租约 long_term 端口的长期端口记录。
func (v *verifier) checkAddPersistentPort() (string, error) {
	result, err := v.direct.request(v.ctx, http.MethodPost, "/api/access/persistent-ports",
		map[string]any{"name": longTermPortLabel, "port": v.longTermPort})
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusCreated {
		return "", statusError("POST /api/access/persistent-ports", result)
	}
	port, err := decodeData[types.PersistentPort](result)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(port.ID) == "" || port.Port != v.longTermPort {
		return "", fmt.Errorf("长期端口记录 = %#v", port)
	}
	if port.ActualState != types.PersistentPortActualStopped {
		return "", fmt.Errorf("新建长期端口实际状态 = %q，期望 stopped", port.ActualState)
	}
	v.longTermPortID = port.ID
	return fmt.Sprintf("端口 %d 记录已创建（%s）", port.Port, port.ID), nil
}

// checkEnableWithoutKeyRejected 在没有任何有效 Key 时必须拒绝启用长期端口。
func (v *verifier) checkEnableWithoutKeyRejected() (string, error) {
	if v.longTermPortID == "" {
		return "", errors.New("长期端口记录尚未创建")
	}
	result, err := v.direct.request(v.ctx, http.MethodPut, "/api/access/persistent-ports/"+v.longTermPortID+"/enable", nil)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusBadRequest {
		return "", fmt.Errorf("无 Key 启用长期端口返回 %d，期望 400：%s", result.Status, result.excerpt())
	}
	ports, err := v.listPersistentPorts()
	if err != nil {
		return "", err
	}
	port, found := findPersistentPort(ports, v.longTermPortID)
	if !found {
		return "", errors.New("长期端口记录在拒绝后消失")
	}
	if port.ActualState != types.PersistentPortActualStopped || port.DesiredState != types.PersistentPortDesiredDisabled {
		return "", fmt.Errorf("拒绝后端口状态 = %#v", port)
	}
	return "返回 400 且端口保持停用", nil
}

// checkCreateRelayKey 创建中转密钥并通过 reveal 核验真实 DPAPI 明文回读。
func (v *verifier) checkCreateRelayKey() (string, error) {
	result, err := v.direct.request(v.ctx, http.MethodPost, "/api/access/relay-keys",
		map[string]any{"name": relayKeyName})
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusCreated {
		return "", statusError("POST /api/access/relay-keys", result)
	}
	created, err := decodeData[types.RelayKeyCreated](result)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(created.ID) == "" || strings.TrimSpace(created.PlainKey) == "" {
		return "", fmt.Errorf("中转密钥创建结果 = %#v", created)
	}
	revealed, err := v.revealRelayKey(created.ID)
	if err != nil {
		return "", err
	}
	if revealed != created.PlainKey {
		return "", errors.New("reveal 返回的明文与创建结果不一致")
	}
	views, err := v.listRelayKeyViews()
	if err != nil {
		return "", err
	}
	if len(views) != 1 || views[0].ID != created.ID || !views[0].Enabled {
		return "", fmt.Errorf("中转密钥列表 = %#v", views)
	}
	v.relayKeyID = created.ID
	v.relayPlainKey = created.PlainKey
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	return "密钥 " + created.ID + " 明文回读一致", nil
}

// revealRelayKey 通过真实 DPAPI 解密回读中转密钥明文。
func (v *verifier) revealRelayKey(id string) (string, error) {
	result, err := v.direct.request(v.ctx, http.MethodGet, "/api/access/relay-keys/"+id+"/reveal", nil)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("GET /api/access/relay-keys/"+id+"/reveal", result)
	}
	payload, err := decodeData[map[string]string](result)
	if err != nil {
		return "", err
	}
	if payload["id"] != id {
		return "", fmt.Errorf("reveal 返回 id = %q，期望 %q", payload["id"], id)
	}
	return payload["plainKey"], nil
}

// listRelayKeyViews 读取当前中转密钥摘要列表。
func (v *verifier) listRelayKeyViews() ([]types.RelayKeyView, error) {
	result, err := v.direct.request(v.ctx, http.MethodGet, "/api/access/relay-keys", nil)
	if err != nil {
		return nil, err
	}
	if result.Status != http.StatusOK {
		return nil, statusError("GET /api/access/relay-keys", result)
	}
	return decodeData[[]types.RelayKeyView](result)
}

// listPersistentPorts 读取当前长期端口记录。
func (v *verifier) listPersistentPorts() ([]types.PersistentPort, error) {
	result, err := v.direct.request(v.ctx, http.MethodGet, "/api/access/persistent-ports", nil)
	if err != nil {
		return nil, err
	}
	if result.Status != http.StatusOK {
		return nil, statusError("GET /api/access/persistent-ports", result)
	}
	return decodeData[[]types.PersistentPort](result)
}

// findPersistentPort 在端口记录中定位指定 ID。
func findPersistentPort(ports []types.PersistentPort, id string) (types.PersistentPort, bool) {
	for _, port := range ports {
		if port.ID == id {
			return port, true
		}
	}
	return types.PersistentPort{}, false
}

// checkEnableLongTermPort 在只有中转密钥的情况下启用长期端口。
func (v *verifier) checkEnableLongTermPort() (string, error) {
	if v.longTermPortID == "" || v.relayPlainKey == "" {
		return "", errors.New("长期端口或中转密钥尚未准备完成")
	}
	result, err := v.direct.request(v.ctx, http.MethodPut,
		"/api/access/persistent-ports/"+v.longTermPortID+"/enable", nil)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("PUT /api/access/persistent-ports/{id}/enable", result)
	}
	port, err := decodeData[types.PersistentPort](result)
	if err != nil {
		return "", err
	}
	if port.ActualState != types.PersistentPortActualRunning {
		return "", fmt.Errorf("长期端口实际状态 = %q（%s），期望 running", port.ActualState, port.FailureReason)
	}
	v.relayReady = true
	return fmt.Sprintf("端口 %d 已在仅中转密钥状态下 running", port.Port), nil
}

// ensureRelayClients 在密钥就绪后建立长期端口与直连端口的中转客户端。
func (v *verifier) ensureRelayClients() error {
	if v.relayPlainKey == "" {
		return errors.New("中转密钥尚未创建")
	}
	if v.longTerm == nil {
		client, err := newRelayClient(v.longTermPort, v.relayPlainKey)
		if err != nil {
			return err
		}
		v.longTerm = client
	}
	if v.directRelay == nil {
		client, err := newRelayClient(v.apiPort, v.relayPlainKey)
		if err != nil {
			return err
		}
		v.directRelay = client
	}
	return nil
}

// relayCall 用客户端自带密钥发起一次中转调用。
func (v *verifier) relayCall(
	client *relayClient,
	method string,
	path string,
	header credentialHeader,
	anthropicVersion bool,
	body any,
) (httpResult, error) {
	return v.relayCallWith(client, method, path, header, client.key, anthropicVersion, body)
}

// relayCallWith 用指定凭证发起一次中转调用。
func (v *verifier) relayCallWith(
	client *relayClient,
	method string,
	path string,
	header credentialHeader,
	credential string,
	anthropicVersion bool,
	body any,
) (httpResult, error) {
	payload, err := encodeBody(body)
	if err != nil {
		return httpResult{}, err
	}
	callCtx, cancel := context.WithTimeout(v.ctx, apiTimeout)
	defer cancel()
	return client.request(callCtx, method, path, header, credential, anthropicVersion, payload)
}

// readRelayStream 发起一次流式中转请求并读取全部 SSE 事件。
func (v *verifier) readRelayStream(
	client *relayClient,
	path string,
	header credentialHeader,
	anthropicVersion bool,
	body any,
) (streamResult, error) {
	payload, err := encodeBody(body)
	if err != nil {
		return streamResult{}, err
	}
	streamCtx, cancel := context.WithTimeout(v.ctx, streamTimeout)
	defer cancel()
	response, err := client.send(streamCtx, http.MethodPost, path, header, client.key, anthropicVersion, payload)
	if err != nil {
		return streamResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	events, readErr := readAllSSE(streamCtx, response.Body)
	result := streamResult{Status: response.StatusCode, Header: response.Header.Clone(), Events: events}
	if readErr != nil {
		return result, fmt.Errorf("读取流式响应失败：%w", readErr)
	}
	return result, nil
}

// streamResult 是一次流式调用的状态码与全部 SSE 事件。
type streamResult struct {
	Status int
	Header http.Header
	Events []sseEvent
}

// checkBusinessKeyIsolation 验证业务长期 Key 无法访问任何中转端点。
func (v *verifier) checkBusinessKeyIsolation() (string, error) {
	if !v.relayReady {
		return "", errors.New("长期端口尚未启用")
	}
	created, err := v.createPersistentKey(tempBusinessKeyName)
	if err != nil {
		return "", err
	}
	isolationErr := v.verifyBusinessKeyRejected(created.PlainKey)
	deleteErr := v.deletePersistentKey(created.ID)
	if isolationErr != nil || deleteErr != nil {
		return "", errors.Join(isolationErr, deleteErr)
	}
	data, err := v.direct.data(v.ctx, http.MethodGet, "/api/access/persistent-keys", nil, http.StatusOK)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(data)) != "[]" {
		return "", fmt.Errorf("临时业务 Key 删除后列表 = %s，期望空数组", strings.TrimSpace(string(data)))
	}
	return "业务长期 Key 访问三种中转端点均 401，删除后回到空列表", nil
}

// createPersistentKey 创建一条业务长期 Key。
func (v *verifier) createPersistentKey(name string) (types.PersistentKeyCreated, error) {
	result, err := v.direct.request(v.ctx, http.MethodPost, "/api/access/persistent-keys", map[string]any{"name": name})
	if err != nil {
		return types.PersistentKeyCreated{}, err
	}
	if result.Status != http.StatusCreated {
		return types.PersistentKeyCreated{}, statusError("POST /api/access/persistent-keys", result)
	}
	return decodeData[types.PersistentKeyCreated](result)
}

// deletePersistentKey 删除一条业务长期 Key。
func (v *verifier) deletePersistentKey(id string) error {
	result, err := v.direct.request(v.ctx, http.MethodDelete, "/api/access/persistent-keys/"+id, nil)
	if err != nil {
		return err
	}
	if result.Status != http.StatusNoContent {
		return statusError("DELETE /api/access/persistent-keys/"+id, result)
	}
	return nil
}

// verifyBusinessKeyRejected 逐项核验业务长期 Key 在三种中转端点均被拒绝。
func (v *verifier) verifyBusinessKeyRejected(credential string) error {
	cases := []struct {
		path      string
		header    credentialHeader
		anthropic bool
		body      any
	}{
		{path: "/v1/models", header: credentialBearer},
		{path: "/v1/chat/completions", header: credentialBearer, body: openAIChatRequest("provider/mock-openai/mock-gpt", "@mock:basic")},
		{path: "/v1/messages", header: credentialAPIKey, anthropic: true, body: anthropicMessagesRequest("provider/mock-anthropic/mock-claude", "@mock:basic")},
	}
	failures := make([]error, 0, len(cases))
	for _, item := range cases {
		method := http.MethodGet
		if item.body != nil {
			method = http.MethodPost
		}
		result, err := v.relayCallWith(v.longTerm, method, item.path, item.header, credential, item.anthropic, item.body)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if result.Status != http.StatusUnauthorized {
			failures = append(failures, fmt.Errorf("业务 Key 访问 %s 返回 %d，期望 401：%s", item.path, result.Status, result.excerpt()))
		}
	}
	return errors.Join(failures...)
}

// checkDirectKeyIsolation 验证直连管理 Key 无法访问中转端点。
func (v *verifier) checkDirectKeyIsolation() (string, error) {
	client, err := newRelayClient(v.apiPort, directKey)
	if err != nil {
		return "", err
	}
	cases := []struct {
		path      string
		header    credentialHeader
		anthropic bool
		body      any
	}{
		{path: "/v1/models", header: credentialBearer},
		{path: "/v1/chat/completions", header: credentialBearer, body: openAIChatRequest("provider/mock-openai/mock-gpt", "@mock:basic")},
		{path: "/v1/messages", header: credentialAPIKey, anthropic: true, body: anthropicMessagesRequest("provider/mock-anthropic/mock-claude", "@mock:basic")},
	}
	failures := make([]error, 0, len(cases))
	for _, item := range cases {
		method := http.MethodGet
		if item.body != nil {
			method = http.MethodPost
		}
		result, err := v.relayCallWith(client, method, item.path, item.header, directKey, item.anthropic, item.body)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if result.Status != http.StatusUnauthorized {
			failures = append(failures, fmt.Errorf("直连管理 Key 访问 %s 返回 %d，期望 401：%s", item.path, result.Status, result.excerpt()))
		}
	}
	if err := errors.Join(failures...); err != nil {
		return "", err
	}
	return "直连管理 Key 访问三种中转端点均 401", nil
}

// checkRelayAuthErrorFormats 核验缺失与错误 Key 的协议原生错误结构。
func (v *verifier) checkRelayAuthErrorFormats() (string, error) {
	client, err := newRelayClient(v.apiPort, "")
	if err != nil {
		return "", err
	}
	failures := make([]error, 0, 4)
	for _, credential := range []string{"", "wrong-relay-key"} {
		failures = append(failures, v.verifyOpenAIAuthError(client, credential))
		failures = append(failures, v.verifyAnthropicAuthError(client, credential))
	}
	if err := errors.Join(failures...); err != nil {
		return "", err
	}
	return "缺失与错误 Key 均返回协议原生 401 错误结构", nil
}

// verifyOpenAIAuthError 核验 OpenAI 端点鉴权错误结构。
func (v *verifier) verifyOpenAIAuthError(client *relayClient, credential string) error {
	result, err := v.relayCallWith(client, http.MethodPost, "/v1/chat/completions",
		credentialBearer, credential, false, openAIChatRequest("provider/mock-openai/mock-gpt", "@mock:basic"))
	if err != nil {
		return err
	}
	if result.Status != http.StatusUnauthorized {
		return fmt.Errorf("OpenAI 端点凭证 %q 返回 %d，期望 401", credential, result.Status)
	}
	var payload struct {
		Error struct {
			Type string  `json:"type"`
			Code *string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		return fmt.Errorf("解析 OpenAI 鉴权错误失败：%w（%s）", err, result.excerpt())
	}
	if payload.Error.Type != "authentication_error" || payload.Error.Code == nil || *payload.Error.Code != "invalid_api_key" {
		return fmt.Errorf("OpenAI 鉴权错误结构 = %s", result.excerpt())
	}
	return nil
}

// verifyAnthropicAuthError 核验 Anthropic 端点鉴权错误结构。
func (v *verifier) verifyAnthropicAuthError(client *relayClient, credential string) error {
	result, err := v.relayCallWith(client, http.MethodPost, "/v1/messages",
		credentialAPIKey, credential, true, anthropicMessagesRequest("provider/mock-anthropic/mock-claude", "@mock:basic"))
	if err != nil {
		return err
	}
	if result.Status != http.StatusUnauthorized {
		return fmt.Errorf("Anthropic 端点凭证 %q 返回 %d，期望 401", credential, result.Status)
	}
	var payload struct {
		Type  string `json:"type"`
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		return fmt.Errorf("解析 Anthropic 鉴权错误失败：%w（%s）", err, result.excerpt())
	}
	if payload.Type != "error" || payload.Error.Type != "authentication_error" {
		return fmt.Errorf("Anthropic 鉴权错误结构 = %s", result.excerpt())
	}
	return nil
}

// checkRelayKeyCannotManage 验证中转密钥无法访问任何管理路由。
func (v *verifier) checkRelayKeyCannotManage() (string, error) {
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	paths := []string{"/api/box/info", "/api/release", "/api/access/relay-keys"}
	failures := make([]error, 0, len(paths)*2)
	for _, entry := range []struct {
		label  string
		client *relayClient
	}{{label: "长期端口", client: v.longTerm}, {label: "直连端口", client: v.directRelay}} {
		for _, path := range paths {
			result, err := v.relayCall(entry.client, http.MethodGet, path, credentialBearer, false, nil)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if result.Status != http.StatusUnauthorized && result.Status != http.StatusForbidden {
				failures = append(failures, fmt.Errorf("%s GET %s 返回 %d，期望 401/403", entry.label, path, result.Status))
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		return "", err
	}
	return "长期端口与直连端口的管理路由均拒绝中转密钥", nil
}

// openAIModelsResponse 是 OpenAI 模型列表响应。
type openAIModelsResponse struct {
	Object string             `json:"object"`
	Data   []openAIModelEntry `json:"data"`
}

// openAIModelEntry 是 OpenAI 模型列表中的单条记录。
type openAIModelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// anthropicModelsResponse 是 Anthropic 模型列表响应。
type anthropicModelsResponse struct {
	Data    []anthropicModelEntry `json:"data"`
	HasMore bool                  `json:"has_more"`
}

// anthropicModelEntry 是 Anthropic 模型列表中的单条记录。
type anthropicModelEntry struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
}

// checkOpenAIModelCatalog 核验 OpenAI 风格的模型目录与顺序。
func (v *verifier) checkOpenAIModelCatalog() (string, error) {
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	result, err := v.relayCall(v.longTerm, http.MethodGet, "/v1/models", credentialBearer, false, nil)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("GET /v1/models（OpenAI）", result)
	}
	var catalog openAIModelsResponse
	if err := json.Unmarshal(result.Body, &catalog); err != nil {
		return "", fmt.Errorf("解析 OpenAI 模型目录失败：%w", err)
	}
	if catalog.Object != "list" {
		return "", fmt.Errorf("OpenAI 模型目录 object = %q，期望 list", catalog.Object)
	}
	ids := make([]string, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		ids = append(ids, entry.ID)
	}
	if err := requireModelOrder(ids); err != nil {
		return "", err
	}
	return fmt.Sprintf("共 %d 个模型，模型组排在单供应商之前", len(ids)), nil
}

// requireModelOrder 检查模型组模型先于单供应商模型出现。
func requireModelOrder(ids []string) error {
	required := []string{
		"group/" + routingGroupName + "/" + routingModelName,
		"group/" + fallbackGroupName + "/" + fallbackModelName,
		"provider/mock-openai/" + mockOpenAIModel,
		"provider/mock-anthropic/" + mockAnthropicModel,
	}
	indexes := make(map[string]int, len(ids))
	for index, id := range ids {
		indexes[id] = index
	}
	for _, id := range required {
		if _, ok := indexes[id]; !ok {
			return fmt.Errorf("模型目录缺少 %s（实际 %v）", id, ids)
		}
	}
	maxGroupIndex := -1
	for _, id := range required[:2] {
		if indexes[id] > maxGroupIndex {
			maxGroupIndex = indexes[id]
		}
	}
	for _, id := range required[2:] {
		if indexes[id] <= maxGroupIndex {
			return fmt.Errorf("单供应商模型 %s 排在模型组模型之前（%v）", id, ids)
		}
	}
	return nil
}

// checkAnthropicModelCatalog 核验 Anthropic 风格的模型目录。
func (v *verifier) checkAnthropicModelCatalog() (string, error) {
	if err := v.ensureRelayClients(); err != nil {
		return "", err
	}
	result, err := v.relayCall(v.longTerm, http.MethodGet, "/v1/models", credentialAPIKey, true, nil)
	if err != nil {
		return "", err
	}
	if result.Status != http.StatusOK {
		return "", statusError("GET /v1/models（Anthropic）", result)
	}
	var catalog anthropicModelsResponse
	if err := json.Unmarshal(result.Body, &catalog); err != nil {
		return "", fmt.Errorf("解析 Anthropic 模型目录失败：%w", err)
	}
	ids := make([]string, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if entry.Type != "model" {
			return "", fmt.Errorf("模型 %s 的 type = %q，期望 model", entry.ID, entry.Type)
		}
		ids = append(ids, entry.ID)
	}
	if err := requireModelOrder(ids); err != nil {
		return "", err
	}
	openAI, err := v.fetchOpenAIModelIDs()
	if err != nil {
		return "", err
	}
	if err := compareIDSets(ids, openAI); err != nil {
		return "", err
	}
	return fmt.Sprintf("共 %d 个模型且每条 type=model", len(ids)), nil
}

// fetchOpenAIModelIDs 读取 OpenAI 风格模型目录的完整 ID 列表。
func (v *verifier) fetchOpenAIModelIDs() ([]string, error) {
	result, err := v.relayCall(v.longTerm, http.MethodGet, "/v1/models", credentialBearer, false, nil)
	if err != nil {
		return nil, err
	}
	if result.Status != http.StatusOK {
		return nil, statusError("GET /v1/models（OpenAI）", result)
	}
	var catalog openAIModelsResponse
	if err := json.Unmarshal(result.Body, &catalog); err != nil {
		return nil, fmt.Errorf("解析 OpenAI 模型目录失败：%w", err)
	}
	ids := make([]string, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		ids = append(ids, entry.ID)
	}
	return ids, nil
}

// compareIDSets 比较两份模型 ID 集合是否完全一致。
func compareIDSets(left []string, right []string) error {
	if len(left) != len(right) {
		return fmt.Errorf("双协议模型数量不一致：Anthropic %d，OpenAI %d", len(left), len(right))
	}
	leftSorted := append([]string(nil), left...)
	rightSorted := append([]string(nil), right...)
	sort.Strings(leftSorted)
	sort.Strings(rightSorted)
	for index := range leftSorted {
		if leftSorted[index] != rightSorted[index] {
			return fmt.Errorf("双协议模型 ID 不一致：%v vs %v", leftSorted, rightSorted)
		}
	}
	return nil
}

// openAIChatRequest 构造最小 OpenAI Chat Completions 请求体。
func openAIChatRequest(model string, trigger string) map[string]any {
	return map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": trigger}},
	}
}

// anthropicMessagesRequest 构造最小 Anthropic Messages 请求体。
func anthropicMessagesRequest(model string, trigger string) map[string]any {
	return map[string]any{
		"model":      model,
		"max_tokens": 256,
		"messages":   []map[string]any{{"role": "user", "content": trigger}},
	}
}

// waitForRequestRecords 等待请求留痕列表出现上游记录。
func (v *verifier) waitForRequestRecords() ([]types.RequestRecordSummary, error) {
	var records []types.RequestRecordSummary
	err := waitForCondition(v.ctx, 15*time.Second, 100*time.Millisecond, func() (bool, error) {
		result, err := v.direct.request(v.ctx, http.MethodGet, "/api/request-records", nil)
		if err != nil {
			return false, err
		}
		if result.Status != http.StatusOK {
			return false, statusError("GET /api/request-records", result)
		}
		decoded, err := decodeData[[]types.RequestRecordSummary](result)
		if err != nil {
			return false, err
		}
		records = decoded
		for _, record := range records {
			if strings.HasPrefix(record.URL, v.mock.BaseURL) {
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("等待上游请求留痕失败：%w", err)
	}
	return records, nil
}

// checkRequestRecordsPresent 核验请求留痕非空且包含中转触发的上游记录。
func (v *verifier) checkRequestRecordsPresent() (string, error) {
	records, err := v.waitForRequestRecords()
	if err != nil {
		return "", err
	}
	upstream := 0
	for _, record := range records {
		if strings.HasPrefix(record.URL, v.mock.BaseURL) {
			upstream++
		}
	}
	if upstream == 0 {
		return "", errors.New("请求留痕中没有仿真上游调用记录")
	}
	return fmt.Sprintf("共 %d 条留痕，其中 %d 条为上游调用", len(records), upstream), nil
}

// checkRequestRecordsRedacted 逐条核验留痕全文不含任何明文密钥。
func (v *verifier) checkRequestRecordsRedacted() (string, error) {
	records, err := v.waitForRequestRecords()
	if err != nil {
		return "", err
	}
	forbidden := []string{mockOpenAIKey, mockAnthropicKey, directKey}
	if v.relayPlainKey != "" {
		forbidden = append(forbidden, v.relayPlainKey)
	}
	redactedHeaders := 0
	for _, summary := range records {
		result, err := v.direct.request(v.ctx, http.MethodGet, "/api/request-records/"+summary.ID, nil)
		if err != nil {
			return "", err
		}
		if result.Status != http.StatusOK {
			return "", statusError("GET /api/request-records/"+summary.ID, result)
		}
		for _, secret := range forbidden {
			if secret != "" && strings.Contains(string(result.Body), secret) {
				return "", fmt.Errorf("请求留痕 %s 泄露明文密钥 %q", summary.ID, secret)
			}
		}
		record, err := decodeData[types.RequestRecord](result)
		if err != nil {
			return "", fmt.Errorf("解析请求留痕 %s 失败：%w", summary.ID, err)
		}
		for name, value := range record.Headers {
			if !strings.EqualFold(name, "Authorization") && !strings.EqualFold(name, "x-api-key") {
				continue
			}
			if value == redactedHeaderValue {
				redactedHeaders++
			}
		}
	}
	if redactedHeaders == 0 {
		return "", errors.New("请求留痕中没有观察到脱敏后的鉴权头")
	}
	return fmt.Sprintf("逐条核验 %d 条留痕，均不含明文密钥", len(records)), nil
}
