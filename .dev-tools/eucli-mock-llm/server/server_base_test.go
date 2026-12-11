package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devtools/eucli-mock-llm/engine"
)

const (
	baseTestSharedKey    = "mock-shared-upstream-key"
	baseTestOpenAIKey    = "mock-openai-upstream-key"
	baseTestAnthropicKey = "mock-anthropic-upstream-key"
	baseTestDefaultFault = "mock upstream fault injected"
)

// baseTestEngine 构造测试用引擎，校验失败直接终止测试。
func baseTestEngine(t *testing.T, models []engine.ModelSpec, scenarios []engine.Scenario) *engine.Engine {
	t.Helper()
	eng, err := engine.New(models, scenarios)
	if err != nil {
		t.Fatalf("构建测试引擎失败：%v", err)
	}
	return eng
}

// baseTestModels 按 ID 列表构造模型配置。
func baseTestModels(ids ...string) []engine.ModelSpec {
	models := make([]engine.ModelSpec, 0, len(ids))
	for _, id := range ids {
		models = append(models, engine.ModelSpec{ID: id})
	}
	return models
}

// baseTestScenario 构造一个按触发词匹配的单轮场景。
func baseTestScenario(id, trigger string) engine.Scenario {
	return engine.Scenario{
		ID:    id,
		Name:  id,
		Match: engine.MatchRule{Triggers: []string{trigger}},
		Reply: &engine.TurnPlan{Content: "reply:" + id},
	}
}

// baseTestFallbackScenario 构造一个兜底场景。
func baseTestFallbackScenario(id string) engine.Scenario {
	return engine.Scenario{
		ID:    id,
		Name:  id,
		Match: engine.MatchRule{Fallback: true},
		Reply: &engine.TurnPlan{Content: id},
	}
}

// baseTestServer 构造测试用服务端。
func baseTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("构造测试服务端失败：%v", err)
	}
	return srv
}

// baseTestServe 直接驱动 HTTP 处理器并返回响应记录器。
func baseTestServe(
	t *testing.T,
	handler http.Handler,
	method string,
	target string,
	headers map[string]string,
	body string,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

// baseTestDecodeJSON 解析 JSON 响应体。
func baseTestDecodeJSON(t *testing.T, data []byte, target any) {
	t.Helper()
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("解析 JSON 响应失败：%v，响应内容：%s", err, data)
	}
}

// baseTestHTTPGet 通过真实 HTTP 客户端发起 GET 请求并读取完整响应体。
func baseTestHTTPGet(t *testing.T, client *http.Client, target string, headers map[string]string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("构造 HTTP 请求失败：%v", err)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("请求 %s 失败：%v", target, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取 %s 响应体失败：%v", target, err)
	}
	return response.StatusCode, data
}

func TestNewRequiresEngine(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatalf("缺少 Engine 时 New 应当返回错误")
	}
	if _, err := Start("127.0.0.1:0", Config{}); err == nil {
		t.Fatalf("缺少 Engine 时 Start 应当返回错误")
	}
}

func TestStartLifecycle(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels("mock-gpt", "mock-claude"), []engine.Scenario{
		baseTestScenario("hello", "hello"),
		baseTestFallbackScenario("fallback"),
	})
	running, err := Start("127.0.0.1:0", Config{Engine: eng})
	if err != nil {
		t.Fatalf("启动仿真服务端失败：%v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = running.Close(closeCtx)
	})

	for name, value := range map[string]string{
		"Addr":             running.Addr,
		"BaseURL":          running.BaseURL,
		"OpenAIBaseURL":    running.OpenAIBaseURL,
		"AnthropicBaseURL": running.AnthropicBaseURL,
	} {
		if strings.TrimSpace(value) == "" {
			t.Fatalf("RunningServer.%s 不能为空", name)
		}
	}
	if running.Server == nil {
		t.Fatalf("RunningServer.Server 不能为空")
	}
	if !strings.HasPrefix(running.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("BaseURL = %q，期望以 http://127.0.0.1: 开头", running.BaseURL)
	}
	if running.BaseURL != "http://"+running.Addr {
		t.Fatalf("BaseURL = %q 与 Addr = %q 不匹配", running.BaseURL, running.Addr)
	}
	if running.OpenAIBaseURL != running.BaseURL+"/openai/v1" {
		t.Fatalf("OpenAIBaseURL = %q 不符合预期", running.OpenAIBaseURL)
	}
	if running.AnthropicBaseURL != running.BaseURL+"/anthropic/v1" {
		t.Fatalf("AnthropicBaseURL = %q 不符合预期", running.AnthropicBaseURL)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	status, body := baseTestHTTPGet(t, client, running.BaseURL+"/health", nil)
	if status != http.StatusOK {
		t.Fatalf("/health 状态码 = %d，期望 200，响应：%s", status, body)
	}
	var health healthSnapshot
	baseTestDecodeJSON(t, body, &health)
	if health.Status != "ok" || health.Models != 2 || health.Scenarios != 2 {
		t.Fatalf("/health 响应不符合预期：%+v", health)
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := running.Close(closeCtx); err != nil {
		t.Fatalf("优雅关闭失败：%v", err)
	}
}

func TestListenerAddressNormalization(t *testing.T) {
	cases := []struct {
		name     string
		addr     net.Addr
		wantAddr string
		wantBase string
	}{
		{
			name:     "IPv4 回环",
			addr:     &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 18080},
			wantAddr: "127.0.0.1:18080",
			wantBase: "http://127.0.0.1:18080",
		},
		{
			name:     "IPv4 通配",
			addr:     &net.TCPAddr{IP: net.IPv4zero, Port: 18081},
			wantAddr: "127.0.0.1:18081",
			wantBase: "http://127.0.0.1:18081",
		},
		{
			name:     "IPv6 通配",
			addr:     &net.TCPAddr{IP: net.IPv6unspecified, Port: 18082},
			wantAddr: "127.0.0.1:18082",
			wantBase: "http://127.0.0.1:18082",
		},
		{
			name:     "IPv6 回环",
			addr:     &net.TCPAddr{IP: net.ParseIP("::1"), Port: 18083},
			wantAddr: "[::1]:18083",
			wantBase: "http://[::1]:18083",
		},
		{
			name:     "空 IP",
			addr:     &net.TCPAddr{Port: 18084},
			wantAddr: "127.0.0.1:18084",
			wantBase: "http://127.0.0.1:18084",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := listenerAddress(testCase.addr); got != testCase.wantAddr {
				t.Fatalf("listenerAddress() = %q，期望 %q", got, testCase.wantAddr)
			}
			if got := listenerBaseURL(testCase.addr); got != testCase.wantBase {
				t.Fatalf("listenerBaseURL() = %q，期望 %q", got, testCase.wantBase)
			}
		})
	}
}

func TestAdminHealthAndScenarios(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels("mock-gpt", "mock-claude"), []engine.Scenario{
		baseTestScenario("alpha", "@alpha"),
		baseTestFallbackScenario("fallback"),
	})
	srv := baseTestServer(t, Config{Engine: eng})
	handler := srv.Handler()

	healthRecorder := baseTestServe(t, handler, http.MethodGet, "/health", nil, "")
	if healthRecorder.Code != http.StatusOK {
		t.Fatalf("/health 状态码 = %d，期望 200", healthRecorder.Code)
	}
	if contentType := healthRecorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Fatalf("/health Content-Type = %q", contentType)
	}
	var health healthSnapshot
	baseTestDecodeJSON(t, healthRecorder.Body.Bytes(), &health)
	if health.Status != "ok" || health.Models != 2 || health.Scenarios != 2 {
		t.Fatalf("/health 响应不符合预期：%+v", health)
	}

	scenarioRecorder := baseTestServe(t, handler, http.MethodGet, "/_mock/scenarios", nil, "")
	if scenarioRecorder.Code != http.StatusOK {
		t.Fatalf("/_mock/scenarios 状态码 = %d，期望 200", scenarioRecorder.Code)
	}
	var scenarios scenarioListPayload
	baseTestDecodeJSON(t, scenarioRecorder.Body.Bytes(), &scenarios)
	summaries := eng.Scenarios()
	if len(scenarios.Scenarios) != len(summaries) {
		t.Fatalf("/_mock/scenarios 场景数 = %d，期望 %d", len(scenarios.Scenarios), len(summaries))
	}
	for index := range summaries {
		if scenarios.Scenarios[index].ID != summaries[index].ID {
			t.Fatalf("场景 %d ID = %q，期望 %q", index, scenarios.Scenarios[index].ID, summaries[index].ID)
		}
	}
}

func TestAdminRequestObservation(t *testing.T) {
	srv := baseTestServer(t, Config{
		Engine: baseTestEngine(t, baseTestModels("mock-gpt"), []engine.Scenario{baseTestFallbackScenario("fallback")}),
	})
	observer := srv.Observer()
	observer.Record(engine.CapturedRequest{Path: "/one"})
	observer.Record(engine.CapturedRequest{Path: "/two"})
	observer.Record(engine.CapturedRequest{Path: "/three"})
	handler := srv.Handler()

	allRecorder := baseTestServe(t, handler, http.MethodGet, "/_mock/requests", nil, "")
	if allRecorder.Code != http.StatusOK {
		t.Fatalf("/_mock/requests 状态码 = %d，期望 200", allRecorder.Code)
	}
	var all requestListPayload
	baseTestDecodeJSON(t, allRecorder.Body.Bytes(), &all)
	if len(all.Requests) != 3 {
		t.Fatalf("请求记录数 = %d，期望 3", len(all.Requests))
	}
	wantPaths := []string{"/one", "/two", "/three"}
	for index, want := range wantPaths {
		if all.Requests[index].Path != want {
			t.Fatalf("请求记录 %d Path = %q，期望 %q", index, all.Requests[index].Path, want)
		}
	}

	limitedRecorder := baseTestServe(t, handler, http.MethodGet, "/_mock/requests?limit=2", nil, "")
	if limitedRecorder.Code != http.StatusOK {
		t.Fatalf("limit=2 状态码 = %d，期望 200", limitedRecorder.Code)
	}
	var limited requestListPayload
	baseTestDecodeJSON(t, limitedRecorder.Body.Bytes(), &limited)
	if len(limited.Requests) != 2 || limited.Requests[0].Path != "/two" || limited.Requests[1].Path != "/three" {
		t.Fatalf("limit=2 结果不符合预期：%+v", limited.Requests)
	}

	emptyLimitRecorder := baseTestServe(t, handler, http.MethodGet, "/_mock/requests?limit=", nil, "")
	if emptyLimitRecorder.Code != http.StatusOK {
		t.Fatalf("空 limit 状态码 = %d，期望 200", emptyLimitRecorder.Code)
	}
	var emptyLimit requestListPayload
	baseTestDecodeJSON(t, emptyLimitRecorder.Body.Bytes(), &emptyLimit)
	if len(emptyLimit.Requests) != 3 {
		t.Fatalf("空 limit 应返回全部记录，实际 %d 条", len(emptyLimit.Requests))
	}

	for _, target := range []string{"/_mock/requests?limit=abc", "/_mock/requests?limit=-1"} {
		invalidRecorder := baseTestServe(t, handler, http.MethodGet, target, nil, "")
		if invalidRecorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d，期望 400", target, invalidRecorder.Code)
		}
		var invalid adminErrorPayload
		baseTestDecodeJSON(t, invalidRecorder.Body.Bytes(), &invalid)
		if strings.TrimSpace(invalid.Error) == "" {
			t.Fatalf("%s 未返回明确的错误信息", target)
		}
	}

	resetRecorder := baseTestServe(t, handler, http.MethodDelete, "/_mock/requests", nil, "")
	if resetRecorder.Code != http.StatusNoContent {
		t.Fatalf("DELETE /_mock/requests 状态码 = %d，期望 204", resetRecorder.Code)
	}
	if resetRecorder.Body.Len() != 0 {
		t.Fatalf("DELETE /_mock/requests 不应返回响应体，实际：%s", resetRecorder.Body.String())
	}

	afterResetRecorder := baseTestServe(t, handler, http.MethodGet, "/_mock/requests", nil, "")
	var afterReset requestListPayload
	baseTestDecodeJSON(t, afterResetRecorder.Body.Bytes(), &afterReset)
	if len(afterReset.Requests) != 0 {
		t.Fatalf("复位后请求记录数 = %d，期望 0", len(afterReset.Requests))
	}
}

func TestAdminReload(t *testing.T) {
	original := baseTestEngine(t, baseTestModels("mock-gpt"), []engine.Scenario{
		baseTestScenario("base", "@base"),
		baseTestFallbackScenario("fallback"),
	})

	unconfigured := baseTestServer(t, Config{Engine: original})
	unconfiguredRecorder := baseTestServe(t, unconfigured.Handler(), http.MethodPost, "/_mock/reload", nil, "")
	if unconfiguredRecorder.Code != http.StatusNotImplemented {
		t.Fatalf("未配置热重载时状态码 = %d，期望 501", unconfiguredRecorder.Code)
	}
	var unconfiguredError adminErrorPayload
	baseTestDecodeJSON(t, unconfiguredRecorder.Body.Bytes(), &unconfiguredError)
	if strings.TrimSpace(unconfiguredError.Error) == "" {
		t.Fatalf("未配置热重载时未返回错误信息")
	}

	reloadFailure := errors.New("mock reload failure")
	failing := baseTestServer(t, Config{
		Engine:     original,
		ReloadFunc: func() (*engine.Engine, error) { return nil, reloadFailure },
	})
	failingRecorder := baseTestServe(t, failing.Handler(), http.MethodPost, "/_mock/reload", nil, "")
	if failingRecorder.Code != http.StatusBadRequest {
		t.Fatalf("热重载失败时状态码 = %d，期望 400", failingRecorder.Code)
	}
	if failing.Engine() != original {
		t.Fatalf("热重载失败后不得替换原引擎")
	}

	nilEngine := baseTestServer(t, Config{
		Engine:     original,
		ReloadFunc: func() (*engine.Engine, error) { return nil, nil },
	})
	nilRecorder := baseTestServe(t, nilEngine.Handler(), http.MethodPost, "/_mock/reload", nil, "")
	if nilRecorder.Code != http.StatusBadRequest {
		t.Fatalf("热重载返回空引擎时状态码 = %d，期望 400", nilRecorder.Code)
	}
	if nilEngine.Engine() != original {
		t.Fatalf("热重载返回空引擎后不得替换原引擎")
	}

	reloaded := baseTestEngine(t, baseTestModels("mock-claude"), []engine.Scenario{
		baseTestScenario("reloaded", "@reloaded"),
	})
	succeeding := baseTestServer(t, Config{
		Engine:     original,
		ReloadFunc: func() (*engine.Engine, error) { return reloaded, nil },
	})
	succeedingRecorder := baseTestServe(t, succeeding.Handler(), http.MethodPost, "/_mock/reload", nil, "")
	if succeedingRecorder.Code != http.StatusOK {
		t.Fatalf("热重载成功时状态码 = %d，期望 200，响应：%s",
			succeedingRecorder.Code, succeedingRecorder.Body.String())
	}
	var reloadResult reloadPayload
	baseTestDecodeJSON(t, succeedingRecorder.Body.Bytes(), &reloadResult)
	if !reloadResult.Reloaded || reloadResult.Models != 1 || reloadResult.Scenarios != 1 {
		t.Fatalf("热重载响应不符合预期：%+v", reloadResult)
	}
	if succeeding.Engine() != reloaded {
		t.Fatalf("热重载成功后引擎未替换为新实例")
	}

	scenarioRecorder := baseTestServe(t, succeeding.Handler(), http.MethodGet, "/_mock/scenarios", nil, "")
	var scenarios scenarioListPayload
	baseTestDecodeJSON(t, scenarioRecorder.Body.Bytes(), &scenarios)
	if len(scenarios.Scenarios) != 1 || scenarios.Scenarios[0].ID != "reloaded" {
		t.Fatalf("热重载后场景未立即生效：%+v", scenarios.Scenarios)
	}

	healthRecorder := baseTestServe(t, succeeding.Handler(), http.MethodGet, "/health", nil, "")
	var health healthSnapshot
	baseTestDecodeJSON(t, healthRecorder.Body.Bytes(), &health)
	if health.Models != 1 || health.Scenarios != 1 {
		t.Fatalf("热重载后 /health 未反映新配置：%+v", health)
	}

	turn, err := succeeding.Engine().Resolve(engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-claude",
		Messages: []engine.Message{{Role: "user", Text: "please use @reloaded now"}},
	})
	if err != nil {
		t.Fatalf("热重载后解析新场景失败：%v", err)
	}
	if turn.ScenarioID != "reloaded" {
		t.Fatalf("热重载后命中场景 = %q，期望 reloaded", turn.ScenarioID)
	}
}

func TestAdminReloadConcurrent(t *testing.T) {
	first := baseTestEngine(t, baseTestModels("mock-gpt"), []engine.Scenario{
		baseTestScenario("first", "@first"),
		baseTestFallbackScenario("fallback-first"),
	})
	second := baseTestEngine(t, baseTestModels("mock-claude"), []engine.Scenario{
		baseTestScenario("second", "@second"),
		baseTestFallbackScenario("fallback-second"),
	})
	var reloadCounter atomic.Int64
	srv := baseTestServer(t, Config{
		Engine: first,
		ReloadFunc: func() (*engine.Engine, error) {
			if reloadCounter.Add(1)%2 == 0 {
				return first, nil
			}
			return second, nil
		},
	})
	handler := srv.Handler()

	const (
		workers    = 4
		iterations = 10
	)
	var waitGroup sync.WaitGroup
	failures := make(chan string, workers*iterations*4)
	for worker := 0; worker < workers; worker++ {
		waitGroup.Add(2)
		go func() {
			defer waitGroup.Done()
			for index := 0; index < iterations; index++ {
				recorder := baseTestServe(t, handler, http.MethodPost, "/_mock/reload", nil, "")
				if recorder.Code != http.StatusOK {
					failures <- fmt.Sprintf("并发热重载状态码 = %d，响应：%s", recorder.Code, recorder.Body.String())
				}
			}
		}()
		go func() {
			defer waitGroup.Done()
			for index := 0; index < iterations; index++ {
				for _, target := range []string{"/health", "/_mock/scenarios", "/_mock/requests"} {
					recorder := baseTestServe(t, handler, http.MethodGet, target, nil, "")
					if recorder.Code != http.StatusOK {
						failures <- fmt.Sprintf("并发读取 %s 状态码 = %d", target, recorder.Code)
					}
				}
			}
		}()
	}
	waitGroup.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

func TestAuthChecks(t *testing.T) {
	eng := baseTestEngine(t, baseTestModels("mock-gpt"), []engine.Scenario{baseTestFallbackScenario("fallback")})
	buildRequest := func(headers map[string]string) *http.Request {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		return request
	}

	unprotected := baseTestServer(t, Config{Engine: eng})
	if !unprotected.checkOpenAIAuth(buildRequest(nil)) {
		t.Fatalf("未配置密钥时 OpenAI 请求应直接放行")
	}
	if !unprotected.checkAnthropicAuth(buildRequest(nil)) {
		t.Fatalf("未配置密钥时 Anthropic 请求应直接放行")
	}

	shared := baseTestServer(t, Config{Engine: eng, APIKey: baseTestSharedKey})
	if !shared.checkOpenAIAuth(buildRequest(map[string]string{
		"Authorization": "Bearer " + baseTestSharedKey,
	})) {
		t.Fatalf("OpenAI 通用密钥校验应通过")
	}
	if shared.checkOpenAIAuth(buildRequest(map[string]string{"Authorization": "Bearer wrong-key"})) {
		t.Fatalf("OpenAI 错误密钥应被拒绝")
	}
	if shared.checkOpenAIAuth(buildRequest(nil)) {
		t.Fatalf("OpenAI 缺少密钥应被拒绝")
	}
	if !shared.checkAnthropicAuth(buildRequest(map[string]string{"x-api-key": baseTestSharedKey})) {
		t.Fatalf("Anthropic x-api-key 通用密钥校验应通过")
	}
	if !shared.checkAnthropicAuth(buildRequest(map[string]string{
		"Authorization": "Bearer " + baseTestSharedKey,
	})) {
		t.Fatalf("Anthropic Bearer 通用密钥校验应通过")
	}
	if shared.checkAnthropicAuth(buildRequest(map[string]string{"x-api-key": "wrong-key"})) {
		t.Fatalf("Anthropic 错误密钥应被拒绝")
	}

	dedicated := baseTestServer(t, Config{
		Engine:       eng,
		APIKey:       baseTestSharedKey,
		OpenAIKey:    baseTestOpenAIKey,
		AnthropicKey: baseTestAnthropicKey,
	})
	if !dedicated.checkOpenAIAuth(buildRequest(map[string]string{
		"Authorization": "Bearer " + baseTestOpenAIKey,
	})) {
		t.Fatalf("OpenAI 专用密钥校验应通过")
	}
	if dedicated.checkOpenAIAuth(buildRequest(map[string]string{
		"Authorization": "Bearer " + baseTestSharedKey,
	})) {
		t.Fatalf("配置专用密钥后通用密钥不应再被接受")
	}
	if !dedicated.checkAnthropicAuth(buildRequest(map[string]string{"x-api-key": baseTestAnthropicKey})) {
		t.Fatalf("Anthropic 专用 x-api-key 校验应通过")
	}
	if !dedicated.checkAnthropicAuth(buildRequest(map[string]string{
		"Authorization": "Bearer " + baseTestAnthropicKey,
	})) {
		t.Fatalf("Anthropic 专用 Bearer 校验应通过")
	}
	if dedicated.checkAnthropicAuth(buildRequest(map[string]string{"x-api-key": baseTestSharedKey})) {
		t.Fatalf("配置专用密钥后通用密钥不应再被 Anthropic 接受")
	}
}

func TestNormalizeFault(t *testing.T) {
	cases := []struct {
		name        string
		fault       *engine.FaultPlan
		wantStatus  int
		wantType    string
		wantMessage string
		wantAfter   int
	}{
		{
			name:        "空方案使用默认值",
			fault:       nil,
			wantStatus:  http.StatusInternalServerError,
			wantType:    "api_error",
			wantMessage: baseTestDefaultFault,
			wantAfter:   2,
		},
		{
			name:        "仅模式使用默认值",
			fault:       &engine.FaultPlan{Mode: engine.FaultHTTPError},
			wantStatus:  http.StatusInternalServerError,
			wantType:    "api_error",
			wantMessage: baseTestDefaultFault,
			wantAfter:   2,
		},
		{
			name:        "429 推导限流错误",
			fault:       &engine.FaultPlan{Mode: engine.FaultHTTPError, StatusCode: http.StatusTooManyRequests},
			wantStatus:  http.StatusTooManyRequests,
			wantType:    "rate_limit_error",
			wantMessage: baseTestDefaultFault,
			wantAfter:   2,
		},
		{
			name:        "401 推导鉴权错误",
			fault:       &engine.FaultPlan{Mode: engine.FaultHTTPError, StatusCode: http.StatusUnauthorized},
			wantStatus:  http.StatusUnauthorized,
			wantType:    "authentication_error",
			wantMessage: baseTestDefaultFault,
			wantAfter:   2,
		},
		{
			name: "显式字段全部生效",
			fault: &engine.FaultPlan{
				Mode:         engine.FaultMidStreamError,
				StatusCode:   418,
				ErrorType:    "teapot_error",
				ErrorMessage: "custom failure",
				AfterChunks:  7,
			},
			wantStatus:  418,
			wantType:    "teapot_error",
			wantMessage: "custom failure",
			wantAfter:   7,
		},
		{
			name: "非正数回退默认值",
			fault: &engine.FaultPlan{
				Mode:        engine.FaultMidStreamDrop,
				StatusCode:  -1,
				AfterChunks: -3,
			},
			wantStatus:  http.StatusInternalServerError,
			wantType:    "api_error",
			wantMessage: baseTestDefaultFault,
			wantAfter:   2,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			status, errType, errMsg, afterChunks := normalizeFault(testCase.fault)
			if status != testCase.wantStatus {
				t.Fatalf("status = %d，期望 %d", status, testCase.wantStatus)
			}
			if errType != testCase.wantType {
				t.Fatalf("errType = %q，期望 %q", errType, testCase.wantType)
			}
			if errMsg != testCase.wantMessage {
				t.Fatalf("errMsg = %q，期望 %q", errMsg, testCase.wantMessage)
			}
			if afterChunks != testCase.wantAfter {
				t.Fatalf("afterChunks = %d，期望 %d", afterChunks, testCase.wantAfter)
			}
		})
	}
}

func TestSharedModelsRouting(t *testing.T) {
	srv := baseTestServer(t, Config{
		Engine: baseTestEngine(t, baseTestModels("mock-gpt", "mock-claude"), nil),
	})
	handler := srv.Handler()

	openAIRecorder := baseTestServe(t, handler, http.MethodGet, "/v1/models", nil, "")
	baseTestAssertModelsProtocol(t, openAIRecorder, engine.ProtocolOpenAI)

	anthropicRecorder := baseTestServe(t, handler, http.MethodGet, "/v1/models", map[string]string{
		"anthropic-version": "2023-06-01",
	}, "")
	baseTestAssertModelsProtocol(t, anthropicRecorder, engine.ProtocolAnthropic)
}

// baseTestAssertModelsProtocol 校验 /v1/models 命中的协议处理器：
// T03a 阶段两端点均为 501 占位，T03b/T03c 合入后改为校验各自原生响应结构。
func baseTestAssertModelsProtocol(t *testing.T, recorder *httptest.ResponseRecorder, protocol string) {
	t.Helper()
	switch recorder.Code {
	case http.StatusOK:
		var payload map[string]json.RawMessage
		baseTestDecodeJSON(t, recorder.Body.Bytes(), &payload)
		if protocol == engine.ProtocolOpenAI {
			if _, exists := payload["object"]; !exists {
				t.Fatalf("OpenAI 模型列表缺少 object 字段：%s", recorder.Body.String())
			}
			return
		}
		if _, exists := payload["has_more"]; !exists {
			t.Fatalf("Anthropic 模型列表缺少 has_more 字段：%s", recorder.Body.String())
		}
	case http.StatusNotImplemented:
		if !strings.Contains(strings.ToLower(recorder.Body.String()), protocol) {
			t.Fatalf("占位响应未命中 %s 处理器：%s", protocol, recorder.Body.String())
		}
	default:
		t.Fatalf("模型列表返回意外状态码 %d：%s", recorder.Code, recorder.Body.String())
	}
}

func TestRecordObserved(t *testing.T) {
	observer := engine.NewObserver(4)
	start := time.Now()
	recordObserved(observer, start, engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Path:     "/openai/v1/chat/completions",
		Model:    "mock-gpt",
		Stream:   true,
		Headers: map[string]string{
			"Authorization": "Bearer " + baseTestSharedKey,
			"Content-Type":  "application/json",
		},
		RawBody: []byte(`{"model":"mock-gpt"}`),
	}, engine.ResolvedTurn{ScenarioID: "observed", ToolRound: 2}, http.StatusOK, true)

	entries := observer.Recent(0)
	if len(entries) != 1 {
		t.Fatalf("观测记录数 = %d，期望 1", len(entries))
	}
	entry := entries[0]
	if entry.Protocol != engine.ProtocolOpenAI || entry.Path != "/openai/v1/chat/completions" ||
		entry.Model != "mock-gpt" || !entry.Stream {
		t.Fatalf("观测到的请求元数据不符合预期：%+v", entry)
	}
	if entry.MatchedScenarioID != "observed" || entry.ToolRound != 2 {
		t.Fatalf("观测到的场景信息不符合预期：%+v", entry)
	}
	if entry.StatusCode != http.StatusOK || !entry.Cancelled {
		t.Fatalf("观测到的结果状态不符合预期：%+v", entry)
	}
	if !entry.Timestamp.Equal(start) || entry.DurationMs < 0 {
		t.Fatalf("观测到的时间信息不符合预期：%+v", entry)
	}
	if entry.RawBody != `{"model":"mock-gpt"}` {
		t.Fatalf("观测到的原始请求体 = %q", entry.RawBody)
	}
	if strings.Contains(entry.Headers["Authorization"], baseTestSharedKey) {
		t.Fatalf("观测记录泄露了鉴权密钥：%+v", entry.Headers)
	}
	if entry.Headers["Content-Type"] != "application/json" {
		t.Fatalf("观测到的非敏感请求头不符合预期：%+v", entry.Headers)
	}
}

func TestHTTPHelpers(t *testing.T) {
	srv := baseTestServer(t, Config{
		Engine: baseTestEngine(t, baseTestModels("mock-gpt"), nil),
	})

	if first := srv.nextID("chatcmpl-mock-"); first != "chatcmpl-mock-1" {
		t.Fatalf("nextID 首个 ID = %q，期望 chatcmpl-mock-1", first)
	}
	if second := srv.nextID("chatcmpl-mock-"); second != "chatcmpl-mock-2" {
		t.Fatalf("nextID 第二个 ID = %q，期望 chatcmpl-mock-2", second)
	}
	if id := srv.nextID("msg_mock_"); id != "msg_mock_3" {
		t.Fatalf("nextID 应跨前缀共享序号，实际 %q", id)
	}

	if flattened := flattenHeaders(nil); flattened != nil {
		t.Fatalf("空请求头应返回 nil，实际 %+v", flattened)
	}
	flattened := flattenHeaders(http.Header{
		"X-Multi":      {"first", "second"},
		"Content-Type": {"application/json"},
	})
	if len(flattened) != 2 {
		t.Fatalf("flattenHeaders 结果数量 = %d，期望 2", len(flattened))
	}
	if flattened["X-Multi"] != "first" {
		t.Fatalf("flattenHeaders 应取首值，实际 %q", flattened["X-Multi"])
	}
	if flattened["Content-Type"] != "application/json" {
		t.Fatalf("flattenHeaders 拷贝结果不符合预期：%+v", flattened)
	}

	jsonRecorder := httptest.NewRecorder()
	writeJSON(jsonRecorder, http.StatusCreated, map[string]string{"hello": "world"})
	if jsonRecorder.Code != http.StatusCreated {
		t.Fatalf("writeJSON 状态码 = %d，期望 201", jsonRecorder.Code)
	}
	if contentType := jsonRecorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Fatalf("writeJSON Content-Type = %q", contentType)
	}
	var decoded map[string]string
	baseTestDecodeJSON(t, jsonRecorder.Body.Bytes(), &decoded)
	if decoded["hello"] != "world" {
		t.Fatalf("writeJSON 响应体不符合预期：%+v", decoded)
	}

	sseRecorder := httptest.NewRecorder()
	flusher := prepareSSE(sseRecorder)
	if sseRecorder.Code != http.StatusOK {
		t.Fatalf("prepareSSE 状态码 = %d，期望 200", sseRecorder.Code)
	}
	for header, want := range map[string]string{
		"Content-Type":      "text/event-stream; charset=utf-8",
		"Cache-Control":     "no-cache",
		"Connection":        "keep-alive",
		"X-Accel-Buffering": "no",
	} {
		if got := sseRecorder.Header().Get(header); got != want {
			t.Fatalf("prepareSSE %s = %q，期望 %q", header, got, want)
		}
	}
	if flusher == nil {
		t.Fatalf("httptest.ResponseRecorder 应支持 Flusher")
	}
	if !sseRecorder.Flushed {
		t.Fatalf("prepareSSE 应立即 Flush 响应头")
	}

	abortRecorder := httptest.NewRecorder()
	abortConnection(abortRecorder)
	if abortRecorder.Body.Len() != 0 {
		t.Fatalf("abortConnection 不应写入响应体，实际：%s", abortRecorder.Body.String())
	}
}
