package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
	accesssystem "eucli-box/src/access-system"
	apirelay "eucli-box/src/api-relay-system"
	datastorage "eucli-box/src/data-storage-system"
	gateway "eucli-box/src/gateway-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	requestrecord "eucli-box/src/request-record-system"
)

const (
	relayE2EManagementKey        = "relay-e2e-management-key"
	relayE2EOpenAIUpstreamKey    = "test-openai-upstream-key"
	relayE2EAnthropicUpstreamKey = "test-anthropic-upstream-key"
	relayE2EImageBase64          = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	relayE2EImageDataURL         = "data:image/png;base64," + relayE2EImageBase64
	relayE2ERedactedHeader       = "[REDACTED]"
)

// relayE2EMemoryProtector 是访问系统的内存保护实现，避免测试触碰真实 DPAPI。
type relayE2EMemoryProtector struct{}

func (relayE2EMemoryProtector) Protect(ctx context.Context, plainSecret string) (string, error) {
	return "mem:" + base64.StdEncoding.EncodeToString([]byte(plainSecret)), nil
}

func (relayE2EMemoryProtector) Unprotect(ctx context.Context, encryptedSecret string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encryptedSecret, "mem:"))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// TestAPIRelayEndToEnd 用真实子系统与真实监听端口执行全链路验证：
// 长期端口启用、模型目录、双协议双向转换（流式与非流式）、模型组兜底、
// 请求留痕与运行中停用中转密钥全部走真实链路。
func TestAPIRelayEndToEnd(t *testing.T) {
	stack := newRelayE2EStack(t)

	t.Run("flow 1 relay key can enable long-term port", func(t *testing.T) {
		stack.verifyFlowOne(t)
	})
	t.Run("flow 2 model catalog", func(t *testing.T) {
		stack.verifyFlowTwo(t)
	})
	t.Run("flow 3 cross protocol conversion", func(t *testing.T) {
		stack.verifyFlowThree(t)
	})
	t.Run("flow 4 model group fallback", func(t *testing.T) {
		stack.verifyFlowFour(t)
	})
	t.Run("flow 5 request records redact upstream credentials", func(t *testing.T) {
		stack.verifyFlowFive(t)
	})
	t.Run("flow 6 disabling relay key cancels in-flight stream", func(t *testing.T) {
		stack.verifyFlowSix(t)
	})
}

// relayE2EStack 汇总一条全栈真实链路。
type relayE2EStack struct {
	storage   datastorage.System
	records   requestrecord.System
	provider  modelprovider.System
	relay     apirelay.System
	access    accesssystem.System
	gateway   gateway.System
	upstream  *httptest.Server
	upstreams *relayE2EUpstream

	managementKey string
	relayKeyID    string
	relayKey      string
	longTermBase  string
}

func newRelayE2EStack(t *testing.T) *relayE2EStack {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(ctx, dataDir, datastorage.StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if err := storage.Initialize(ctx); err != nil {
		t.Fatalf("storage.Initialize() error = %v", err)
	}

	upstreams := newRelayE2EUpstream()
	upstream := httptest.NewServer(upstreams)
	t.Cleanup(upstream.Close)

	network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: 10 * time.Minute})
	if err != nil {
		t.Fatalf("networkrequest.NewSystem() error = %v", err)
	}
	records, err := requestrecord.NewSystem(network, storage)
	if err != nil {
		t.Fatalf("requestrecord.NewSystem() error = %v", err)
	}
	provider, err := modelprovider.NewSystem(modelprovider.Config{}, records, storage)
	if err != nil {
		t.Fatalf("modelprovider.NewSystem() error = %v", err)
	}
	relay, err := apirelay.NewSystem(provider)
	if err != nil {
		t.Fatalf("apirelay.NewSystem() error = %v", err)
	}
	access, err := accesssystem.NewSystemWithProtector(filepath.Join(dataDir, "access"), relayE2EMemoryProtector{})
	if err != nil {
		t.Fatalf("accesssystem.NewSystemWithProtector() error = %v", err)
	}
	unused := &relayE2EUnusedSystems{}
	gatewaySystem, err := gateway.NewSystem(gateway.Config{
		Addr:           "127.0.0.1:0",
		Key:            relayE2EManagementKey,
		Access:         access,
		Relay:          relay,
		SessionChanges: storage,
	}, unused, storage, storage, provider, unused, storage, storage, storage, unused, unused, unused, unused, records, storage, storage, storage)
	if err != nil {
		t.Fatalf("gateway.NewSystem() error = %v", err)
	}

	stack := &relayE2EStack{
		storage:       storage,
		records:       records,
		provider:      provider,
		relay:         relay,
		access:        access,
		gateway:       gatewaySystem,
		upstream:      upstream,
		upstreams:     upstreams,
		managementKey: relayE2EManagementKey,
	}
	access.SetHandler(gatewaySystem.LongTermHandler())
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		access.Shutdown(shutdownCtx)
	})
	stack.saveFixtures(t)
	stack.startLongTermPort(t)
	return stack
}

// saveFixtures 写入本链路使用的供应商与模型组事实。
func (s *relayE2EStack) saveFixtures(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	providers := []types.Provider{
		{
			ID:             "anthropic-upstream",
			Name:           "anthropic-upstream",
			ConnectionMode: types.ProviderConnectionModeAPI,
			BaseURL:        s.upstream.URL + "/anthropic",
			Protocol: types.ProviderProtocolAnthropicLatest,
			APIKeys:  []types.ProviderAPIKey{{ID: "anthropic-key", Name: "主 Key", Key: relayE2EAnthropicUpstreamKey, Enabled: true, Weight: 1}},
			RegisteredModels: []types.ProviderRegisteredModel{{
				ID: "claude-reg", SourceModelID: "claude-upstream-1", SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortMedium,
			}},
		},
		{
			ID:             "openai-upstream",
			Name:           "openai-upstream",
			ConnectionMode: types.ProviderConnectionModeAPI,
			BaseURL:        s.upstream.URL + "/openai",
			Protocol: types.ProviderProtocolOpenAI,
			APIKeys:  []types.ProviderAPIKey{{ID: "openai-key", Name: "主 Key", Key: relayE2EOpenAIUpstreamKey, Enabled: true, Weight: 1}},
			RegisteredModels: []types.ProviderRegisteredModel{{
				ID: "gpt-reg", SourceModelID: "gpt-upstream-1", SupportsReasoning: true, DefaultReasoningEffort: types.ReasoningEffortMedium,
			}},
		},
		{
			ID:               "fallback-bad",
			Name:             "fallback-bad",
			ConnectionMode:   types.ProviderConnectionModeAPI,
			BaseURL:          s.upstream.URL + "/bad",
			Protocol:         types.ProviderProtocolOpenAI,
			APIKeys:          []types.ProviderAPIKey{{ID: "bad-key", Name: "主 Key", Key: "test-fallback-bad-key", Enabled: true, Weight: 1}},
			RegisteredModels: []types.ProviderRegisteredModel{{ID: "bad-reg", SourceModelID: "bad-upstream-1"}},
		},
		{
			ID:               "fallback-good",
			Name:             "fallback-good",
			ConnectionMode:   types.ProviderConnectionModeAPI,
			BaseURL:          s.upstream.URL + "/good",
			Protocol:         types.ProviderProtocolOpenAI,
			APIKeys:          []types.ProviderAPIKey{{ID: "good-key", Name: "主 Key", Key: "test-fallback-good-key", Enabled: true, Weight: 1}},
			RegisteredModels: []types.ProviderRegisteredModel{{ID: "good-reg", SourceModelID: "good-upstream-1"}},
		},
		{
			ID:               "slow-upstream",
			Name:             "slow-upstream",
			ConnectionMode:   types.ProviderConnectionModeAPI,
			BaseURL:          s.upstream.URL + "/slow",
			Protocol:         types.ProviderProtocolOpenAI,
			APIKeys:          []types.ProviderAPIKey{{ID: "slow-key", Name: "主 Key", Key: "test-slow-upstream-key", Enabled: true, Weight: 1}},
			RegisteredModels: []types.ProviderRegisteredModel{{ID: "slow-reg", SourceModelID: "slow-upstream-1"}},
		},
	}
	for _, provider := range providers {
		if err := s.provider.SaveProvider(ctx, provider); err != nil {
			t.Fatalf("SaveProvider(%s) error = %v", provider.ID, err)
		}
	}
	groups := []types.ModelGroup{
		{
			ID:   "routing-group",
			Name: "routing",
			Models: []types.ModelGroupModel{{
				ID:                     "assistant",
				Strategy:               types.RotationStrategySequential,
				SupportsReasoning:      true,
				DefaultReasoningEffort: types.ReasoningEffortMedium,
				Members:                []types.ModelGroupMember{{ProviderID: "anthropic-upstream", ModelID: "claude-reg", Weight: 1}},
			}},
		},
		{
			ID:   "fallback-group",
			Name: "fallback",
			Models: []types.ModelGroupModel{{
				ID:       "auto",
				Strategy: types.RotationStrategyFallback,
				Members: []types.ModelGroupMember{
					{ProviderID: "fallback-bad", ModelID: "bad-reg", Weight: 1},
					{ProviderID: "fallback-good", ModelID: "good-reg", Weight: 1},
				},
			}},
		},
	}
	if _, err := s.provider.SaveModelGroups(ctx, groups); err != nil {
		t.Fatalf("SaveModelGroups() error = %v", err)
	}
}

// startLongTermPort 通过直连管理接口创建中转密钥并启用真实长期端口。
// 全程不创建任何业务长期 Key，验证仅凭中转密钥即可启用长期端口。
func (s *relayE2EStack) startLongTermPort(t *testing.T) {
	t.Helper()
	created := relayE2EDecodeData[types.RelayKeyCreated](t, s.directJSON(t, http.MethodPost, "/api/access/relay-keys", `{"name":"e2e-relay"}`))
	if strings.TrimSpace(created.PlainKey) == "" || strings.TrimSpace(created.ID) == "" {
		t.Fatalf("created relay key = %#v", created)
	}
	s.relayKeyID = created.ID
	s.relayKey = created.PlainKey

	port := relayE2EFreePort(t)
	added := relayE2EDecodeData[types.PersistentPort](t, s.directJSON(t, http.MethodPost, "/api/access/persistent-ports", fmt.Sprintf(`{"name":"e2e-long-term","port":%d}`, port)))
	enabled := relayE2EDecodeData[types.PersistentPort](t, s.directJSON(t, http.MethodPut, "/api/access/persistent-ports/"+added.ID+"/enable", `{}`))
	if enabled.ActualState != types.PersistentPortActualRunning {
		t.Fatalf("persistent port actual state = %q reason=%q", enabled.ActualState, enabled.FailureReason)
	}
	s.longTermBase = "http://127.0.0.1:" + strconv.Itoa(port)
}

// directJSON 是直连入口的 JSON 管理调用：固定使用网关直连固定 Key。
func (s *relayE2EStack) directJSON(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.managementKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.gateway.Handler().ServeHTTP(rec, req)
	return rec
}

// directGet 是直连入口的只读管理调用。
func (s *relayE2EStack) directGet(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+s.managementKey)
	rec := httptest.NewRecorder()
	s.gateway.Handler().ServeHTTP(rec, req)
	return rec
}

// relayCall 通过真实长期端口发起一次中转请求。
func (s *relayE2EStack) relayCall(t *testing.T, method, path, credential, headerName, body string, headers map[string]string) (int, []byte) {
	t.Helper()
	status, payload, _ := s.relayCallWithHeaders(t, method, path, credential, headerName, body, headers)
	return status, payload
}

func (s *relayE2EStack) relayCallWithHeaders(t *testing.T, method, path, credential, headerName, body string, headers map[string]string) (int, []byte, http.Header) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, s.longTermBase+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("http.NewRequestWithContext() error = %v", err)
	}
	relayE2EApplyCredential(request, credential, headerName)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := (&http.Client{}).Do(request)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s %s read error = %v", method, path, err)
	}
	return response.StatusCode, payload, response.Header
}

// openRelayStream 在长期端口上发起一次流式请求，返回尚未读完的响应。
func (s *relayE2EStack) openRelayStream(t *testing.T, path, body string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, s.longTermBase+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("http.NewRequest() error = %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+s.relayKey)
	response, err := (&http.Client{}).Do(request)
	if err != nil {
		t.Fatalf("stream %s error = %v", path, err)
	}
	return response
}

func (s *relayE2EStack) verifyFlowOne(t *testing.T) {
	// 本链路没有业务长期 Key：端口仅凭中转 Key 启用。
	keys := relayE2EDecodeData[[]types.PersistentKeyView](t, s.directGet(t, "/api/access/persistent-keys"))
	if len(keys) != 0 {
		t.Fatalf("business long-term keys = %#v", keys)
	}
	ports := relayE2EDecodeData[[]types.PersistentPort](t, s.directGet(t, "/api/access/persistent-ports"))
	if len(ports) != 1 || ports[0].ActualState != types.PersistentPortActualRunning {
		t.Fatalf("persistent ports = %#v", ports)
	}
	status, payload := s.relayCall(t, http.MethodGet, "/api/box/info", s.relayKey, "", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("relay key on business route status = %d body=%s", status, payload)
	}
}

func (s *relayE2EStack) verifyFlowTwo(t *testing.T) {
	status, payload := s.relayCall(t, http.MethodGet, "/v1/models", s.relayKey, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("openai models status = %d body=%s", status, payload)
	}
	var openAIList struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &openAIList); err != nil {
		t.Fatalf("decode openai models error = %v body=%s", err, payload)
	}
	openAIIDs := map[string]bool{}
	for _, model := range openAIList.Data {
		openAIIDs[model.ID] = true
	}
	for _, want := range []string{"group/routing/assistant", "provider/anthropic-upstream/claude-reg", "provider/openai-upstream/gpt-reg"} {
		if !openAIIDs[want] {
			t.Fatalf("openai models missing %q: %s", want, payload)
		}
	}

	status, payload = s.relayCall(t, http.MethodGet, "/v1/models", s.relayKey, "x-api-key", "", map[string]string{"anthropic-version": "2023-06-01"})
	if status != http.StatusOK {
		t.Fatalf("anthropic models status = %d body=%s", status, payload)
	}
	var anthropicList struct {
		Data []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &anthropicList); err != nil {
		t.Fatalf("decode anthropic models error = %v body=%s", err, payload)
	}
	anthropicIDs := map[string]bool{}
	for _, model := range anthropicList.Data {
		anthropicIDs[model.ID] = true
	}
	for _, want := range []string{"group/routing/assistant", "provider/anthropic-upstream/claude-reg", "provider/openai-upstream/gpt-reg"} {
		if !anthropicIDs[want] {
			t.Fatalf("anthropic models missing %q: %s", want, payload)
		}
	}
}

func (s *relayE2EStack) verifyFlowThree(t *testing.T) {
	s.verifyOpenAIClientToAnthropicUpstream(t)
	s.verifyAnthropicClientToOpenAIUpstream(t)
}

// verifyOpenAIClientToAnthropicUpstream 验证 OpenAI 客户端经中转访问 Anthropic 上游。
func (s *relayE2EStack) verifyOpenAIClientToAnthropicUpstream(t *testing.T) {
	requestBody := fmt.Sprintf(`{
		"model": "group/routing/assistant",
		"messages": [
			{"role":"system","content":"be helpful"},
			{"role":"user","content":[{"type":"text","text":"describe this"},{"type":"image_url","image_url":{"url":%q}}]},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_prev","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"pwd\"}"}}]},
			{"role":"tool","tool_call_id":"call_prev","content":"/workspace"}
		],
		"tools":[{"type":"function","function":{"name":"lookup","description":"lookup something","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}],
		"tool_choice":"auto",
		"reasoning_effort":"high",
		"max_tokens":512
	}`, relayE2EImageDataURL)

	status, payload := s.relayCall(t, http.MethodPost, "/v1/chat/completions", s.relayKey, "", requestBody, nil)
	if status != http.StatusOK {
		t.Fatalf("openai->anthropic non-stream status = %d body=%s", status, payload)
	}
	response := relayE2EDecodeOpenAICompletion(t, payload)
	if response.Object != "chat.completion" || response.Model != "group/routing/assistant" {
		t.Fatalf("openai response envelope = %s", payload)
	}
	if len(response.Choices) != 1 || response.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("openai response choices = %s", payload)
	}
	message := response.Choices[0].Message
	if message.Content == nil || *message.Content != "upstream answer" || message.ReasoningContent != "pondering upstream" {
		t.Fatalf("openai response message = %s", payload)
	}
	if len(message.ToolCalls) != 1 || message.ToolCalls[0].ID != "toolu_up_1" || message.ToolCalls[0].Function.Name != "lookup" || message.ToolCalls[0].Function.Arguments != `{"q":"date"}` {
		t.Fatalf("openai response tool calls = %s", payload)
	}
	if response.Usage == nil || response.Usage.PromptTokens != 12 || response.Usage.CompletionTokens != 34 {
		t.Fatalf("openai response usage = %s", payload)
	}

	upstream := s.upstreams.captured(t, "/anthropic")
	if upstream.Headers.Get("x-api-key") != relayE2EAnthropicUpstreamKey {
		t.Fatalf("anthropic upstream api key = %q", upstream.Headers.Get("x-api-key"))
	}
	body := upstream.Body
	if relayE2EString(t, body["model"]) != "claude-upstream-1" {
		t.Fatalf("anthropic upstream model = %v", body["model"])
	}
	thinking := relayE2EMap(t, body["thinking"])
	if relayE2EString(t, thinking["type"]) != "adaptive" {
		t.Fatalf("anthropic upstream thinking = %v", body["thinking"])
	}
	if relayE2EString(t, relayE2EMap(t, body["output_config"])["effort"]) != "high" {
		t.Fatalf("anthropic upstream output_config = %v", body["output_config"])
	}
	system := relayE2ESlice(t, body["system"])
	if len(system) != 1 || relayE2EString(t, relayE2EMap(t, system[0])["text"]) != "be helpful" {
		t.Fatalf("anthropic upstream system = %v", body["system"])
	}
	messages := relayE2ESlice(t, body["messages"])
	if len(messages) != 3 {
		t.Fatalf("anthropic upstream messages = %v", body["messages"])
	}
	userBlocks := relayE2ESlice(t, relayE2EMap(t, messages[0])["content"])
	if len(userBlocks) != 2 || relayE2EString(t, relayE2EMap(t, userBlocks[0])["text"]) != "describe this" {
		t.Fatalf("anthropic upstream user blocks = %v", userBlocks)
	}
	image := relayE2EMap(t, relayE2EMap(t, userBlocks[1])["source"])
	if relayE2EString(t, image["type"]) != "base64" || relayE2EString(t, image["media_type"]) != "image/png" || relayE2EString(t, image["data"]) != relayE2EImageBase64 {
		t.Fatalf("anthropic upstream image = %v", userBlocks[1])
	}
	assistantBlocks := relayE2ESlice(t, relayE2EMap(t, messages[1])["content"])
	if len(assistantBlocks) != 1 || relayE2EString(t, relayE2EMap(t, assistantBlocks[0])["type"]) != "tool_use" || relayE2EString(t, relayE2EMap(t, assistantBlocks[0])["name"]) != "lookup" {
		t.Fatalf("anthropic upstream assistant blocks = %v", assistantBlocks)
	}
	resultBlocks := relayE2ESlice(t, relayE2EMap(t, messages[2])["content"])
	if len(resultBlocks) != 1 || relayE2EString(t, relayE2EMap(t, resultBlocks[0])["type"]) != "tool_result" || relayE2EString(t, relayE2EMap(t, resultBlocks[0])["tool_use_id"]) != "call_prev" {
		t.Fatalf("anthropic upstream tool result blocks = %v", resultBlocks)
	}
	tools := relayE2ESlice(t, body["tools"])
	if len(tools) != 1 || relayE2EString(t, relayE2EMap(t, tools[0])["name"]) != "lookup" {
		t.Fatalf("anthropic upstream tools = %v", body["tools"])
	}

	// 流式：Anthropic 上游 SSE → OpenAI 客户端增量。
	streamBody := `{"model":"provider/anthropic-upstream/claude-reg","stream":true,"messages":[{"role":"user","content":"stream please"}],"max_tokens":128}`
	streamResponse := s.openRelayStream(t, "/v1/chat/completions", streamBody)
	streamPayload, err := io.ReadAll(streamResponse.Body)
	_ = streamResponse.Body.Close()
	if err != nil {
		t.Fatalf("read openai stream error = %v", err)
	}
	if streamResponse.StatusCode != http.StatusOK {
		t.Fatalf("openai->anthropic stream status = %d body=%s", streamResponse.StatusCode, streamPayload)
	}
	stream := relayE2EDecodeOpenAIStream(t, streamPayload)
	if !stream.done {
		t.Fatalf("openai stream missing [DONE]: %s", streamPayload)
	}
	if stream.content != "streamed answer" || stream.reasoning != "stream thought" || stream.finishReason != "tool_calls" {
		t.Fatalf("openai stream content=%q reasoning=%q finish=%q body=%s", stream.content, stream.reasoning, stream.finishReason, streamPayload)
	}
	if stream.toolCalls[0].id != "toolu_stream_1" || stream.toolCalls[0].name != "lookup" || stream.toolCalls[0].arguments != `{"q":"weather"}` {
		t.Fatalf("openai stream tool calls = %#v body=%s", stream.toolCalls, streamPayload)
	}
}

// verifyAnthropicClientToOpenAIUpstream 验证 Anthropic 客户端经中转访问 OpenAI 上游。
func (s *relayE2EStack) verifyAnthropicClientToOpenAIUpstream(t *testing.T) {
	requestBody := fmt.Sprintf(`{
		"model":"provider/openai-upstream/gpt-reg",
		"max_tokens":256,
		"system":[{"type":"text","text":"system prompt"}],
		"messages":[
			{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}}]},
			{"role":"assistant","content":[{"type":"thinking","thinking":"old thought","signature":"sig-old"},{"type":"text","text":"old answer"},{"type":"tool_use","id":"toolu_prev","name":"lookup","input":{"q":"pwd"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_prev","content":[{"type":"text","text":"/home"}]}]},
			{"role":"user","content":"next question"}
		],
		"tools":[{"name":"lookup","description":"lookup something","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}],
		"tool_choice":{"type":"auto"},
		"thinking":{"type":"enabled","budget_tokens":2048}
	}`, relayE2EImageBase64)

	status, payload := s.relayCall(t, http.MethodPost, "/v1/messages", s.relayKey, "x-api-key", requestBody, map[string]string{"anthropic-version": "2023-06-01"})
	if status != http.StatusOK {
		t.Fatalf("anthropic->openai non-stream status = %d body=%s", status, payload)
	}
	response := relayE2EDecodeAnthropicMessage(t, payload)
	if response.Type != "message" || response.Role != "assistant" || response.Model != "provider/openai-upstream/gpt-reg" || response.StopReason != "tool_use" {
		t.Fatalf("anthropic response envelope = %s", payload)
	}
	if len(response.Content) != 3 {
		t.Fatalf("anthropic response content = %s", payload)
	}
	thinking := response.Content[0]
	if relayE2EString(t, thinking["type"]) != "thinking" || relayE2EString(t, thinking["thinking"]) != "openai thought" {
		t.Fatalf("anthropic response thinking = %v", thinking)
	}
	text := response.Content[1]
	if relayE2EString(t, text["type"]) != "text" || relayE2EString(t, text["text"]) != "openai upstream answer" {
		t.Fatalf("anthropic response text = %v", text)
	}
	toolUse := response.Content[2]
	if relayE2EString(t, toolUse["type"]) != "tool_use" || relayE2EString(t, toolUse["id"]) != "call_up_1" || relayE2EString(t, toolUse["name"]) != "lookup" {
		t.Fatalf("anthropic response tool_use = %v", toolUse)
	}
	if response.Usage.InputTokens != 20 || response.Usage.OutputTokens != 10 {
		t.Fatalf("anthropic response usage = %s", payload)
	}

	upstream := s.upstreams.captured(t, "/openai")
	if upstream.Headers.Get("Authorization") != "Bearer "+relayE2EOpenAIUpstreamKey {
		t.Fatalf("openai upstream authorization = %q", upstream.Headers.Get("Authorization"))
	}
	body := upstream.Body
	if relayE2EString(t, body["model"]) != "gpt-upstream-1" {
		t.Fatalf("openai upstream model = %v", body["model"])
	}
	if relayE2EString(t, body["reasoning_effort"]) != "medium" {
		t.Fatalf("openai upstream reasoning_effort = %v", body["reasoning_effort"])
	}
	if _, exists := body["temperature"]; exists {
		t.Fatalf("openai upstream must not send temperature with reasoning: %v", body)
	}
	messages := relayE2ESlice(t, body["messages"])
	if len(messages) != 5 {
		t.Fatalf("openai upstream messages = %v", body["messages"])
	}
	if relayE2EString(t, relayE2EMap(t, messages[0])["role"]) != "system" || relayE2EString(t, relayE2EMap(t, messages[0])["content"]) != "system prompt" {
		t.Fatalf("openai upstream system message = %v", messages[0])
	}
	userParts := relayE2ESlice(t, relayE2EMap(t, messages[1])["content"])
	if len(userParts) != 2 || relayE2EString(t, relayE2EMap(t, relayE2EMap(t, userParts[1])["image_url"])["url"]) != relayE2EImageDataURL {
		t.Fatalf("openai upstream user parts = %v", userParts)
	}
	assistant := relayE2EMap(t, messages[2])
	if relayE2EString(t, assistant["role"]) != "assistant" || relayE2EString(t, assistant["content"]) != "old answer" {
		t.Fatalf("openai upstream assistant = %v", assistant)
	}
	if _, exists := assistant["reasoning_content"]; exists {
		t.Fatalf("cross-source thinking must not be forwarded to openai upstream: %v", assistant)
	}
	toolCalls := relayE2ESlice(t, assistant["tool_calls"])
	if len(toolCalls) != 1 || relayE2EString(t, relayE2EMap(t, relayE2EMap(t, toolCalls[0])["function"])["name"]) != "lookup" || relayE2EString(t, relayE2EMap(t, relayE2EMap(t, toolCalls[0])["function"])["arguments"]) != `{"q":"pwd"}` {
		t.Fatalf("openai upstream tool calls = %v", toolCalls)
	}
	if relayE2EString(t, relayE2EMap(t, messages[3])["role"]) != "tool" || relayE2EString(t, relayE2EMap(t, messages[3])["content"]) != "/home" {
		t.Fatalf("openai upstream tool result = %v", messages[3])
	}
	if relayE2EString(t, relayE2EMap(t, messages[4])["content"]) != "next question" {
		t.Fatalf("openai upstream follow-up = %v", messages[4])
	}
	tools := relayE2ESlice(t, body["tools"])
	if len(tools) != 1 || relayE2EString(t, relayE2EMap(t, relayE2EMap(t, tools[0])["function"])["name"]) != "lookup" {
		t.Fatalf("openai upstream tools = %v", body["tools"])
	}

	// 流式：OpenAI 上游 SSE → Anthropic 客户端事件序列。
	streamBody := `{"model":"provider/openai-upstream/gpt-reg","stream":true,"max_tokens":128,"messages":[{"role":"user","content":"stream please"}]}`
	streamResponse := s.openRelayStream(t, "/v1/messages", streamBody)
	streamPayload, err := io.ReadAll(streamResponse.Body)
	_ = streamResponse.Body.Close()
	if err != nil {
		t.Fatalf("read anthropic stream error = %v", err)
	}
	if streamResponse.StatusCode != http.StatusOK {
		t.Fatalf("anthropic->openai stream status = %d body=%s", streamResponse.StatusCode, streamPayload)
	}
	stream := relayE2EDecodeAnthropicStream(t, streamPayload)
	if !stream.started || !stream.stopped || stream.stopReason != "tool_use" {
		t.Fatalf("anthropic stream lifecycle started=%v stopped=%v stop=%q body=%s", stream.started, stream.stopped, stream.stopReason, streamPayload)
	}
	if stream.thinking != "stream thought" || stream.text != "streamed answer" {
		t.Fatalf("anthropic stream thinking=%q text=%q body=%s", stream.thinking, stream.text, streamPayload)
	}
	if stream.toolUseID != "call_stream_1" || stream.toolUseName != "lookup" || stream.toolArguments != `{"q":"weather"}` {
		t.Fatalf("anthropic stream tool use id=%q name=%q args=%q body=%s", stream.toolUseID, stream.toolUseName, stream.toolArguments, streamPayload)
	}
}

func (s *relayE2EStack) verifyFlowFour(t *testing.T) {
	requestBody := `{"model":"group/fallback/auto","messages":[{"role":"user","content":"fallback please"}]}`
	status, payload := s.relayCall(t, http.MethodPost, "/v1/chat/completions", s.relayKey, "", requestBody, nil)
	if status != http.StatusOK {
		t.Fatalf("fallback group status = %d body=%s", status, payload)
	}
	response := relayE2EDecodeOpenAICompletion(t, payload)
	if len(response.Choices) != 1 || response.Choices[0].Message.Content == nil || *response.Choices[0].Message.Content != "fallback answer" {
		t.Fatalf("fallback response = %s", payload)
	}
	if !s.upstreams.wasCalled("/bad") || !s.upstreams.wasCalled("/good") {
		t.Fatalf("fallback members not both exercised: bad=%v good=%v", s.upstreams.wasCalled("/bad"), s.upstreams.wasCalled("/good"))
	}
}

func (s *relayE2EStack) verifyFlowFive(t *testing.T) {
	config := relayE2EDecodeData[types.RequestRecordConfig](t, s.directJSON(t, http.MethodPut, "/api/request-records/config", `{"enabled":true,"limit":50}`))
	if !config.Enabled {
		t.Fatalf("request record config = %#v", config)
	}
	requestBody := `{"model":"provider/openai-upstream/gpt-reg","messages":[{"role":"user","content":"record please"}]}`
	status, payload := s.relayCall(t, http.MethodPost, "/v1/chat/completions", s.relayKey, "", requestBody, nil)
	if status != http.StatusOK {
		t.Fatalf("recorded relay call status = %d body=%s", status, payload)
	}

	deadline := time.Now().Add(5 * time.Second)
	var summary *types.RequestRecordSummary
	for time.Now().Before(deadline) {
		records := relayE2EDecodeData[[]types.RequestRecordSummary](t, s.directGet(t, "/api/request-records"))
		for index := range records {
			if strings.Contains(records[index].URL, "/openai/chat/completions") {
				summary = &records[index]
				break
			}
		}
		if summary != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if summary == nil {
		t.Fatal("outbound upstream request record was not found")
	}
	record := relayE2EDecodeData[types.RequestRecord](t, s.directGet(t, "/api/request-records/"+summary.ID))
	if !strings.Contains(record.URL, s.upstream.URL+"/openai/chat/completions") {
		t.Fatalf("request record url = %q", record.URL)
	}
	if record.ResponseStatus != http.StatusOK {
		t.Fatalf("request record status = %d error=%q", record.ResponseStatus, record.Error)
	}
	if got := record.Headers["Authorization"]; got != relayE2ERedactedHeader {
		t.Fatalf("request record authorization = %q headers=%v", got, record.Headers)
	}
	if strings.Contains(record.Body, relayE2EOpenAIUpstreamKey) {
		t.Fatalf("request record body leaked upstream key: %s", record.Body)
	}
}

func (s *relayE2EStack) verifyFlowSix(t *testing.T) {
	requestBody := `{"model":"provider/slow-upstream/slow-reg","stream":true,"messages":[{"role":"user","content":"slow please"}]}`
	response := s.openRelayStream(t, "/v1/chat/completions", requestBody)
	if response.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		t.Fatalf("slow stream status = %d body=%s", response.StatusCode, payload)
	}

	disabled := relayE2EDecodeData[map[string]bool](t, s.directJSON(t, http.MethodPut, "/api/access/relay-keys/"+s.relayKeyID+"/disable", `{}`))
	if disabled["enabled"] {
		t.Fatalf("relay key disable response = %#v", disabled)
	}
	startedAt := time.Now()
	payload, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatalf("read cancelled stream error = %v", err)
	}
	elapsed := time.Since(startedAt)
	if elapsed > 2*time.Second {
		t.Fatalf("in-flight relay stream was not cancelled promptly: %v body=%s", elapsed, payload)
	}
	if !strings.Contains(string(payload), `"error"`) {
		t.Fatalf("cancelled stream missing error event: %s", payload)
	}
	select {
	case <-s.upstreams.slowFinished:
	case <-time.After(2 * time.Second):
		t.Fatal("slow upstream request was not cancelled")
	}

	status, body := s.relayCall(t, http.MethodGet, "/v1/models", s.relayKey, "", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("disabled relay key status = %d body=%s", status, body)
	}
	var unauthorized struct {
		Error struct {
			Message string  `json:"message"`
			Type    string  `json:"type"`
			Code    *string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &unauthorized); err != nil || unauthorized.Error.Message != "eucli-box relay key mismatch" || unauthorized.Error.Type != "authentication_error" || unauthorized.Error.Code == nil || *unauthorized.Error.Code != "invalid_api_key" {
		t.Fatalf("disabled relay key error body = %s", body)
	}
	// 等待 Flow 6 触发的异步请求留痕落盘完成，避免与 Windows 下 t.TempDir() 目录清理产生竞态。
	recordDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(recordDeadline) {
		records := relayE2EDecodeData[[]types.RequestRecordSummary](t, s.directGet(t, "/api/request-records"))
		found := false
		for index := range records {
			if strings.Contains(records[index].URL, "/slow/chat/completions") {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ----- 长期端口调用后的响应解码 -----

type relayE2EOpenAICompletion struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Role             string  `json:"role"`
			Content          *string `json:"content"`
			ReasoningContent string  `json:"reasoning_content"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func relayE2EDecodeOpenAICompletion(t *testing.T, payload []byte) relayE2EOpenAICompletion {
	t.Helper()
	var decoded relayE2EOpenAICompletion
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode openai completion error = %v body=%s", err, payload)
	}
	return decoded
}

type relayE2EAnthropicMessage struct {
	ID         string           `json:"id"`
	Type       string           `json:"type"`
	Role       string           `json:"role"`
	Model      string           `json:"model"`
	Content    []map[string]any `json:"content"`
	StopReason string           `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func relayE2EDecodeAnthropicMessage(t *testing.T, payload []byte) relayE2EAnthropicMessage {
	t.Helper()
	var decoded relayE2EAnthropicMessage
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode anthropic message error = %v body=%s", err, payload)
	}
	return decoded
}

type relayE2EOpenAIStream struct {
	content      string
	reasoning    string
	finishReason string
	role         string
	toolCalls    []struct {
		id        string
		name      string
		arguments string
	}
	done bool
}

func relayE2EDecodeOpenAIStream(t *testing.T, payload []byte) relayE2EOpenAIStream {
	t.Helper()
	stream := relayE2EOpenAIStream{}
	arguments := map[int]*strings.Builder{}
	for _, event := range relayE2EParseSSE(t, payload) {
		if event.Data == "[DONE]" {
			stream.done = true
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Role             string  `json:"role"`
					Content          *string `json:"content"`
					ReasoningContent *string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function *struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(event.Data), &chunk); err != nil {
			t.Fatalf("decode openai stream chunk error = %v data=%s", err, event.Data)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Role != "" {
				stream.role = choice.Delta.Role
			}
			if choice.Delta.Content != nil {
				stream.content += *choice.Delta.Content
			}
			if choice.Delta.ReasoningContent != nil {
				stream.reasoning += *choice.Delta.ReasoningContent
			}
			for _, call := range choice.Delta.ToolCalls {
				if call.Index == nil {
					continue
				}
				index := *call.Index
				for len(stream.toolCalls) <= index {
					stream.toolCalls = append(stream.toolCalls, struct {
						id        string
						name      string
						arguments string
					}{})
					arguments[len(stream.toolCalls)-1] = &strings.Builder{}
				}
				if call.ID != "" {
					stream.toolCalls[index].id = call.ID
				}
				if call.Function != nil {
					if call.Function.Name != "" {
						stream.toolCalls[index].name = call.Function.Name
					}
					arguments[index].WriteString(call.Function.Arguments)
				}
			}
			if choice.FinishReason != nil {
				stream.finishReason = *choice.FinishReason
			}
		}
	}
	for index := range stream.toolCalls {
		if builder := arguments[index]; builder != nil {
			stream.toolCalls[index].arguments = builder.String()
		}
	}
	return stream
}

type relayE2EAnthropicStream struct {
	started       bool
	stopped       bool
	stopReason    string
	thinking      string
	text          string
	toolUseID     string
	toolUseName   string
	toolArguments string
}

func relayE2EDecodeAnthropicStream(t *testing.T, payload []byte) relayE2EAnthropicStream {
	t.Helper()
	stream := relayE2EAnthropicStream{}
	blockTypes := map[int]string{}
	for _, event := range relayE2EParseSSE(t, payload) {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(event.Data), &decoded); err != nil {
			t.Fatalf("decode anthropic stream event error = %v event=%s data=%s", err, event.Name, event.Data)
		}
		switch event.Name {
		case "message_start":
			stream.started = true
		case "content_block_start":
			index := relayE2EInt(t, decoded["index"])
			block := relayE2EMap(t, decoded["content_block"])
			kind := relayE2EString(t, block["type"])
			blockTypes[index] = kind
			if kind == "tool_use" {
				stream.toolUseID = relayE2EString(t, block["id"])
				stream.toolUseName = relayE2EString(t, block["name"])
			}
		case "content_block_delta":
			index := relayE2EInt(t, decoded["index"])
			delta := relayE2EMap(t, decoded["delta"])
			switch relayE2EString(t, delta["type"]) {
			case "thinking_delta":
				stream.thinking += relayE2EString(t, delta["thinking"])
			case "text_delta":
				stream.text += relayE2EString(t, delta["text"])
			case "input_json_delta":
				if blockTypes[index] == "tool_use" {
					stream.toolArguments += relayE2EString(t, delta["partial_json"])
				}
			}
		case "message_delta":
			stream.stopReason = relayE2EString(t, relayE2EMap(t, decoded["delta"])["stop_reason"])
		case "message_stop":
			stream.stopped = true
		case "error":
			t.Fatalf("anthropic stream error event = %s", event.Data)
		}
	}
	return stream
}

// ----- 通用解码与断言辅助 -----

func relayE2EDecodeData[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var envelope struct {
		Data T `json:"data"`
	}
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("direct request status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Code == http.StatusNoContent {
		return envelope.Data
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response data error = %v body=%s", err, rec.Body.String())
	}
	return envelope.Data
}

type relayE2ESSEEvent struct {
	Name string
	Data string
}

func relayE2EParseSSE(t *testing.T, payload []byte) []relayE2ESSEEvent {
	t.Helper()
	events := []relayE2ESSEEvent{}
	name := ""
	for _, line := range strings.Split(string(payload), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "":
			name = ""
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			events = append(events, relayE2ESSEEvent{Name: name, Data: strings.TrimSpace(strings.TrimPrefix(line, "data:"))})
		}
	}
	return events
}

func relayE2EApplyCredential(request *http.Request, credential, headerName string) {
	if credential == "" {
		return
	}
	if headerName == "x-api-key" {
		request.Header.Set("x-api-key", credential)
		return
	}
	request.Header.Set("Authorization", "Bearer "+credential)
}

func relayE2EFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func relayE2EMap(t *testing.T, value any) map[string]any {
	t.Helper()
	typed, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected object, got %T: %v", value, value)
	}
	return typed
}

func relayE2ESlice(t *testing.T, value any) []any {
	t.Helper()
	typed, ok := value.([]any)
	if !ok {
		t.Fatalf("expected array, got %T: %v", value, value)
	}
	return typed
}

func relayE2EString(t *testing.T, value any) string {
	t.Helper()
	typed, ok := value.(string)
	if !ok {
		t.Fatalf("expected string, got %T: %v", value, value)
	}
	return typed
}

func relayE2EInt(t *testing.T, value any) int {
	t.Helper()
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	default:
		t.Fatalf("expected number, got %T: %v", value, value)
		return 0
	}
}

// ----- 本地上游模拟：真实 httptest.Server 同时扮演 OpenAI 与 Anthropic 服务端 -----

type relayE2ECapturedRequest struct {
	Headers http.Header
	Body    map[string]any
}

type relayE2EUpstream struct {
	mu           sync.Mutex
	requests     map[string]*relayE2ECapturedRequest
	slowFinished chan struct{}
}

func newRelayE2EUpstream() *relayE2EUpstream {
	return &relayE2EUpstream{
		requests:     map[string]*relayE2ECapturedRequest{},
		slowFinished: make(chan struct{}, 1),
	}
}

func (u *relayE2EUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	prefix := relayE2EPrefix(r.URL.Path)
	u.mu.Lock()
	u.requests[prefix] = &relayE2ECapturedRequest{Headers: r.Header.Clone(), Body: body}
	u.mu.Unlock()

	stream, _ := body["stream"].(bool)
	switch prefix {
	case "/openai":
		u.serveOpenAI(w, stream)
	case "/good":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_fallback","choices":[{"message":{"content":"fallback answer"}}]}`)
	case "/anthropic":
		u.serveAnthropic(w, stream)
	case "/bad":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"fallback member failed","type":"server_error"}}`)
	case "/slow":
		u.serveSlowStream(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (u *relayE2EUpstream) captured(t *testing.T, prefix string) *relayE2ECapturedRequest {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	request := u.requests[prefix]
	if request == nil {
		t.Fatalf("upstream %s was not called", prefix)
	}
	return request
}

func (u *relayE2EUpstream) wasCalled(prefix string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.requests[prefix] != nil
}

func (u *relayE2EUpstream) serveOpenAI(w http.ResponseWriter, stream bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_upstream_1","usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30},"choices":[{"message":{"content":"openai upstream answer","reasoning_content":"openai thought","tool_calls":[{"id":"call_up_1","function":{"name":"lookup","arguments":"{\"q\":\"date\"}"}}]}}]}`)
		return
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, event := range []string{
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"stream thought\"}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"content\":\"streamed \"}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_stream_1\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\"}}]}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"weather\\\"}\"}}]}}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
		"data: {\"id\":\"chatcmpl_stream_1\",\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":6}}\n\n",
		"data: [DONE]\n\n",
	} {
		_, _ = io.WriteString(w, event)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func (u *relayE2EUpstream) serveAnthropic(w http.ResponseWriter, stream bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_upstream_1","type":"message","role":"assistant","stop_reason":"tool_use","usage":{"input_tokens":12,"output_tokens":34},"content":[{"type":"thinking","thinking":"pondering upstream","signature":"sig-upstream"},{"type":"text","text":"upstream answer"},{"type":"tool_use","id":"toolu_up_1","name":"lookup","input":{"q":"date"}}]}`)
		return
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, event := range []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_stream_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-upstream-1\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":7,\"output_tokens\":0}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"stream thought\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"streamed \"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_stream_1\",\"name\":\"lookup\",\"input\":{}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"q\\\":\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"weather\\\"}\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":15}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	} {
		_, _ = io.WriteString(w, event)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// serveSlowStream 先推送一小段增量再挂起，等待调用方取消上游请求。
func (u *relayE2EUpstream) serveSlowStream(w http.ResponseWriter, r *http.Request) {
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_slow\",\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
	_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_slow\",\"choices\":[{\"delta\":{\"content\":\"slow \"}}]}\n\n")
	if flusher != nil {
		flusher.Flush()
	}
	select {
	case <-r.Context().Done():
	case <-time.After(10 * time.Second):
	}
	u.slowFinished <- struct{}{}
}

func relayE2EPrefix(path string) string {
	trimmed := strings.TrimPrefix(path, "/")
	if index := strings.IndexByte(trimmed, '/'); index >= 0 {
		return "/" + trimmed[:index]
	}
	return "/" + trimmed
}

// ----- 网关其余子系统的最小替身：本链路只验证中转路径 -----

type relayE2EUnusedSystems struct{}

func (relayE2EUnusedSystems) StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error) {
	return types.RunState{}, nil
}

func (relayE2EUnusedSystems) SubmitToolConfirmation(ctx context.Context, confirmation types.ToolConfirmation) error {
	return nil
}

func (relayE2EUnusedSystems) CancelRun(ctx context.Context, runID string) error { return nil }

func (relayE2EUnusedSystems) GetRun(ctx context.Context, runID string) (types.RunState, error) {
	return types.RunState{}, nil
}

func (relayE2EUnusedSystems) ListActiveRuns(ctx context.Context) ([]types.RunState, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) ListAsyncToolTasks(ctx context.Context, query types.AsyncToolTaskQuery) ([]types.AsyncToolTask, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) Subscribe(ctx context.Context) (<-chan types.RunEvent, func(), error) {
	return nil, func() {}, nil
}

func (relayE2EUnusedSystems) LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error) {
	return types.ConversationImageConfig{}, nil
}

func (relayE2EUnusedSystems) SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error) {
	return config, nil
}

func (relayE2EUnusedSystems) LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error) {
	return types.ToolAutoAsyncConfig{}, nil
}

func (relayE2EUnusedSystems) SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error) {
	return config, nil
}

func (relayE2EUnusedSystems) LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error) {
	return types.ToolParallelLimitConfig{}, nil
}

func (relayE2EUnusedSystems) SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error) {
	return config, nil
}

func (relayE2EUnusedSystems) SaveTool(ctx context.Context, tool types.ToolDefinition) error {
	return nil
}

func (relayE2EUnusedSystems) LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	return types.ToolDefinition{}, nil
}

func (relayE2EUnusedSystems) ListTools(ctx context.Context) ([]types.ToolSummary, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) ReorderTools(ctx context.Context, toolIDs []string) error { return nil }

func (relayE2EUnusedSystems) SaveToolUserSettings(ctx context.Context, toolID string, settings types.ToolUserSettings) (types.ToolDefinition, error) {
	return types.ToolDefinition{}, nil
}

func (relayE2EUnusedSystems) LoadToolConfigFiles(ctx context.Context, toolID string) ([]types.ToolConfigFile, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) LoadToolWorkDirectoryConfig(ctx context.Context) (types.ToolWorkDirectoryConfig, error) {
	return types.ToolWorkDirectoryConfig{}, nil
}

func (relayE2EUnusedSystems) SaveToolWorkDirectoryConfig(ctx context.Context, config types.ToolWorkDirectoryConfig) (types.ToolWorkDirectoryConfig, error) {
	return config, nil
}

func (relayE2EUnusedSystems) InstallTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) ImportToolPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) UpdateTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) ToolInstallState(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) CancelToolOperation(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) ListToolOperations(ctx context.Context) ([]types.ArtifactInstallState, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) ToolActivity(ctx context.Context, toolID string) (types.ArtifactActivityState, error) {
	return types.ArtifactActivityState{}, nil
}

func (relayE2EUnusedSystems) StopToolExecution(ctx context.Context, toolID string) (types.ToolStopResult, error) {
	return types.ToolStopResult{}, nil
}

func (relayE2EUnusedSystems) LoadPlaceholderLibrary(ctx context.Context) (types.PlaceholderLibrary, error) {
	return types.PlaceholderLibrary{}, nil
}

func (relayE2EUnusedSystems) SavePlaceholderLibrary(ctx context.Context, library types.PlaceholderLibrary) (types.PlaceholderLibrary, error) {
	return library, nil
}

func (relayE2EUnusedSystems) ReorderPlaceholders(ctx context.Context, names []string) (types.PlaceholderLibrary, error) {
	return types.PlaceholderLibrary{}, nil
}

func (relayE2EUnusedSystems) ResolveText(ctx context.Context, text string) (types.PlaceholderResolveResult, error) {
	return types.PlaceholderResolveResult{}, nil
}

func (relayE2EUnusedSystems) Problems(ctx context.Context) ([]types.PlaceholderProblem, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) DependencyTree(ctx context.Context, name string) (types.PlaceholderDependencyNode, error) {
	return types.PlaceholderDependencyNode{}, nil
}

func (relayE2EUnusedSystems) ListPlugins(ctx context.Context) ([]types.SystemPluginSummary, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) ReorderPlugins(ctx context.Context, pluginIDs []string) error {
	return nil
}

func (relayE2EUnusedSystems) LoadPlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	return types.SystemPluginView{}, nil
}

func (relayE2EUnusedSystems) SavePluginUserConfig(ctx context.Context, pluginID string, config types.SystemPluginUserConfig) (types.SystemPluginView, error) {
	return types.SystemPluginView{}, nil
}

func (relayE2EUnusedSystems) EnablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	return types.SystemPluginView{}, nil
}

func (relayE2EUnusedSystems) DisablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	return types.SystemPluginView{}, nil
}

func (relayE2EUnusedSystems) AvailablePlaceholderInterfaces(ctx context.Context, library types.PlaceholderLibrary) ([]types.SystemPluginAvailablePlaceholderInterface, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) CreatePlaceholderFromInterface(ctx context.Context, library types.PlaceholderLibrary, pluginID string, interfaceID string) (types.PlaceholderLibrary, error) {
	return library, nil
}

func (relayE2EUnusedSystems) InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{}, nil
}

func (relayE2EUnusedSystems) ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error) {
	return nil, nil
}

func (relayE2EUnusedSystems) PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error) {
	return types.ArtifactActivityState{}, nil
}

func (relayE2EUnusedSystems) GenerateStickerName(ctx context.Context, request types.StickerNameRequest) (types.StickerNameResult, error) {
	return types.StickerNameResult{}, nil
}

func (relayE2EUnusedSystems) GenerateChatTitle(ctx context.Context, request types.ChatTitleRequest) (types.ChatTitleResult, error) {
	return types.ChatTitleResult{}, nil
}

func (relayE2EUnusedSystems) FixMermaidInMessage(ctx context.Context, request types.MermaidFixRequest) (types.MermaidFixResult, error) {
	return types.MermaidFixResult{}, nil
}

func (relayE2EUnusedSystems) ListInstallations(ctx context.Context) (types.ArtifactInstallationList, error) {
	return types.ArtifactInstallationList{}, nil
}

func (relayE2EUnusedSystems) ListCandidates(ctx context.Context, kind string) (types.ArtifactCandidateList, error) {
	return types.ArtifactCandidateList{}, nil
}
