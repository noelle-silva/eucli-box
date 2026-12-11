package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"devtools/eucli-mock-llm/engine"
)

// lockedBuffer 是并发安全的输出缓冲：后台 runServe 写入、测试前台读取。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write 实现 io.Writer。
func (buffer *lockedBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buf.Write(data)
}

// String 返回当前已写入的全部内容。
func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buf.String()
}

// TestListIncludesBuiltinCatalog 覆盖 list 与 list --json 对内置模型与 18 条场景的展示。
func TestListIncludesBuiltinCatalog(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runList(nil, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("list 退出码 = %d，stderr = %s", code, stderr.String())
	}
	text := stdout.String()
	expectedTexts := []string{
		"模型（5）", "场景（18）",
		"mock-gpt", "mock-claude", "mock-fail-primary",
		"@mock:basic", "tool-chain", "default-echo",
	}
	for _, expected := range expectedTexts {
		if !strings.Contains(text, expected) {
			t.Errorf("list 文本输出缺少 %q\n输出：\n%s", expected, text)
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := runList([]string{"--json"}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("list --json 退出码 = %d，stderr = %s", code, stderr.String())
	}
	var payload struct {
		OK        bool                     `json:"ok"`
		Models    []engine.ModelSpec       `json:"models"`
		Scenarios []engine.ScenarioSummary `json:"scenarios"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("解析 list --json 输出失败：%v", err)
	}
	if !payload.OK {
		t.Error("list --json 的 ok 应为 true")
	}
	if len(payload.Models) != 5 {
		t.Errorf("内置模型数 = %d，期望 5", len(payload.Models))
	}
	if len(payload.Scenarios) != 18 {
		t.Errorf("内置场景数 = %d，期望 18", len(payload.Scenarios))
	}
	modelIDs := make(map[string]bool, len(payload.Models))
	for _, model := range payload.Models {
		modelIDs[model.ID] = true
	}
	for _, id := range []string{"mock-gpt", "mock-gpt-reasoning", "mock-claude", "mock-claude-thinking", "mock-fail-primary"} {
		if !modelIDs[id] {
			t.Errorf("list --json 缺少内置模型 %q", id)
		}
	}
	scenarioIDs := make(map[string]bool, len(payload.Scenarios))
	for _, summary := range payload.Scenarios {
		scenarioIDs[summary.ID] = true
	}
	for _, id := range []string{"basic", "stream-fast", "tool-chain", "model-fail-primary", "default-echo"} {
		if !scenarioIDs[id] {
			t.Errorf("list --json 缺少内置场景 %q", id)
		}
	}
}

// TestInitExampleWritesValidScenarioFile 覆盖模板写出、覆盖保护与 validate 往返校验。
func TestInitExampleWritesValidScenarioFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "custom.json")
	var stdout, stderr bytes.Buffer
	if code := runInitExample([]string{"--out", path}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("init-example --out 退出码 = %d，stderr = %s", code, stderr.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取写出的示例文件失败：%v", err)
	}
	var file engine.ScenarioFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("写出的示例文件不是合法 JSON：%v", err)
	}
	if err := engine.ValidateScenarioFile(file); err != nil {
		t.Fatalf("写出的示例文件未通过场景校验：%v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runValidate([]string{"--scenarios", path}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("validate --scenarios 退出码 = %d，stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "校验通过") {
		t.Errorf("validate 成功输出缺少校验通过提示：%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runInitExample([]string{"--out", path}, &stdout, &stderr); code == exitCodeSuccess {
		t.Fatal("目标文件已存在且未加 --force 时初始化应失败")
	}
	if !strings.Contains(stderr.String(), "--force") {
		t.Errorf("覆盖保护报错应提示 --force，实际：%s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runInitExample([]string{"--out", path, "--force"}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("init-example --force 退出码 = %d，stderr = %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runInitExample(nil, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("init-example stdout 退出码 = %d，stderr = %s", code, stderr.String())
	}
	var stdoutFile engine.ScenarioFile
	if err := json.Unmarshal(stdout.Bytes(), &stdoutFile); err != nil {
		t.Fatalf("stdout 输出不是合法场景 JSON：%v", err)
	}
	if err := engine.ValidateScenarioFile(stdoutFile); err != nil {
		t.Fatalf("stdout 输出未通过场景校验：%v", err)
	}
}

// TestValidateRejectsInvalidCustomScenario 覆盖非法自定义 JSON 的非零退出码与清晰报错。
func TestValidateRejectsInvalidCustomScenario(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		expected string
	}{
		{
			name:     "JSON 语法错误",
			body:     `{"schemaVersion": 1,`,
			expected: "解析场景配置失败",
		},
		{
			name:     "结构约束冲突",
			body:     `{"schemaVersion":1,"scenarios":[{"id":"broken","match":{"triggers":["@broken"]},"reply":{"content":"a"},"steps":[{"content":"b"}]}]}`,
			expected: "reply 与 steps 必须且只能配置一个",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.json")
			if err := os.WriteFile(path, []byte(testCase.body), 0o644); err != nil {
				t.Fatalf("写入非法场景文件失败：%v", err)
			}
			var stdout, stderr bytes.Buffer
			if code := runValidate([]string{"--scenarios", path}, &stdout, &stderr); code == exitCodeSuccess {
				t.Fatal("非法场景应返回非零退出码")
			}
			report := stderr.String()
			if !strings.Contains(report, "invalid.json") {
				t.Errorf("报错应包含非法文件路径，实际：%s", report)
			}
			if !strings.Contains(report, testCase.expected) {
				t.Errorf("报错应包含 %q，实际：%s", testCase.expected, report)
			}
		})
	}
}

// TestListMergesExternalScenarioSources 覆盖 --scenarios 重复传入与 --no-builtin 来源约束。
func TestListMergesExternalScenarioSources(t *testing.T) {
	dir := t.TempDir()
	first := writeScenarioFile(t, dir, "first.json", "custom-first", "@custom:first", "mock-custom-first")
	second := writeScenarioFile(t, dir, "second.json", "custom-second", "@custom:second", "mock-custom-second")

	var stdout, stderr bytes.Buffer
	if code := runList([]string{"--scenarios", first, "--scenarios", second, "--json"}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("list 多文件退出码 = %d，stderr = %s", code, stderr.String())
	}
	var merged listPayload
	if err := json.Unmarshal(stdout.Bytes(), &merged); err != nil {
		t.Fatalf("解析多文件 list --json 失败：%v", err)
	}
	if len(merged.Models) != 7 {
		t.Errorf("合并模型数 = %d，期望 7", len(merged.Models))
	}
	if len(merged.Scenarios) != 20 {
		t.Errorf("合并场景数 = %d，期望 20", len(merged.Scenarios))
	}

	stdout.Reset()
	stderr.Reset()
	if code := runList([]string{"--no-builtin", "--scenarios", first, "--json"}, &stdout, &stderr); code != exitCodeSuccess {
		t.Fatalf("list --no-builtin 退出码 = %d，stderr = %s", code, stderr.String())
	}
	var onlyExternal listPayload
	if err := json.Unmarshal(stdout.Bytes(), &onlyExternal); err != nil {
		t.Fatalf("解析 --no-builtin list --json 失败：%v", err)
	}
	if len(onlyExternal.Models) != 1 || len(onlyExternal.Scenarios) != 1 {
		t.Errorf("--no-builtin 后模型数 = %d、场景数 = %d，期望各 1", len(onlyExternal.Models), len(onlyExternal.Scenarios))
	}

	stdout.Reset()
	stderr.Reset()
	if code := runList([]string{"--no-builtin", "--json"}, &stdout, &stderr); code == exitCodeSuccess {
		t.Fatal("--no-builtin 未提供自定义场景来源时应失败")
	}
	if !strings.Contains(stderr.String(), "no-builtin") {
		t.Errorf("报错应说明 --no-builtin 的来源约束，实际：%s", stderr.String())
	}
}

// TestServeReadyEndpointsAndReload 覆盖就绪 JSON、双协议请求、热重载新增场景与取消退出。
func TestServeReadyEndpointsAndReload(t *testing.T) {
	dir := t.TempDir()
	writeScenarioFile(t, dir, "01-initial.json", "custom-initial", "@custom:initial", "mock-custom-initial")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout := &lockedBuffer{}
	stderr := &lockedBuffer{}
	exitCh := make(chan int, 1)
	go func() {
		exitCh <- runServe(ctx, []string{
			"--addr", "127.0.0.1:0",
			"--scenarios-dir", dir,
			"--json",
		}, stdout, stderr)
	}()

	ready := waitForServeReady(t, stdout)
	if !ready.OK {
		t.Fatalf("就绪 JSON 的 ok 应为 true：%+v", ready)
	}
	if ready.Addr == "" {
		t.Fatal("就绪 JSON 缺少 addr")
	}
	if ready.BaseURL != "http://"+ready.Addr {
		t.Errorf("baseUrl = %q，期望 http://%s", ready.BaseURL, ready.Addr)
	}
	if ready.OpenAIBaseURL != ready.BaseURL+"/openai/v1" {
		t.Errorf("openaiBaseUrl = %q，期望 %s/openai/v1", ready.OpenAIBaseURL, ready.BaseURL)
	}
	if ready.AnthropicBaseURL != ready.BaseURL+"/anthropic/v1" {
		t.Errorf("anthropicBaseUrl = %q，期望 %s/anthropic/v1", ready.AnthropicBaseURL, ready.BaseURL)
	}
	if ready.Models != 6 || ready.Scenarios != 19 {
		t.Errorf("就绪统计模型 %d、场景 %d，期望 6、19", ready.Models, ready.Scenarios)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()

	status, body := doHTTPRequest(t, client, http.MethodGet, ready.BaseURL+"/health", "")
	if status != http.StatusOK {
		t.Fatalf("/health 状态码 = %d，响应 = %s", status, body)
	}
	var health struct {
		Status    string `json:"status"`
		Models    int    `json:"models"`
		Scenarios int    `json:"scenarios"`
	}
	if err := json.Unmarshal([]byte(body), &health); err != nil {
		t.Fatalf("解析 /health 响应失败：%v", err)
	}
	if health.Status != "ok" || health.Models != 6 || health.Scenarios != 19 {
		t.Errorf("/health = %+v，期望 ok、6、19", health)
	}

	status, body = doHTTPRequest(t, client, http.MethodPost, ready.OpenAIBaseURL+"/chat/completions",
		`{"model":"mock-gpt","messages":[{"role":"user","content":"@mock:basic"}]}`)
	if status != http.StatusOK {
		t.Fatalf("OpenAI chat 状态码 = %d，响应 = %s", status, body)
	}
	if !strings.Contains(body, "基础仿真响应正常") {
		t.Errorf("OpenAI chat 响应未命中 @mock:basic 场景：%s", body)
	}

	status, body = doHTTPRequest(t, client, http.MethodPost, ready.AnthropicBaseURL+"/messages",
		`{"model":"mock-claude","max_tokens":64,"messages":[{"role":"user","content":"@mock:basic"}]}`)
	if status != http.StatusOK {
		t.Fatalf("Anthropic messages 状态码 = %d，响应 = %s", status, body)
	}
	if !strings.Contains(body, "基础仿真响应正常") {
		t.Errorf("Anthropic messages 响应未命中 @mock:basic 场景：%s", body)
	}

	writeScenarioFile(t, dir, "02-dynamic.json", "custom-dynamic", "@custom:dynamic", "mock-custom-dynamic")
	status, body = doHTTPRequest(t, client, http.MethodPost, ready.BaseURL+"/_mock/reload", "")
	if status != http.StatusOK {
		t.Fatalf("热重载状态码 = %d，响应 = %s", status, body)
	}
	var reload struct {
		Reloaded  bool `json:"reloaded"`
		Models    int  `json:"models"`
		Scenarios int  `json:"scenarios"`
	}
	if err := json.Unmarshal([]byte(body), &reload); err != nil {
		t.Fatalf("解析热重载响应失败：%v", err)
	}
	if !reload.Reloaded || reload.Models != 7 || reload.Scenarios != 20 {
		t.Errorf("热重载结果 = %+v，期望 reloaded、7、20", reload)
	}

	status, body = doHTTPRequest(t, client, http.MethodPost, ready.OpenAIBaseURL+"/chat/completions",
		`{"model":"mock-custom-dynamic","messages":[{"role":"user","content":"@custom:dynamic"}]}`)
	if status != http.StatusOK {
		t.Fatalf("热重载后请求状态码 = %d，响应 = %s", status, body)
	}
	if !strings.Contains(body, "自定义场景回复：custom-dynamic") {
		t.Errorf("热重载后新触发词未生效：%s", body)
	}

	cancel()
	select {
	case code := <-exitCh:
		if code != exitCodeSuccess {
			t.Fatalf("runServe 退出码 = %d，stderr = %s", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("取消 ctx 后 runServe 未在超时内退出")
	}
}

// writeScenarioFile 写入一份含单个模型与单个触发词场景的合法自定义场景文件。
func writeScenarioFile(t *testing.T, dir, fileName, scenarioID, trigger, modelID string) string {
	t.Helper()
	content := fmt.Sprintf(`{
  "schemaVersion": 1,
  "models": [
    {"id": %q, "displayName": %q, "protocols": ["openai", "anthropic"]}
  ],
  "scenarios": [
    {
      "id": %q,
      "name": %q,
      "match": {"triggers": [%q]},
      "reply": {"content": %q}
    }
  ]
}`, modelID, modelID, scenarioID, scenarioID, trigger, "自定义场景回复："+scenarioID)
	path := filepath.Join(dir, fileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入自定义场景文件失败：%v", err)
	}
	return path
}

// waitForServeReady 轮询等待 serve 输出可解析的就绪 JSON。
func waitForServeReady(t *testing.T, output *lockedBuffer) serveReadyPayload {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var payload serveReadyPayload
		if err := json.Unmarshal([]byte(strings.TrimSpace(output.String())), &payload); err == nil {
			return payload
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 serve 就绪 JSON 超时，stdout = %q", output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// doHTTPRequest 发送一次 HTTP 请求并读取完整响应体。
func doHTTPRequest(t *testing.T, client *http.Client, method, url, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	if err != nil {
		t.Fatalf("构造 HTTP 请求失败：%v", err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("请求 %s %s 失败：%v", method, url, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取 HTTP 响应体失败：%v", err)
	}
	return response.StatusCode, string(data)
}
