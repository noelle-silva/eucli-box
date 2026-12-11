package scenarios

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"devtools/eucli-mock-llm/engine"
)

func mustBuiltinEngine(t *testing.T) *engine.Engine {
	t.Helper()
	builtinEngine, err := engine.New(DefaultModels(), Builtin())
	if err != nil {
		t.Fatalf("使用内置模型与场景构建引擎失败：%v", err)
	}
	return builtinEngine
}

func mustResolve(t *testing.T, builtinEngine *engine.Engine, req engine.Request) engine.ResolvedTurn {
	t.Helper()
	turn, err := builtinEngine.Resolve(req)
	if err != nil {
		t.Fatalf("解算请求失败（模型=%q，协议=%q）：%v", req.Model, req.Protocol, err)
	}
	return turn
}

func userMessages(prompt string) []engine.Message {
	return []engine.Message{{Role: "user", Text: prompt}}
}

func openAIRequest(prompt string, tools ...engine.ToolDef) engine.Request {
	return engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-gpt",
		Messages: userMessages(prompt),
		Tools:    tools,
	}
}

func appendToolRound(
	messages []engine.Message,
	calls []engine.IncomingToolCall,
	results []engine.IncomingToolResult,
) []engine.Message {
	round := slices.Clone(messages)
	round = append(round,
		engine.Message{Role: "assistant", ToolCalls: calls},
		engine.Message{Role: "tool", ToolResults: results},
	)
	return round
}

func requireFault(t *testing.T, turn engine.ResolvedTurn, mode string, statusCode int, errorType, errorMessage string) {
	t.Helper()
	fault := turn.Fault
	if fault == nil {
		t.Fatalf("场景 %q 未注入预期故障 %q", turn.ScenarioID, mode)
	}
	if fault.Mode != mode || fault.StatusCode != statusCode || fault.ErrorType != errorType || fault.ErrorMessage != errorMessage {
		t.Fatalf("故障配置不符合预期：%+v", fault)
	}
}

func requireToolCall(t *testing.T, turn engine.ResolvedTurn, index int, name, arguments string) {
	t.Helper()
	if len(turn.ToolCalls) <= index {
		t.Fatalf("场景 %q 缺少第 %d 个工具调用（共 %d 个）", turn.ScenarioID, index, len(turn.ToolCalls))
	}
	call := turn.ToolCalls[index]
	if call.Name != name || call.Arguments != arguments {
		t.Fatalf("工具调用不符合预期：name=%q arguments=%q，期望 name=%q arguments=%q",
			call.Name, call.Arguments, name, arguments)
	}
}

func TestDefaultLibrary(t *testing.T) {
	file := DefaultFile()
	if err := engine.ValidateScenarioFile(file); err != nil {
		t.Fatalf("内置场景配置校验失败：%v", err)
	}
	if file.SchemaVersion != engine.SchemaVersion {
		t.Fatalf("schemaVersion = %d，期望 %d", file.SchemaVersion, engine.SchemaVersion)
	}
	if _, err := engine.New(file.Models, file.Scenarios); err != nil {
		t.Fatalf("内置模型与场景构建引擎失败：%v", err)
	}

	wantModels := []engine.ModelSpec{
		{ID: "mock-gpt", DisplayName: "Mock GPT", Protocols: []string{engine.ProtocolOpenAI}},
		{ID: "mock-gpt-reasoning", DisplayName: "Mock GPT Reasoning", Protocols: []string{engine.ProtocolOpenAI}},
		{ID: "mock-claude", DisplayName: "Mock Claude", Protocols: []string{engine.ProtocolAnthropic}},
		{ID: "mock-claude-thinking", DisplayName: "Mock Claude Thinking", Protocols: []string{engine.ProtocolAnthropic}},
		{ID: "mock-fail-primary", DisplayName: "Mock Fail Primary (503)", Protocols: []string{engine.ProtocolOpenAI, engine.ProtocolAnthropic}},
	}
	models := DefaultModels()
	if len(models) != len(wantModels) {
		t.Fatalf("内置模型数量 = %d，期望 %d", len(models), len(wantModels))
	}
	for index, want := range wantModels {
		model := models[index]
		if model.ID != want.ID || model.DisplayName != want.DisplayName || !slices.Equal(model.Protocols, want.Protocols) {
			t.Fatalf("内置模型 %d 不符合预期：%+v", index, model)
		}
	}

	scenarios := Builtin()
	if len(scenarios) != builtinScenarioCount {
		t.Fatalf("内置场景数量 = %d，期望 %d", len(scenarios), builtinScenarioCount)
	}
	if len(file.Models) != len(models) || len(file.Scenarios) != len(scenarios) {
		t.Fatalf("DefaultFile 未完整包含内置模型与场景")
	}

	summaries := mustBuiltinEngine(t).Scenarios()
	if len(summaries) != len(scenarios) {
		t.Fatalf("引擎场景摘要数量 = %d，期望 %d", len(summaries), len(scenarios))
	}
}

func TestBuiltinReturnsIndependentCopies(t *testing.T) {
	first := Builtin()
	first[0].Priority = 999
	first[0].Match.Triggers = append(first[0].Match.Triggers, "mutated-trigger")
	first[0].Reply.Fault.ErrorMessage = "mutated-message"

	second := Builtin()
	if second[0].Priority == 999 ||
		slices.Contains(second[0].Match.Triggers, "mutated-trigger") ||
		second[0].Reply.Fault.ErrorMessage == "mutated-message" {
		t.Fatalf("Builtin 返回了共享可变状态")
	}

	models := DefaultModels()
	models[0].Protocols[0] = "mutated-protocol"
	if again := DefaultModels(); again[0].Protocols[0] == "mutated-protocol" {
		t.Fatalf("DefaultModels 返回了共享可变状态")
	}
}

func TestBuiltinTriggerUniqueness(t *testing.T) {
	scenarios := Builtin()
	triggerOwners := make(map[string]int, len(scenarios))
	fallbackCount := 0
	modelFilterCount := 0
	for _, scenario := range scenarios {
		if scenario.Match.Fallback {
			fallbackCount++
		}
		if slices.Contains(scenario.Match.Models, "mock-fail-primary") {
			modelFilterCount++
		}
		for _, trigger := range scenario.Match.Triggers {
			triggerOwners[strings.ToLower(trigger)]++
		}
	}
	if len(triggerOwners) != 16 {
		t.Fatalf("内置触发词数量 = %d，期望 16", len(triggerOwners))
	}
	for trigger, owners := range triggerOwners {
		if owners != 1 {
			t.Errorf("触发词 %q 被 %d 个场景同时声明，无法唯一命中", trigger, owners)
		}
	}
	if fallbackCount != 1 {
		t.Fatalf("兜底场景数量 = %d，期望 1", fallbackCount)
	}
	if modelFilterCount != 1 {
		t.Fatalf("声明 mock-fail-primary 模型过滤的场景数量 = %d，期望 1", modelFilterCount)
	}
}

func TestBuiltinScenariosMatchAndBehave(t *testing.T) {
	builtinEngine := mustBuiltinEngine(t)

	type builtinCase struct {
		id       string
		model    string
		protocol string
		prompt   string
		images   int
		check    func(t *testing.T, turn engine.ResolvedTurn)
	}

	cases := []builtinCase{
		{
			id:       "model-fail-primary",
			model:    "mock-fail-primary",
			protocol: engine.ProtocolOpenAI,
			prompt:   "任意请求",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				requireFault(t, turn, engine.FaultHTTPError, 503, "service_unavailable", "mock primary upstream temporarily unavailable")
			},
		},
		{
			id:       "error-429",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:error-429",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				requireFault(t, turn, engine.FaultHTTPError, 429, "rate_limit_error", "mock upstream rate limit exceeded")
			},
		},
		{
			id:       "error-500",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:error-500",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				requireFault(t, turn, engine.FaultHTTPError, 500, "api_error", "mock upstream internal server error")
			},
		},
		{
			id:       "stream-error-mid",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-error-mid",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if utf8.RuneCountInString(turn.Content) < 60 {
					t.Fatalf("正文不足 60 字：%q", turn.Content)
				}
				if turn.Stream != (engine.StreamProfile{ChunkSize: 8, ChunkDelayMs: 5}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
				requireFault(t, turn, engine.FaultMidStreamError, 500, "api_error", "mock mid-stream failure")
				if turn.Fault.AfterChunks != 3 {
					t.Fatalf("AfterChunks = %d，期望 3", turn.Fault.AfterChunks)
				}
			},
		},
		{
			id:       "stream-drop-mid",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-drop-mid",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if utf8.RuneCountInString(turn.Content) < 60 {
					t.Fatalf("正文不足 60 字：%q", turn.Content)
				}
				if turn.Stream != (engine.StreamProfile{ChunkSize: 8, ChunkDelayMs: 5}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
				requireFault(t, turn, engine.FaultMidStreamDrop, 0, "", "")
				if turn.Fault.AfterChunks != 2 {
					t.Fatalf("AfterChunks = %d，期望 2", turn.Fault.AfterChunks)
				}
			},
		},
		{
			id:       "stream-hang",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-hang",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				want := "流式挂起测试开始：已推送首段内容，等待外部取消信号..."
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
				wantStream := engine.StreamProfile{ChunkSize: 8, ChunkDelayMs: 5, HangAfterChunks: 2}
				if turn.Stream != wantStream {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "tool-chain",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:tool-chain",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.ToolRound != 0 || turn.Content != "正在执行第一步工具检查..." {
					t.Fatalf("第 0 步不符合预期：toolRound=%d content=%q", turn.ToolRound, turn.Content)
				}
				requireToolCall(t, turn, 0, "mock_step_tool", `{"stage":1,"action":"inspect"}`)
				wantStream := engine.StreamProfile{ChunkSize: 8, ChunkDelayMs: 5, ToolArgChunkSize: 10}
				if turn.Stream != wantStream {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "tool-parallel",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:tool-parallel",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.ToolRound != 0 || len(turn.ToolCalls) != 2 {
					t.Fatalf("第 0 步工具调用数量不符合预期：toolRound=%d calls=%d", turn.ToolRound, len(turn.ToolCalls))
				}
				requireToolCall(t, turn, 0, "mock_weather", `{"city":"Shanghai"}`)
				requireToolCall(t, turn, 1, "mock_clock", `{"timezone":"Asia/Shanghai"}`)
			},
		},
		{
			id:       "tool-single",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:tool-single",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.ToolRound != 0 || len(turn.ToolCalls) != 1 {
					t.Fatalf("第 0 步工具调用数量不符合预期：toolRound=%d calls=%d", turn.ToolRound, len(turn.ToolCalls))
				}
				requireToolCall(t, turn, 0, "mock_lookup", `{"query":"status"}`)
			},
		},
		{
			id:       "redacted-thinking",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:redacted-thinking",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.RedactedThinking != "mock-redacted-opaque-blob-v1" ||
					turn.Reasoning != "补充可见推理步骤：结合脱敏思考块得出结论。" ||
					turn.ReasoningSignature != "sig_mock_redacted_1" {
					t.Fatalf("思考块字段不符合预期：%+v", turn)
				}
				want := "已返回包含加密思考块与可见思考块的完整回答（模型：mock-gpt）。"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
			},
		},
		{
			id:       "reasoning",
			model:    "mock-claude",
			protocol: engine.ProtocolAnthropic,
			prompt:   "@mock:reasoning",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				wantReasoning := "第一步：分析请求目标与上下文。\n第二步：确认模型 mock-claude 与协议 anthropic。\n第三步：组织简洁清晰的最终答复。"
				if turn.Reasoning != wantReasoning || turn.ReasoningSignature != "sig_mock_reasoning_1" {
					t.Fatalf("推理字段不符合预期：%+v", turn)
				}
				want := "这是带有完整推理过程的仿真答复（模型：mock-claude，协议：anthropic）。"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
			},
		},
		{
			id:       "multimodal",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:multimodal",
			images:   3,
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				want := "多模态校验通过：本次请求共携带 3 张图片，模型=mock-gpt，协议=openai。"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
			},
		},
		{
			id:       "rich-markdown",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:rich-markdown",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				markers := []string{"## ", "### ", "| --- |", "```go", "```json", "$E = mc^2$", "$$", "```mermaid"}
				for _, marker := range markers {
					if !strings.Contains(turn.Content, marker) {
						t.Fatalf("富 Markdown 缺少标记 %q", marker)
					}
				}
				if !utf8.ValidString(turn.Content) {
					t.Fatalf("富 Markdown 不是合法 UTF-8")
				}
			},
		},
		{
			id:       "stream-fast",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-fast",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.Stream != (engine.StreamProfile{ChunkSize: 6, ChunkDelayMs: 2}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "stream-burst",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-burst",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				if turn.Stream != (engine.StreamProfile{ChunkSize: 4, ChunkDelayMs: 0}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "stream-slow",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:stream-slow",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				want := "这是一段刻意放慢节奏的流式回复，用于观察首字等待态、打字机效果以及客户端手动停止按钮的响应体验。"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
				wantStream := engine.StreamProfile{InitialDelayMs: 120, ChunkSize: 4, ChunkDelayMs: 40}
				if turn.Stream != wantStream {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "basic",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "@mock:basic",
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				want := "基础仿真响应正常（模型=mock-gpt，协议=openai）。"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
				if turn.Stream != (engine.StreamProfile{ChunkSize: 12, ChunkDelayMs: 2}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
		{
			id:       "default-echo",
			model:    "mock-gpt",
			protocol: engine.ProtocolOpenAI,
			prompt:   "你好，请回显",
			images:   2,
			check: func(t *testing.T, turn engine.ResolvedTurn) {
				want := "【仿真上游回显】协议=openai，模型=mock-gpt，图片数=2，收到输入：你好，请回显"
				if turn.Content != want {
					t.Fatalf("正文 = %q，期望 %q", turn.Content, want)
				}
				if turn.Stream != (engine.StreamProfile{ChunkSize: 16, ChunkDelayMs: 2}) {
					t.Fatalf("流式节奏不符合预期：%+v", turn.Stream)
				}
			},
		},
	}

	if len(cases) != builtinScenarioCount {
		t.Fatalf("用例数量 = %d，期望 %d", len(cases), builtinScenarioCount)
	}
	for _, testCase := range cases {
		t.Run(testCase.id, func(t *testing.T) {
			turn := mustResolve(t, builtinEngine, engine.Request{
				Protocol: testCase.protocol,
				Model:    testCase.model,
				Messages: []engine.Message{{Role: "user", Text: testCase.prompt, ImageCount: testCase.images}},
			})
			if turn.ScenarioID != testCase.id {
				t.Fatalf("命中场景 = %q，期望 %q", turn.ScenarioID, testCase.id)
			}
			if testCase.check != nil {
				testCase.check(t, turn)
			}
		})
	}
}

func TestToolSingleScenario(t *testing.T) {
	builtinEngine := mustBuiltinEngine(t)
	base := userMessages("@mock:tool-single")
	request := engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-gpt",
		Messages: base,
		Tools:    []engine.ToolDef{{Name: "lookup_tool"}},
	}

	turn := mustResolve(t, builtinEngine, request)
	if turn.ScenarioID != "tool-single" || turn.ToolRound != 0 || turn.FinishReason != "tool_calls" {
		t.Fatalf("第 0 轮不符合预期：%+v", turn)
	}
	requireToolCall(t, turn, 0, "lookup_tool", `{"query":"status"}`)
	if turn.ToolCalls[0].ID != "call_mock_0_1" {
		t.Fatalf("工具调用 ID = %q，期望 call_mock_0_1", turn.ToolCalls[0].ID)
	}

	request.Tools = nil
	turn = mustResolve(t, builtinEngine, request)
	requireToolCall(t, turn, 0, "mock_lookup", `{"query":"status"}`)

	firstRound := appendToolRound(base,
		[]engine.IncomingToolCall{{ID: "call_mock_0_1", Name: "lookup_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_0_1", Content: "status=healthy"}},
	)
	request.Messages = firstRound
	turn = mustResolve(t, builtinEngine, request)
	if turn.ToolRound != 1 || turn.Content != "工具执行结果已收到：status=healthy" ||
		len(turn.ToolCalls) != 0 || turn.FinishReason != "stop" {
		t.Fatalf("第 1 轮不符合预期：%+v", turn)
	}

	secondRound := appendToolRound(firstRound,
		[]engine.IncomingToolCall{{ID: "call_mock_1_1", Name: "lookup_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_1_1", Content: "status=degraded"}},
	)
	request.Messages = secondRound
	turn = mustResolve(t, builtinEngine, request)
	if turn.ToolRound != 2 || turn.Content != "工具执行结果已收到：status=degraded" || len(turn.ToolCalls) != 0 {
		t.Fatalf("第 2 轮不符合预期：%+v", turn)
	}
}

func TestToolParallelScenario(t *testing.T) {
	builtinEngine := mustBuiltinEngine(t)
	base := userMessages("@mock:tool-parallel")
	request := engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-gpt",
		Messages: base,
		Tools:    []engine.ToolDef{{Name: "weather_tool"}, {Name: "clock_tool"}},
	}

	turn := mustResolve(t, builtinEngine, request)
	if turn.ScenarioID != "tool-parallel" || turn.ToolRound != 0 || len(turn.ToolCalls) != 2 {
		t.Fatalf("第 0 轮不符合预期：%+v", turn)
	}
	requireToolCall(t, turn, 0, "weather_tool", `{"city":"Shanghai"}`)
	requireToolCall(t, turn, 1, "clock_tool", `{"timezone":"Asia/Shanghai"}`)

	request.Tools = nil
	turn = mustResolve(t, builtinEngine, request)
	requireToolCall(t, turn, 0, "mock_weather", `{"city":"Shanghai"}`)
	requireToolCall(t, turn, 1, "mock_clock", `{"timezone":"Asia/Shanghai"}`)

	firstRound := appendToolRound(base,
		[]engine.IncomingToolCall{
			{ID: "call_mock_0_1", Name: "weather_tool"},
			{ID: "call_mock_0_2", Name: "clock_tool"},
		},
		[]engine.IncomingToolResult{
			{ToolCallID: "call_mock_0_1", Content: "上海晴 26℃"},
			{ToolCallID: "call_mock_0_2", Content: "上海时间 20:30"},
		},
	)
	request.Messages = firstRound
	turn = mustResolve(t, builtinEngine, request)
	want := "并行工具调用结果汇总（2 项）：[call_mock_0_1] 上海晴 26℃; [call_mock_0_2] 上海时间 20:30"
	if turn.ToolRound != 1 || turn.Content != want || len(turn.ToolCalls) != 0 {
		t.Fatalf("第 1 轮不符合预期：%+v", turn)
	}

	secondRound := appendToolRound(firstRound,
		[]engine.IncomingToolCall{{ID: "call_mock_1_1", Name: "weather_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_1_1", Content: "北京多云 18℃"}},
	)
	request.Messages = secondRound
	turn = mustResolve(t, builtinEngine, request)
	if turn.ToolRound != 2 || !strings.Contains(turn.Content, "（3 项）") || !strings.Contains(turn.Content, "[call_mock_1_1] 北京多云 18℃") {
		t.Fatalf("第 2 轮不符合预期：%+v", turn)
	}
}

func TestToolChainScenario(t *testing.T) {
	builtinEngine := mustBuiltinEngine(t)
	base := userMessages("@mock:tool-chain")
	request := engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-gpt",
		Messages: base,
		Tools:    []engine.ToolDef{{Name: "search_tool"}},
	}

	turn := mustResolve(t, builtinEngine, request)
	if turn.ScenarioID != "tool-chain" || turn.ToolRound != 0 || turn.Content != "正在执行第一步工具检查..." {
		t.Fatalf("第 0 轮不符合预期：%+v", turn)
	}
	requireToolCall(t, turn, 0, "search_tool", `{"stage":1,"action":"inspect"}`)

	request.Tools = nil
	turn = mustResolve(t, builtinEngine, request)
	requireToolCall(t, turn, 0, "mock_step_tool", `{"stage":1,"action":"inspect"}`)

	firstRound := appendToolRound(base,
		[]engine.IncomingToolCall{{ID: "call_mock_0_1", Name: "search_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_0_1", Content: "stage=1 complete"}},
	)
	request.Messages = firstRound
	request.Tools = []engine.ToolDef{{Name: "search_tool"}}
	turn = mustResolve(t, builtinEngine, request)
	if turn.ToolRound != 1 || turn.Content != "第一步完成，继续第二步工具调用..." {
		t.Fatalf("第 1 轮不符合预期：%+v", turn)
	}
	requireToolCall(t, turn, 0, "search_tool", `{"stage":2,"action":"summarize"}`)

	request.Tools = nil
	turn = mustResolve(t, builtinEngine, request)
	requireToolCall(t, turn, 0, "mock_step_tool", `{"stage":2,"action":"summarize"}`)

	secondRound := appendToolRound(firstRound,
		[]engine.IncomingToolCall{{ID: "call_mock_1_1", Name: "search_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_1_1", Content: "stage=2 complete"}},
	)
	request.Messages = secondRound
	turn = mustResolve(t, builtinEngine, request)
	want := "多轮工具调用全部完成（共 2 条结果）：[call_mock_0_1] stage=1 complete; [call_mock_1_1] stage=2 complete"
	if turn.ToolRound != 2 || turn.Content != want || len(turn.ToolCalls) != 0 {
		t.Fatalf("第 2 轮不符合预期：%+v", turn)
	}
}

func TestStreamingPerformanceScenarios(t *testing.T) {
	builtinEngine := mustBuiltinEngine(t)
	cases := []struct {
		id        string
		prompt    string
		minChunks int
		minRunes  int
	}{
		{id: "stream-fast", prompt: "@mock:stream-fast", minChunks: 100, minRunes: 1000},
		{id: "stream-burst", prompt: "@mock:stream-burst", minChunks: 1500, minRunes: 6000},
	}
	for _, testCase := range cases {
		t.Run(testCase.id, func(t *testing.T) {
			turn := mustResolve(t, builtinEngine, openAIRequest(testCase.prompt))
			if turn.ScenarioID != testCase.id {
				t.Fatalf("命中场景 = %q，期望 %q", turn.ScenarioID, testCase.id)
			}
			if turn.Stream.ChunkSize <= 0 {
				t.Fatalf("分片大小 = %d，期望正整数", turn.Stream.ChunkSize)
			}
			chunks := engine.SplitRunes(turn.Content, turn.Stream.ChunkSize)
			if len(chunks) <= testCase.minChunks {
				t.Fatalf("展开分片数量 = %d，期望大于 %d", len(chunks), testCase.minChunks)
			}
			if runes := utf8.RuneCountInString(turn.Content); runes <= testCase.minRunes {
				t.Fatalf("展开正文字符数 = %d，期望大于 %d", runes, testCase.minRunes)
			}
			if joined := strings.Join(chunks, ""); joined != turn.Content {
				t.Fatalf("分片拼接结果与展开正文不一致")
			}
		})
	}
}

func TestExampleScenarioFileJSON(t *testing.T) {
	data := ExampleScenarioFileJSON()
	if !utf8.Valid(data) {
		t.Fatalf("示例配置不是合法 UTF-8")
	}
	file, err := engine.LoadFileBytes(data)
	if err != nil {
		t.Fatalf("示例配置解码校验失败：%v", err)
	}
	if file.SchemaVersion != engine.SchemaVersion {
		t.Fatalf("示例配置 schemaVersion = %d，期望 %d", file.SchemaVersion, engine.SchemaVersion)
	}
	if len(file.Models) != 1 || file.Models[0].ID != "mock-custom-demo" {
		t.Fatalf("示例模型不符合预期：%+v", file.Models)
	}
	if len(file.Scenarios) != 2 {
		t.Fatalf("示例场景数量 = %d，期望 2", len(file.Scenarios))
	}
	exampleIDs := []string{file.Scenarios[0].ID, file.Scenarios[1].ID}
	if !slices.Contains(exampleIDs, "custom-hello") || !slices.Contains(exampleIDs, "custom-tool") {
		t.Fatalf("示例场景 ID 不符合预期：%v", exampleIDs)
	}

	models, mergedScenarios, err := engine.Merge(DefaultModels(), Builtin(), []engine.ScenarioFile{file})
	if err != nil {
		t.Fatalf("示例配置与内置场景合并失败：%v", err)
	}
	mergedEngine, err := engine.New(models, mergedScenarios)
	if err != nil {
		t.Fatalf("合并后构建引擎失败：%v", err)
	}

	turn := mustResolve(t, mergedEngine, engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-custom-demo",
		Messages: userMessages("@custom:hello"),
	})
	if turn.ScenarioID != "custom-hello" || !strings.Contains(turn.Content, "mock-custom-demo") {
		t.Fatalf("自定义单轮场景命中失败：%+v", turn)
	}

	request := engine.Request{
		Protocol: engine.ProtocolOpenAI,
		Model:    "mock-custom-demo",
		Messages: userMessages("@custom:tool"),
		Tools:    []engine.ToolDef{{Name: "demo_tool"}},
	}
	turn = mustResolve(t, mergedEngine, request)
	if turn.ScenarioID != "custom-tool" || turn.ToolRound != 0 {
		t.Fatalf("自定义工具场景第 0 轮命中失败：%+v", turn)
	}
	requireToolCall(t, turn, 0, "demo_tool", `{"query":"demo"}`)

	request.Messages = appendToolRound(request.Messages,
		[]engine.IncomingToolCall{{ID: "call_mock_0_1", Name: "demo_tool"}},
		[]engine.IncomingToolResult{{ToolCallID: "call_mock_0_1", Content: "demo result"}},
	)
	turn = mustResolve(t, mergedEngine, request)
	if turn.ScenarioID != "custom-tool" || turn.ToolRound != 1 ||
		!strings.Contains(turn.Content, "1 条结果") || !strings.Contains(turn.Content, "[call_mock_0_1] demo result") {
		t.Fatalf("自定义工具场景第 1 轮命中失败：%+v", turn)
	}
}
