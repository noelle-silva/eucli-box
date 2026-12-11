package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"devtools/eucli-mock-llm/engine"
)

const (
	anthropicTestKey        = "mock-anthropic-upstream-key"
	anthropicTestModel      = "mock-claude"
	anthropicTestFullID     = "anthropic-full"
	anthropicTestRoundsID   = "anthropic-rounds"
	anthropicTestHangID     = "anthropic-hang"
	anthropicTestErrorID    = "anthropic-midstream-error"
	anthropicTestHTTPErrID  = "anthropic-http-error"
	anthropicTestSharedPath = "/v1/messages"
)

// anthropicTestEngine 构造测试用引擎，校验失败直接终止测试。
func anthropicTestEngine(t *testing.T, models []engine.ModelSpec, scenarios []engine.Scenario) *engine.Engine {
	t.Helper()
	eng, err := engine.New(models, scenarios)
	if err != nil {
		t.Fatalf("构建 Anthropic 测试引擎失败：%v", err)
	}
	return eng
}

// anthropicTestServer 构造测试用服务端。
func anthropicTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("构造 Anthropic 测试服务端失败：%v", err)
	}
	return srv
}

// anthropicTestStartServer 启动真实监听服务端，测试结束后优雅关闭。
func anthropicTestStartServer(t *testing.T, eng *engine.Engine) *RunningServer {
	t.Helper()
	running, err := Start("127.0.0.1:0", Config{Engine: eng, AnthropicKey: anthropicTestKey})
	if err != nil {
		t.Fatalf("启动 Anthropic 仿真服务端失败：%v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = running.Close(closeCtx)
	})
	return running
}

// anthropicTestServe 直接驱动 HTTP 处理器并返回响应记录器。
func anthropicTestServe(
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

// anthropicTestDecodeJSON 解析 JSON 响应体。
func anthropicTestDecodeJSON(t *testing.T, data []byte, target any) {
	t.Helper()
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("解析 Anthropic JSON 响应失败：%v，响应内容：%s", err, data)
	}
}

// anthropicTestModelList 是模型列表响应的测试视图。
type anthropicTestModelList struct {
	Data []struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		DisplayName string `json:"display_name"`
	} `json:"data"`
	HasMore bool   `json:"has_more"`
	FirstID string `json:"first_id"`
	LastID  string `json:"last_id"`
}

// anthropicTestContentBlock 是响应内容块的测试视图。
type anthropicTestContentBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text"`
	Thinking  string         `json:"thinking"`
	Signature string         `json:"signature"`
	Data      string         `json:"data"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Input     map[string]any `json:"input"`
}

// anthropicTestMessage 是 message 响应的测试视图。
type anthropicTestMessage struct {
	ID           string                      `json:"id"`
	Type         string                      `json:"type"`
	Role         string                      `json:"role"`
	Model        string                      `json:"model"`
	Content      []anthropicTestContentBlock `json:"content"`
	StopReason   *string                     `json:"stop_reason"`
	StopSequence *string                     `json:"stop_sequence"`
	Usage        struct {
		InputTokens              int  `json:"input_tokens"`
		OutputTokens             int  `json:"output_tokens"`
		CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

// anthropicTestEvent 是一条解析后的 SSE 事件。
type anthropicTestEvent struct {
	Name string
	Data map[string]any
}

// anthropicTestParseEvents 解析 SSE 响应体为事件列表，并校验事件名与 data.type 一致。
func anthropicTestParseEvents(t *testing.T, body string) []anthropicTestEvent {
	t.Helper()
	var events []anthropicTestEvent
	for _, block := range strings.Split(body, "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		event := anthropicTestEvent{}
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				event.Name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				raw := strings.TrimPrefix(line, "data: ")
				if err := json.Unmarshal([]byte(raw), &event.Data); err != nil {
					t.Fatalf("解析 SSE 事件数据失败：%v，数据：%s", err, raw)
				}
			}
		}
		if event.Name == "" {
			t.Fatalf("SSE 数据块缺少 event 名称：%q", block)
		}
		if event.Data == nil {
			t.Fatalf("SSE 事件 %s 缺少 data 行", event.Name)
		}
		if dataType, _ := event.Data["type"].(string); dataType != event.Name {
			t.Fatalf("SSE 事件名 %q 与 data.type %q 不一致", event.Name, dataType)
		}
		events = append(events, event)
	}
	return events
}

// anthropicTestObject 断言值是非空 JSON 对象。
func anthropicTestObject(t *testing.T, value any) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok || object == nil {
		t.Fatalf("期望 JSON 对象，实际 %#v", value)
	}
	return object
}

// anthropicTestEventIndex 取事件的内容块下标。
func anthropicTestEventIndex(t *testing.T, event anthropicTestEvent) int {
	t.Helper()
	index, ok := event.Data["index"].(float64)
	if !ok {
		t.Fatalf("事件 %s 缺少 index：%#v", event.Name, event.Data)
	}
	return int(index)
}

// anthropicTestBlockStream 是单个流式内容块的起始与增量事件。
type anthropicTestBlockStream struct {
	Index  int
	Start  map[string]any
	Deltas []map[string]any
}

// anthropicTestStream 是完整流式事件序列的结构化视图。
type anthropicTestStream struct {
	Start        map[string]any
	Blocks       []anthropicTestBlockStream
	MessageDelta map[string]any
}

// anthropicTestWalkStream 严格校验 SSE 事件序列骨架并返回结构化视图。
func anthropicTestWalkStream(t *testing.T, events []anthropicTestEvent) anthropicTestStream {
	t.Helper()
	if len(events) < 3 {
		t.Fatalf("SSE 事件数量不足：%d", len(events))
	}
	if events[0].Name != "message_start" {
		t.Fatalf("首个事件 = %s，期望 message_start", events[0].Name)
	}
	if last := events[len(events)-1]; last.Name != "message_stop" {
		t.Fatalf("末个事件 = %s，期望 message_stop", last.Name)
	}
	if delta := events[len(events)-2]; delta.Name != "message_delta" {
		t.Fatalf("倒数第二个事件 = %s，期望 message_delta", delta.Name)
	}
	stream := anthropicTestStream{
		Start:        events[0].Data,
		MessageDelta: events[len(events)-2].Data,
	}
	position := 1
	for position < len(events)-2 {
		start := events[position]
		if start.Name != "content_block_start" {
			t.Fatalf("第 %d 个事件 = %s，期望 content_block_start", position, start.Name)
		}
		index := anthropicTestEventIndex(t, start)
		block := anthropicTestBlockStream{Index: index, Start: anthropicTestObject(t, start.Data["content_block"])}
		position++
		for position < len(events)-2 && events[position].Name == "content_block_delta" {
			if got := anthropicTestEventIndex(t, events[position]); got != index {
				t.Fatalf("content_block_delta 下标 = %d，期望 %d", got, index)
			}
			block.Deltas = append(block.Deltas, anthropicTestObject(t, events[position].Data["delta"]))
			position++
		}
		if position >= len(events)-2 {
			t.Fatalf("内容块 %d 缺少 content_block_stop", index)
		}
		stop := events[position]
		if stop.Name != "content_block_stop" {
			t.Fatalf("内容块 %d 的结束事件 = %s，期望 content_block_stop", index, stop.Name)
		}
		if got := anthropicTestEventIndex(t, stop); got != index {
			t.Fatalf("content_block_stop 下标 = %d，期望 %d", got, index)
		}
		position++
		stream.Blocks = append(stream.Blocks, block)
	}
	if position != len(events)-2 {
		t.Fatalf("事件序列存在多余尾部：position = %d，尾部起点 = %d", position, len(events)-2)
	}
	return stream
}

// anthropicTestJoinDeltaField 拼接指定类型增量的字符串字段。
func anthropicTestJoinDeltaField(t *testing.T, deltas []map[string]any, deltaType, field string) string {
	t.Helper()
	var builder strings.Builder
	for _, delta := range deltas {
		if delta["type"] != deltaType {
			continue
		}
		value, ok := delta[field].(string)
		if !ok {
			t.Fatalf("增量 %s 的 %s 字段不是字符串：%#v", deltaType, field, delta)
		}
		builder.WriteString(value)
	}
	return builder.String()
}

// anthropicTestCountDeltas 统计指定类型的增量数量。
func anthropicTestCountDeltas(deltas []map[string]any, deltaType string) int {
	count := 0
	for _, delta := range deltas {
		if delta["type"] == deltaType {
			count++
		}
	}
	return count
}

// anthropicTestContentText 返回响应中全部文本块拼接结果。
func anthropicTestContentText(message anthropicTestMessage) string {
	var builder strings.Builder
	for _, block := range message.Content {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// anthropicTestContentTypes 返回响应内容块的类型序列。
func anthropicTestContentTypes(message anthropicTestMessage) []string {
	types := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		types = append(types, block.Type)
	}
	return types
}

func TestAnthropicModelsEndpoint(t *testing.T) {
	eng := anthropicTestEngine(t, []engine.ModelSpec{
		{ID: "mock-claude", DisplayName: "Mock Claude"},
		{ID: "mock-claude-raw"},
		{ID: "mock-gpt", Protocols: []string{engine.ProtocolOpenAI}},
		{ID: "mock-both", Protocols: []string{engine.ProtocolAnthropic, engine.ProtocolOpenAI}},
	}, nil)
	srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
	authHeaders := map[string]string{"x-api-key": anthropicTestKey}

	direct := anthropicTestServe(t, srv.Handler(), http.MethodGet, "/anthropic/v1/models", authHeaders, "")
	if direct.Code != http.StatusOK {
		t.Fatalf("GET /anthropic/v1/models 状态码 = %d，期望 200，响应：%s", direct.Code, direct.Body.String())
	}
	if contentType := direct.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Fatalf("模型列表 Content-Type = %q", contentType)
	}
	var payload anthropicTestModelList
	anthropicTestDecodeJSON(t, direct.Body.Bytes(), &payload)
	wantModels := []struct {
		id          string
		displayName string
	}{
		{id: "mock-claude", displayName: "Mock Claude"},
		{id: "mock-claude-raw", displayName: "mock-claude-raw"},
		{id: "mock-both", displayName: "mock-both"},
	}
	if len(payload.Data) != len(wantModels) {
		t.Fatalf("模型数量 = %d，期望 %d：%+v", len(payload.Data), len(wantModels), payload.Data)
	}
	for index, want := range wantModels {
		entry := payload.Data[index]
		if entry.ID != want.id || entry.DisplayName != want.displayName {
			t.Fatalf("模型 %d = %+v，期望 id=%q display_name=%q", index, entry, want.id, want.displayName)
		}
		if entry.Type != "model" {
			t.Fatalf("模型 %d type = %q，期望 model", index, entry.Type)
		}
	}
	if payload.HasMore {
		t.Fatalf("has_more 应为 false")
	}
	if payload.FirstID != "mock-claude" || payload.LastID != "mock-both" {
		t.Fatalf("first_id/last_id = %q/%q，期望 mock-claude/mock-both", payload.FirstID, payload.LastID)
	}

	shared := anthropicTestServe(t, srv.Handler(), http.MethodGet, "/v1/models", map[string]string{
		"x-api-key":         anthropicTestKey,
		"anthropic-version": "2023-06-01",
	}, "")
	if shared.Code != http.StatusOK {
		t.Fatalf("GET /v1/models 状态码 = %d，期望 200，响应：%s", shared.Code, shared.Body.String())
	}
	var sharedPayload anthropicTestModelList
	anthropicTestDecodeJSON(t, shared.Body.Bytes(), &sharedPayload)
	if len(sharedPayload.Data) != len(wantModels) {
		t.Fatalf("共享路由模型数量 = %d，期望 %d", len(sharedPayload.Data), len(wantModels))
	}
	for index, want := range wantModels {
		if sharedPayload.Data[index].ID != want.id {
			t.Fatalf("共享路由模型 %d ID = %q，期望 %q", index, sharedPayload.Data[index].ID, want.id)
		}
	}
	if sharedPayload.FirstID != payload.FirstID || sharedPayload.LastID != payload.LastID {
		t.Fatalf("共享路由 first_id/last_id 与直连端点不一致：%+v", sharedPayload)
	}

	emptyEng := anthropicTestEngine(t, []engine.ModelSpec{
		{ID: "mock-gpt", Protocols: []string{engine.ProtocolOpenAI}},
	}, nil)
	emptySrv := anthropicTestServer(t, Config{Engine: emptyEng})
	empty := anthropicTestServe(t, emptySrv.Handler(), http.MethodGet, "/anthropic/v1/models", nil, "")
	if empty.Code != http.StatusOK {
		t.Fatalf("空模型列表状态码 = %d，期望 200", empty.Code)
	}
	var emptyPayload anthropicTestModelList
	anthropicTestDecodeJSON(t, empty.Body.Bytes(), &emptyPayload)
	if len(emptyPayload.Data) != 0 || emptyPayload.FirstID != "" || emptyPayload.LastID != "" {
		t.Fatalf("空模型列表不符合预期：%+v", emptyPayload)
	}
}

func TestAnthropicAuth(t *testing.T) {
	eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
		baseTestFallbackScenario("anthropic-auth-fallback"),
	})
	srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
	handler := srv.Handler()
	body := `{"model":"` + anthropicTestModel + `","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`

	for name, headers := range map[string]map[string]string{
		"x-api-key": {"x-api-key": anthropicTestKey},
		"Bearer":    {"Authorization": "Bearer " + anthropicTestKey},
	} {
		modelsRecorder := anthropicTestServe(t, handler, http.MethodGet, "/anthropic/v1/models", headers, "")
		if modelsRecorder.Code != http.StatusOK {
			t.Fatalf("%s 鉴权模型列表状态码 = %d，期望 200", name, modelsRecorder.Code)
		}
		messagesRecorder := anthropicTestServe(t, handler, http.MethodPost, anthropicTestSharedPath, headers, body)
		if messagesRecorder.Code != http.StatusOK {
			t.Fatalf("%s 鉴权消息请求状态码 = %d，期望 200，响应：%s", name, messagesRecorder.Code, messagesRecorder.Body.String())
		}
	}

	for name, headers := range map[string]map[string]string{
		"错误密钥":      {"x-api-key": "mock-wrong-anthropic-key"},
		"缺少密钥":      nil,
		"错误 Bearer": {"Authorization": "Bearer mock-wrong-anthropic-key"},
	} {
		recorder := anthropicTestServe(t, handler, http.MethodPost, anthropicTestSharedPath, headers, body)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s 状态码 = %d，期望 401，响应：%s", name, recorder.Code, recorder.Body.String())
		}
		var payload struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		anthropicTestDecodeJSON(t, recorder.Body.Bytes(), &payload)
		if payload.Type != "error" || payload.Error.Type != "authentication_error" || payload.Error.Message != "invalid api key" {
			t.Fatalf("%s 未返回 Anthropic 原生鉴权错误：%+v", name, payload)
		}
	}

	entries := srv.Observer().Recent(0)
	unauthorized := 0
	for _, entry := range entries {
		if entry.StatusCode == http.StatusUnauthorized {
			unauthorized++
		}
	}
	if unauthorized != 3 {
		t.Fatalf("观测到的 401 记录数 = %d，期望 3：%+v", unauthorized, entries)
	}
}

func TestAnthropicCompleteMessage(t *testing.T) {
	eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
		{
			ID:    anthropicTestFullID,
			Name:  "full",
			Match: engine.MatchRule{Triggers: []string{"@full"}, Protocols: []string{engine.ProtocolAnthropic}},
			Reply: &engine.TurnPlan{
				RedactedThinking:   "redacted-payload",
				Reasoning:          "think carefully",
				ReasoningSignature: "sig_explicit",
				Content:            "final answer",
				ToolCalls: []engine.ToolCallPlan{
					{ID: "toolu_full_1", Name: "$first_tool", Arguments: json.RawMessage(`{"city": "Paris"}`)},
					{ID: "toolu_full_2", Name: "second_tool", Arguments: json.RawMessage(`{"n": 2}`)},
				},
				Usage: &engine.UsagePlan{InputTokens: 21, OutputTokens: 13, CachedTokens: 5},
			},
		},
		{
			ID:    "anthropic-default-signature",
			Name:  "default-signature",
			Match: engine.MatchRule{Triggers: []string{"@defaultsig"}, Protocols: []string{engine.ProtocolAnthropic}},
			Reply: &engine.TurnPlan{Reasoning: "short think", Content: "ok"},
		},
		{
			ID:    "anthropic-end-turn",
			Name:  "end-turn",
			Match: engine.MatchRule{Triggers: []string{"@endturn"}, Protocols: []string{engine.ProtocolAnthropic}},
			Reply: &engine.TurnPlan{Content: "plain"},
		},
	})
	srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
	headers := map[string]string{"x-api-key": anthropicTestKey}
	tools := `[{"name":"lookup_weather","description":"Look up weather"},{"name":"second_tool","description":"Second tool"}]`
	body := `{"model":"` + anthropicTestModel + `","max_tokens":128,"temperature":0.5,` +
		`"system":"be nice","messages":[{"role":"user","content":"@full please"}],"tools":` + tools + `}`

	recorder := anthropicTestServe(t, srv.Handler(), http.MethodPost, "/anthropic/v1/messages", headers, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("非流式状态码 = %d，期望 200，响应：%s", recorder.Code, recorder.Body.String())
	}
	var message anthropicTestMessage
	anthropicTestDecodeJSON(t, recorder.Body.Bytes(), &message)
	if !strings.HasPrefix(message.ID, "msg_mock_") {
		t.Fatalf("message id = %q，期望 msg_mock_ 前缀", message.ID)
	}
	if message.Type != "message" || message.Role != "assistant" || message.Model != anthropicTestModel {
		t.Fatalf("message 元数据不符合预期：%+v", message)
	}
	if message.StopReason == nil || *message.StopReason != "tool_use" {
		t.Fatalf("stop_reason = %v，期望 tool_use", message.StopReason)
	}
	if message.StopSequence != nil {
		t.Fatalf("stop_sequence 应为 null，实际 %v", *message.StopSequence)
	}
	wantTypes := []string{"redacted_thinking", "thinking", "text", "tool_use", "tool_use"}
	gotTypes := anthropicTestContentTypes(message)
	if strings.Join(gotTypes, ",") != strings.Join(wantTypes, ",") {
		t.Fatalf("内容块类型序列 = %v，期望 %v", gotTypes, wantTypes)
	}
	if message.Content[0].Data != "redacted-payload" {
		t.Fatalf("redacted_thinking.data = %q", message.Content[0].Data)
	}
	if message.Content[1].Thinking != "think carefully" || message.Content[1].Signature != "sig_explicit" {
		t.Fatalf("thinking 块不符合预期：%+v", message.Content[1])
	}
	if message.Content[2].Text != "final answer" {
		t.Fatalf("text 块 = %q", message.Content[2].Text)
	}
	firstTool := message.Content[3]
	if firstTool.ID != "toolu_full_1" || firstTool.Name != "lookup_weather" {
		t.Fatalf("首个工具调用不符合预期：%+v", firstTool)
	}
	if firstTool.Input["city"] != "Paris" {
		t.Fatalf("首个工具调用 input = %#v，期望 city=Paris", firstTool.Input)
	}
	secondTool := message.Content[4]
	if secondTool.ID != "toolu_full_2" || secondTool.Name != "second_tool" {
		t.Fatalf("第二个工具调用不符合预期：%+v", secondTool)
	}
	if days, ok := secondTool.Input["n"].(float64); !ok || days != 2 {
		t.Fatalf("第二个工具调用 input = %#v，期望 n=2", secondTool.Input)
	}
	if message.Usage.InputTokens != 21 || message.Usage.OutputTokens != 13 {
		t.Fatalf("usage = %+v，期望 input=21 output=13", message.Usage)
	}
	if message.Usage.CacheReadInputTokens == nil || *message.Usage.CacheReadInputTokens != 5 {
		t.Fatalf("cache_read_input_tokens = %v，期望 5", message.Usage.CacheReadInputTokens)
	}
	if message.Usage.CacheCreationInputTokens == nil || *message.Usage.CacheCreationInputTokens != 0 {
		t.Fatalf("cache_creation_input_tokens = %v，期望 0", message.Usage.CacheCreationInputTokens)
	}

	defaultSig := anthropicTestServe(t, srv.Handler(), http.MethodPost, "/anthropic/v1/messages", headers,
		`{"model":"`+anthropicTestModel+`","max_tokens":32,"messages":[{"role":"user","content":"@defaultsig"}]}`)
	if defaultSig.Code != http.StatusOK {
		t.Fatalf("默认签名场景状态码 = %d，期望 200", defaultSig.Code)
	}
	var defaultSigMessage anthropicTestMessage
	anthropicTestDecodeJSON(t, defaultSig.Body.Bytes(), &defaultSigMessage)
	if len(defaultSigMessage.Content) != 2 || defaultSigMessage.Content[0].Signature != "sig_mock" {
		t.Fatalf("默认思考签名不符合预期：%+v", defaultSigMessage.Content)
	}
	if defaultSigMessage.StopReason == nil || *defaultSigMessage.StopReason != "end_turn" {
		t.Fatalf("无工具调用时 stop_reason = %v，期望 end_turn", defaultSigMessage.StopReason)
	}
	if defaultSigMessage.Usage.CacheReadInputTokens != nil {
		t.Fatalf("无缓存用量时不应携带 cache_read_input_tokens：%+v", defaultSigMessage.Usage)
	}

	endTurn := anthropicTestServe(t, srv.Handler(), http.MethodPost, "/anthropic/v1/messages", headers,
		`{"model":"`+anthropicTestModel+`","max_tokens":32,"messages":[{"role":"user","content":"@endturn"}]}`)
	if endTurn.Code != http.StatusOK {
		t.Fatalf("end_turn 场景状态码 = %d，期望 200", endTurn.Code)
	}
	var endTurnMessage anthropicTestMessage
	anthropicTestDecodeJSON(t, endTurn.Body.Bytes(), &endTurnMessage)
	if anthropicTestContentText(endTurnMessage) != "plain" {
		t.Fatalf("end_turn 正文 = %q，期望 plain", anthropicTestContentText(endTurnMessage))
	}
	if endTurnMessage.StopReason == nil || *endTurnMessage.StopReason != "end_turn" {
		t.Fatalf("end_turn 场景 stop_reason = %v", endTurnMessage.StopReason)
	}
}

func TestAnthropicStreamingEvents(t *testing.T) {
	eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
		{
			ID:    "anthropic-stream",
			Name:  "stream",
			Match: engine.MatchRule{Triggers: []string{"@stream"}, Protocols: []string{engine.ProtocolAnthropic}},
			Reply: &engine.TurnPlan{
				RedactedThinking:   "redacted-stream",
				Reasoning:          "think-stream",
				ReasoningSignature: "sig_stream",
				Content:            "streaming content",
				ToolCalls: []engine.ToolCallPlan{
					{ID: "toolu_stream_1", Name: "lookup_weather", Arguments: json.RawMessage(`{"city":"Paris"}`)},
					{ID: "toolu_stream_2", Name: "second_tool", Arguments: json.RawMessage(`{"n":2}`)},
				},
				Usage:  &engine.UsagePlan{InputTokens: 9, OutputTokens: 4},
				Stream: engine.StreamProfile{ChunkSize: 3, ToolArgChunkSize: 4},
			},
		},
	})
	srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
	httpServer := httptest.NewServer(srv.Handler())
	t.Cleanup(httpServer.Close)

	tools := `[{"name":"lookup_weather","description":"Look up weather"},{"name":"second_tool","description":"Second tool"}]`
	body := `{"model":"` + anthropicTestModel + `","max_tokens":64,"stream":true,` +
		`"messages":[{"role":"user","content":"@stream go"}],"tools":` + tools + `}`
	request, err := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatalf("构造流式请求失败：%v", err)
	}
	request.Header.Set("x-api-key", anthropicTestKey)
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("发起流式请求失败：%v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(response.Body)
		t.Fatalf("流式状态码 = %d，期望 200，响应：%s", response.StatusCode, raw)
	}
	if contentType := response.Header.Get("Content-Type"); contentType != "text/event-stream; charset=utf-8" {
		t.Fatalf("流式 Content-Type = %q", contentType)
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取流式响应失败：%v", err)
	}
	events := anthropicTestParseEvents(t, string(raw))
	stream := anthropicTestWalkStream(t, events)

	startMessage := anthropicTestObject(t, stream.Start["message"])
	if messageID, _ := startMessage["id"].(string); !strings.HasPrefix(messageID, "msg_mock_") {
		t.Fatalf("message_start id = %q，期望 msg_mock_ 前缀", startMessage["id"])
	}
	if startMessage["model"] != anthropicTestModel || startMessage["role"] != "assistant" {
		t.Fatalf("message_start 元数据不符合预期：%+v", startMessage)
	}
	startUsage := anthropicTestObject(t, startMessage["usage"])
	if startUsage["input_tokens"].(float64) != 9 || startUsage["output_tokens"].(float64) != 0 {
		t.Fatalf("message_start usage 不符合预期：%+v", startUsage)
	}
	startContent, ok := startMessage["content"].([]any)
	if !ok || len(startContent) != 0 {
		t.Fatalf("message_start content 应为空数组，实际 %#v", startMessage["content"])
	}

	if len(stream.Blocks) != 5 {
		t.Fatalf("流式内容块数量 = %d，期望 5", len(stream.Blocks))
	}
	wantBlockTypes := []string{"redacted_thinking", "thinking", "text", "tool_use", "tool_use"}
	for index, wantType := range wantBlockTypes {
		if gotType, _ := stream.Blocks[index].Start["type"].(string); gotType != wantType {
			t.Fatalf("内容块 %d 类型 = %q，期望 %q", index, gotType, wantType)
		}
		if stream.Blocks[index].Index != index {
			t.Fatalf("内容块 %d 的下标 = %d", index, stream.Blocks[index].Index)
		}
	}

	redacted := stream.Blocks[0]
	if redacted.Start["data"] != "redacted-stream" || len(redacted.Deltas) != 0 {
		t.Fatalf("redacted_thinking 块不符合预期：%+v", redacted)
	}

	thinking := stream.Blocks[1]
	if thinking.Start["thinking"] != "" {
		t.Fatalf("thinking 起始块应为空思考：%+v", thinking.Start)
	}
	if text := anthropicTestJoinDeltaField(t, thinking.Deltas, "thinking_delta", "thinking"); text != "think-stream" {
		t.Fatalf("thinking_delta 拼接 = %q，期望 think-stream", text)
	}
	if deltaType := thinking.Deltas[len(thinking.Deltas)-1]["type"]; deltaType != "signature_delta" {
		t.Fatalf("thinking 块最后一条增量 = %v，期望 signature_delta", deltaType)
	}
	if signature := anthropicTestJoinDeltaField(t, thinking.Deltas, "signature_delta", "signature"); signature != "sig_stream" {
		t.Fatalf("signature_delta = %q，期望 sig_stream", signature)
	}

	text := stream.Blocks[2]
	if text.Start["text"] != "" {
		t.Fatalf("text 起始块应为空文本：%+v", text.Start)
	}
	if content := anthropicTestJoinDeltaField(t, text.Deltas, "text_delta", "text"); content != "streaming content" {
		t.Fatalf("text_delta 拼接 = %q，期望 streaming content", content)
	}
	if count := anthropicTestCountDeltas(text.Deltas, "text_delta"); count != 6 {
		t.Fatalf("text_delta 数量 = %d，期望 6", count)
	}

	wantTools := []struct {
		id        string
		name      string
		arguments string
	}{
		{id: "toolu_stream_1", name: "lookup_weather", arguments: `{"city":"Paris"}`},
		{id: "toolu_stream_2", name: "second_tool", arguments: `{"n":2}`},
	}
	for offset, want := range wantTools {
		block := stream.Blocks[3+offset]
		if block.Start["id"] != want.id || block.Start["name"] != want.name {
			t.Fatalf("工具块 %d 起始不符合预期：%+v", offset, block.Start)
		}
		input := anthropicTestObject(t, block.Start["input"])
		if len(input) != 0 {
			t.Fatalf("工具块 %d 起始 input 应为空对象，实际 %+v", offset, input)
		}
		if arguments := anthropicTestJoinDeltaField(t, block.Deltas, "input_json_delta", "partial_json"); arguments != want.arguments {
			t.Fatalf("工具块 %d 参数拼接 = %q，期望 %q", offset, arguments, want.arguments)
		}
		for deltaIndex, delta := range block.Deltas {
			partial, _ := delta["partial_json"].(string)
			if runes := []rune(partial); len(runes) > 4 {
				t.Fatalf("工具块 %d 第 %d 片参数超过 4 个字符：%q", offset, deltaIndex, partial)
			}
		}
	}

	deltaPayload := anthropicTestObject(t, stream.MessageDelta["delta"])
	if deltaPayload["stop_reason"] != "tool_use" {
		t.Fatalf("message_delta stop_reason = %v，期望 tool_use", deltaPayload["stop_reason"])
	}
	if _, hasStopSequence := deltaPayload["stop_sequence"]; !hasStopSequence || deltaPayload["stop_sequence"] != nil {
		t.Fatalf("message_delta stop_sequence 应为 null：%+v", deltaPayload)
	}
	deltaUsage := anthropicTestObject(t, stream.MessageDelta["usage"])
	if deltaUsage["output_tokens"].(float64) != 4 {
		t.Fatalf("message_delta output_tokens = %v，期望 4", deltaUsage["output_tokens"])
	}
}

func TestAnthropicRequestParsing(t *testing.T) {
	body := `{
		"model": "mock-claude",
		"stream": true,
		"max_tokens": 256,
		"temperature": 0.2,
		"system": "plain system",
		"messages": [
			{"role": "user", "content": [
				{"type": "text", "text": "hello "},
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "AAAA"}},
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "BBBB"}},
				{"type": "text", "text": "world"}
			]},
			{"role": "assistant", "content": [
				{"type": "text", "text": "thinking out loud"},
				{"type": "tool_use", "id": "toolu_1", "name": "lookup_weather", "input": {"city": "Paris", "days": 2}},
				{"type": "tool_use", "id": "toolu_2", "name": "second_tool", "input": null}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": "sunny"},
				{"type": "tool_result", "tool_use_id": "toolu_2", "is_error": true,
				 "content": [{"type": "text", "text": "25C"}, {"type": "text", "text": " and clear"}]}
			]}
		],
		"tools": [
			{"name": "lookup_weather", "description": "Look up weather", "input_schema": {"type": "object"}},
			{"name": "second_tool"}
		],
		"thinking": {"type": "enabled", "budget_tokens": 1024},
		"output_config": {"effort": "high"}
	}`
	req := engine.Request{Protocol: engine.ProtocolAnthropic}
	if err := anthropicDecodeRequest(&req, []byte(body)); err != nil {
		t.Fatalf("解析 Anthropic 请求失败：%v", err)
	}
	if req.Protocol != engine.ProtocolAnthropic || req.Model != "mock-claude" || !req.Stream {
		t.Fatalf("请求元数据不符合预期：%+v", req)
	}
	if req.MaxTokens == nil || *req.MaxTokens != 256 {
		t.Fatalf("max_tokens = %v，期望 256", req.MaxTokens)
	}
	if req.Temperature == nil || *req.Temperature != 0.2 {
		t.Fatalf("temperature = %v，期望 0.2", req.Temperature)
	}
	if req.System != "plain system" {
		t.Fatalf("system = %q，期望 plain system", req.System)
	}
	if req.ReasoningEffort != "high" {
		t.Fatalf("reasoning effort = %q，期望 high", req.ReasoningEffort)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("消息数量 = %d，期望 3", len(req.Messages))
	}
	user := req.Messages[0]
	if user.Role != "user" || user.Text != "hello world" || user.ImageCount != 2 {
		t.Fatalf("多模态用户消息解析不符合预期：%+v", user)
	}
	assistant := req.Messages[1]
	if assistant.Role != "assistant" || assistant.Text != "thinking out loud" || len(assistant.ToolCalls) != 2 {
		t.Fatalf("助手消息解析不符合预期：%+v", assistant)
	}
	if assistant.ToolCalls[0].ID != "toolu_1" || assistant.ToolCalls[0].Name != "lookup_weather" ||
		assistant.ToolCalls[0].Arguments != `{"city":"Paris","days":2}` {
		t.Fatalf("首个 tool_use 解析不符合预期：%+v", assistant.ToolCalls[0])
	}
	if assistant.ToolCalls[1].Arguments != "{}" {
		t.Fatalf("空参数 tool_use 应归一为 {}，实际 %q", assistant.ToolCalls[1].Arguments)
	}
	resultMessage := req.Messages[2]
	if len(resultMessage.ToolResults) != 2 {
		t.Fatalf("工具结果数量 = %d，期望 2", len(resultMessage.ToolResults))
	}
	if resultMessage.ToolResults[0].ToolCallID != "toolu_1" || resultMessage.ToolResults[0].Content != "sunny" ||
		resultMessage.ToolResults[0].IsError {
		t.Fatalf("字符串工具结果解析不符合预期：%+v", resultMessage.ToolResults[0])
	}
	if resultMessage.ToolResults[1].ToolCallID != "toolu_2" || resultMessage.ToolResults[1].Content != "25C and clear" ||
		!resultMessage.ToolResults[1].IsError {
		t.Fatalf("块数组工具结果解析不符合预期：%+v", resultMessage.ToolResults[1])
	}
	if len(req.Tools) != 2 || req.Tools[0].Name != "lookup_weather" ||
		req.Tools[0].Description != "Look up weather" || req.Tools[1].Name != "second_tool" {
		t.Fatalf("工具定义解析不符合预期：%+v", req.Tools)
	}

	blockSystemBody := `{
		"model": "mock-claude",
		"system": [{"type": "text", "text": "part one. "}, {"type": "text", "text": "part two."}],
		"messages": [{"role": "user", "content": "hi"}],
		"thinking": {"type": "adaptive"}
	}`
	blockReq := engine.Request{Protocol: engine.ProtocolAnthropic}
	if err := anthropicDecodeRequest(&blockReq, []byte(blockSystemBody)); err != nil {
		t.Fatalf("解析块数组 system 失败：%v", err)
	}
	if blockReq.System != "part one. part two." {
		t.Fatalf("块数组 system = %q，期望 part one. part two.", blockReq.System)
	}
	if blockReq.ReasoningEffort != "adaptive" {
		t.Fatalf("thinking.type 回退档位 = %q，期望 adaptive", blockReq.ReasoningEffort)
	}

	if err := anthropicDecodeRequest(&engine.Request{}, []byte(`{"model":`)); err == nil {
		t.Fatalf("非法 JSON 应当返回错误")
	}
}

func TestAnthropicMultiRoundToolResults(t *testing.T) {
	eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
		{
			ID:    anthropicTestRoundsID,
			Name:  "rounds",
			Match: engine.MatchRule{Triggers: []string{"@rounds"}, Protocols: []string{engine.ProtocolAnthropic}},
			Steps: []engine.TurnPlan{
				{
					Content:   "round0 images={{image_count}}",
					ToolCalls: []engine.ToolCallPlan{{Name: "$first_tool", Arguments: json.RawMessage(`{"step":0}`)}},
				},
				{
					Content:   "round1 results={{tool_result_count}} last={{last_tool_result}}",
					ToolCalls: []engine.ToolCallPlan{{Name: "$first_tool", Arguments: json.RawMessage(`{"step":1}`)}},
				},
				{
					Content: "round2 results={{tool_result_count}} all={{tool_results}}",
				},
			},
		},
	})
	srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
	headers := map[string]string{"x-api-key": anthropicTestKey}
	tools := `[{"name":"lookup_weather","description":"Look up weather"}]`

	firstBody := `{"model":"` + anthropicTestModel + `","max_tokens":64,"messages":[{"role":"user","content":[` +
		`{"type":"text","text":"@rounds"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"BBBB"}}]}],"tools":` + tools + `}`
	first := anthropicTestServe(t, srv.Handler(), http.MethodPost, anthropicTestSharedPath, headers, firstBody)
	if first.Code != http.StatusOK {
		t.Fatalf("首轮状态码 = %d，期望 200，响应：%s", first.Code, first.Body.String())
	}
	var firstMessage anthropicTestMessage
	anthropicTestDecodeJSON(t, first.Body.Bytes(), &firstMessage)
	if text := anthropicTestContentText(firstMessage); text != "round0 images=2" {
		t.Fatalf("首轮正文 = %q，期望 round0 images=2", text)
	}
	if len(firstMessage.Content) != 2 || firstMessage.Content[1].Type != "tool_use" {
		t.Fatalf("首轮应返回文本与工具调用：%+v", firstMessage.Content)
	}
	if firstMessage.Content[1].Name != "lookup_weather" || firstMessage.Content[1].ID != "toolu_mock_0_1" {
		t.Fatalf("首轮工具调用不符合预期：%+v", firstMessage.Content[1])
	}

	secondBody := `{"model":"` + anthropicTestModel + `","max_tokens":64,"messages":[` +
		`{"role":"user","content":"@rounds"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_mock_0_1","name":"lookup_weather","input":{"step":0}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_mock_0_1","content":"sunny"}]}` +
		`],"tools":` + tools + `}`
	second := anthropicTestServe(t, srv.Handler(), http.MethodPost, anthropicTestSharedPath, headers, secondBody)
	if second.Code != http.StatusOK {
		t.Fatalf("次轮状态码 = %d，期望 200，响应：%s", second.Code, second.Body.String())
	}
	var secondMessage anthropicTestMessage
	anthropicTestDecodeJSON(t, second.Body.Bytes(), &secondMessage)
	if text := anthropicTestContentText(secondMessage); text != "round1 results=1 last=sunny" {
		t.Fatalf("次轮正文 = %q，期望 round1 results=1 last=sunny", text)
	}
	if len(secondMessage.Content) != 2 || secondMessage.Content[1].ID != "toolu_mock_1_1" {
		t.Fatalf("次轮工具调用不符合预期：%+v", secondMessage.Content)
	}

	thirdBody := `{"model":"` + anthropicTestModel + `","max_tokens":64,"messages":[` +
		`{"role":"user","content":"@rounds"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_mock_0_1","name":"lookup_weather","input":{"step":0}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_mock_0_1","content":"sunny"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_mock_1_1","name":"lookup_weather","input":{"step":1}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_mock_1_1",` +
		`"content":[{"type":"text","text":"25C"},{"type":"text","text":" and clear"}]}]}` +
		`],"tools":` + tools + `}`
	third := anthropicTestServe(t, srv.Handler(), http.MethodPost, anthropicTestSharedPath, headers, thirdBody)
	if third.Code != http.StatusOK {
		t.Fatalf("第三轮状态码 = %d，期望 200，响应：%s", third.Code, third.Body.String())
	}
	var thirdMessage anthropicTestMessage
	anthropicTestDecodeJSON(t, third.Body.Bytes(), &thirdMessage)
	wantThird := "round2 results=2 all=[toolu_mock_0_1] sunny; [toolu_mock_1_1] 25C and clear"
	if text := anthropicTestContentText(thirdMessage); text != wantThird {
		t.Fatalf("第三轮正文 = %q，期望 %q", text, wantThird)
	}
	if len(thirdMessage.Content) != 1 || thirdMessage.Content[0].Type != "text" {
		t.Fatalf("第三轮应仅返回文本块：%+v", thirdMessage.Content)
	}
}

func TestAnthropicFaults(t *testing.T) {
	t.Run("http_error", func(t *testing.T) {
		eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
			{
				ID:    anthropicTestHTTPErrID,
				Name:  "http-error",
				Match: engine.MatchRule{Triggers: []string{"@httperror"}, Protocols: []string{engine.ProtocolAnthropic}},
				Reply: &engine.TurnPlan{
					Content: "never sent",
					Fault: &engine.FaultPlan{
						Mode:         engine.FaultHTTPError,
						StatusCode:   http.StatusTooManyRequests,
						ErrorType:    "rate_limit_error",
						ErrorMessage: "mock rate limit",
					},
				},
			},
		})
		srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
		headers := map[string]string{"x-api-key": anthropicTestKey}
		for _, stream := range []bool{false, true} {
			body := fmt.Sprintf(
				`{"model":%q,"max_tokens":32,"stream":%t,"messages":[{"role":"user","content":"@httperror"}]}`,
				anthropicTestModel, stream,
			)
			recorder := anthropicTestServe(t, srv.Handler(), http.MethodPost, anthropicTestSharedPath, headers, body)
			if recorder.Code != http.StatusTooManyRequests {
				t.Fatalf("stream=%t 状态码 = %d，期望 429，响应：%s", stream, recorder.Code, recorder.Body.String())
			}
			if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
				t.Fatalf("stream=%t Content-Type = %q，期望 JSON", stream, contentType)
			}
			var payload struct {
				Type  string `json:"type"`
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			anthropicTestDecodeJSON(t, recorder.Body.Bytes(), &payload)
			if payload.Type != "error" || payload.Error.Type != "rate_limit_error" || payload.Error.Message != "mock rate limit" {
				t.Fatalf("stream=%t 故障响应不符合预期：%+v", stream, payload)
			}
		}
		entries := srv.Observer().Recent(0)
		if len(entries) != 2 {
			t.Fatalf("观测记录数 = %d，期望 2", len(entries))
		}
		for _, entry := range entries {
			if entry.StatusCode != http.StatusTooManyRequests || entry.Cancelled || entry.MatchedScenarioID != anthropicTestHTTPErrID {
				t.Fatalf("http_error 观测记录不符合预期：%+v", entry)
			}
		}
	})

	t.Run("mid_stream_error", func(t *testing.T) {
		eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
			{
				ID:    anthropicTestErrorID,
				Name:  "mid-stream-error",
				Match: engine.MatchRule{Triggers: []string{"@midstream"}, Protocols: []string{engine.ProtocolAnthropic}},
				Reply: &engine.TurnPlan{
					Content: "0123456789",
					Stream:  engine.StreamProfile{ChunkSize: 2},
					Fault: &engine.FaultPlan{
						Mode:         engine.FaultMidStreamError,
						StatusCode:   http.StatusServiceUnavailable,
						ErrorType:    "overloaded_error",
						ErrorMessage: "mock overload",
						AfterChunks:  2,
					},
				},
			},
		})
		srv := anthropicTestServer(t, Config{Engine: eng, AnthropicKey: anthropicTestKey})
		recorder := anthropicTestServe(t, srv.Handler(), http.MethodPost, anthropicTestSharedPath,
			map[string]string{"x-api-key": anthropicTestKey},
			`{"model":"`+anthropicTestModel+`","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"@midstream"}]}`)
		if recorder.Code != http.StatusOK {
			t.Fatalf("流内故障状态码 = %d，期望 200，响应：%s", recorder.Code, recorder.Body.String())
		}
		if contentType := recorder.Header().Get("Content-Type"); contentType != "text/event-stream; charset=utf-8" {
			t.Fatalf("流内故障 Content-Type = %q", contentType)
		}
		events := anthropicTestParseEvents(t, recorder.Body.String())
		if len(events) < 2 {
			t.Fatalf("SSE 事件数量不足：%d", len(events))
		}
		last := events[len(events)-1]
		if last.Name != "error" {
			t.Fatalf("末个事件 = %s，期望 error", last.Name)
		}
		errorDetail := anthropicTestObject(t, last.Data["error"])
		if errorDetail["type"] != "overloaded_error" || errorDetail["message"] != "mock overload" {
			t.Fatalf("流内错误事件不符合预期：%+v", errorDetail)
		}
		textDeltas := 0
		for _, event := range events {
			if event.Name == "message_stop" {
				t.Fatalf("流内错误后不应发送 message_stop：%+v", events)
			}
			if event.Name == "content_block_delta" {
				delta := anthropicTestObject(t, event.Data["delta"])
				if delta["type"] == "text_delta" {
					textDeltas++
				}
			}
		}
		if textDeltas != 2 {
			t.Fatalf("故障前 text_delta 数量 = %d，期望 2", textDeltas)
		}
		entries := srv.Observer().Recent(0)
		if len(entries) != 1 {
			t.Fatalf("观测记录数 = %d，期望 1", len(entries))
		}
		if entry := entries[0]; entry.StatusCode != http.StatusOK || entry.Cancelled || entry.MatchedScenarioID != anthropicTestErrorID {
			t.Fatalf("流内故障观测记录不符合预期：%+v", entry)
		}
	})

	t.Run("hangAfterChunks", func(t *testing.T) {
		eng := anthropicTestEngine(t, baseTestModels(anthropicTestModel), []engine.Scenario{
			{
				ID:    anthropicTestHangID,
				Name:  "hang-after-chunks",
				Match: engine.MatchRule{Triggers: []string{"@hang"}, Protocols: []string{engine.ProtocolAnthropic}},
				Reply: &engine.TurnPlan{
					Content: "0123456789",
					Stream:  engine.StreamProfile{ChunkSize: 2, HangAfterChunks: 1},
				},
			},
		})
		running := anthropicTestStartServer(t, eng)
		requestCtx, cancelRequest := context.WithCancel(context.Background())
		defer cancelRequest()
		body := `{"model":"` + anthropicTestModel + `","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"@hang"}]}`
		request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, running.BaseURL+"/v1/messages", strings.NewReader(body))
		if err != nil {
			t.Fatalf("构造挂起请求失败：%v", err)
		}
		request.Header.Set("x-api-key", anthropicTestKey)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("发起挂起请求失败：%v", err)
		}
		defer response.Body.Close()
		reader := bufio.NewReader(response.Body)
		sawDelta := false
		for !sawDelta {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				t.Fatalf("收到首个正文分片前流中断：%v", readErr)
			}
			if strings.Contains(line, `"text_delta"`) {
				sawDelta = true
			}
		}
		cancelRequest()

		waitCtx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelWait()
		entry, err := running.Server.Observer().WaitCancelled(waitCtx, anthropicTestHangID)
		if err != nil {
			t.Fatalf("等待取消观测失败：%v", err)
		}
		if !entry.Cancelled || entry.StatusCode != http.StatusOK {
			t.Fatalf("挂起取消观测记录不符合预期：%+v", entry)
		}
		if entry.MatchedScenarioID != anthropicTestHangID {
			t.Fatalf("挂起取消命中场景 = %q，期望 %q", entry.MatchedScenarioID, anthropicTestHangID)
		}
	})
}
