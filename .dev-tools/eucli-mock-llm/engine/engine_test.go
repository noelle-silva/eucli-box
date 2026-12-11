package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

const validScenarioJSON = `{
  "schemaVersion": 1,
  "models": [
    {"id": "mock-gpt", "displayName": "Mock GPT", "protocols": ["openai"]}
  ],
  "scenarios": [
    {
      "id": "hello",
      "name": "问候",
      "description": "首轮问候并触发工具",
      "priority": 10,
      "match": {
        "triggers": ["hello"],
        "models": ["mock-*"],
        "scope": "last_user",
        "hasTools": true
      },
      "steps": [
        {
          "content": "第一轮 {{prompt}}",
          "toolCalls": [
            {"name": "$first_tool", "fallback": "mock_tool", "arguments": {"x": 1}}
          ]
        },
        {
          "content": "第二轮",
          "fault": {"mode": "mid_stream_drop", "afterChunks": 3}
        }
      ]
    }
  ]
}`

func mustReply(content string) *TurnPlan {
	return &TurnPlan{Content: content}
}

func boolPointer(value bool) *bool {
	return &value
}

func mustNewEngine(t *testing.T, models []ModelSpec, scenarios []Scenario) *Engine {
	t.Helper()
	engine, err := New(models, scenarios)
	if err != nil {
		t.Fatalf("构建引擎失败：%v", err)
	}
	return engine
}

func mustResolve(t *testing.T, engine *Engine, req Request) ResolvedTurn {
	t.Helper()
	turn, err := engine.Resolve(req)
	if err != nil {
		t.Fatalf("解算请求失败：%v", err)
	}
	return turn
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入测试文件 %s 失败：%v", path, err)
	}
}

func TestLoadFileBytesStrictValidation(t *testing.T) {
	file, err := LoadFileBytes([]byte(validScenarioJSON))
	if err != nil {
		t.Fatalf("合法配置解析失败：%v", err)
	}
	if file.SchemaVersion != SchemaVersion {
		t.Fatalf("SchemaVersion = %d，期望 %d", file.SchemaVersion, SchemaVersion)
	}
	if len(file.Models) != 1 || file.Models[0].ID != "mock-gpt" {
		t.Fatalf("模型解析结果不符合预期：%+v", file.Models)
	}
	if len(file.Scenarios) != 1 || len(file.Scenarios[0].Steps) != 2 {
		t.Fatalf("场景解析结果不符合预期：%+v", file.Scenarios)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "未知顶层字段",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x"}}],"unknown":true}`,
		},
		{
			name: "未知嵌套字段",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true,"bogus":1},"reply":{"content":"x"}}]}`,
		},
		{
			name: "版本错误",
			raw:  `{"schemaVersion":2,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x"}}]}`,
		},
		{
			name: "缺少版本",
			raw:  `{"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x"}}]}`,
		},
		{
			name: "场景ID重复",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x"}},{"id":"a","match":{"fallback":true},"reply":{"content":"y"}}]}`,
		},
		{
			name: "非法正则",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"regex":"("},"reply":{"content":"x"}}]}`,
		},
		{
			name: "reply与steps同时配置",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x"},"steps":[{"content":"y"}]}]}`,
		},
		{
			name: "reply与steps同时为空",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true}}]}`,
		},
		{
			name: "非fallback缺少过滤条件",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{},"reply":{"content":"x"}}]}`,
		},
		{
			name: "非法scope",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"triggers":["x"],"scope":"global"},"reply":{"content":"x"}}]}`,
		},
		{
			name: "非法faultMode",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","fault":{"mode":"explode"}}}]}`,
		},
		{
			name: "非法工具索引",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","toolCalls":[{"name":"$tool:abc"}]}}]}`,
		},
		{
			name: "负数工具索引",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","toolCalls":[{"name":"$tool:-1"}]}}]}`,
		},
		{
			name: "未知动态工具名",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","toolCalls":[{"name":"$unknown"}]}}]}`,
		},
		{
			name: "工具参数不是对象",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","toolCalls":[{"name":"t","arguments":[1,2]}]}}]}`,
		},
		{
			name: "负数repeatCount",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","repeatText":"!","repeatCount":-1}}]}`,
		},
		{
			name: "负数流式延迟",
			raw:  `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"x","stream":{"chunkDelayMs":-5}}}]}`,
		},
		{
			name: "非法模型协议",
			raw:  `{"schemaVersion":1,"models":[{"id":"m","protocols":["gemini"]}],"scenarios":[]}`,
		},
		{
			name: "多余内容",
			raw:  validScenarioJSON + `{}`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := LoadFileBytes([]byte(testCase.raw)); err == nil {
				t.Fatalf("期望校验失败，但解析通过了")
			}
		})
	}
}

func TestLoadFileAndLoadDir(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "b.json"), `{"schemaVersion":1,"scenarios":[{"id":"b","match":{"fallback":true},"reply":{"content":"B"}}]}`)
	writeTestFile(t, filepath.Join(dir, "a.json"), `{"schemaVersion":1,"scenarios":[{"id":"a","match":{"fallback":true},"reply":{"content":"A"}}]}`)
	writeTestFile(t, filepath.Join(dir, "notes.txt"), `not json`)
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o700); err != nil {
		t.Fatalf("创建子目录失败：%v", err)
	}
	writeTestFile(t, filepath.Join(dir, "nested", "c.json"), `{"schemaVersion":1,"scenarios":[]}`)

	files, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("加载目录失败：%v", err)
	}
	if len(files) != 2 {
		t.Fatalf("加载文件数量 = %d，期望 2", len(files))
	}
	if files[0].Scenarios[0].ID != "a" || files[1].Scenarios[0].ID != "b" {
		t.Fatalf("目录加载顺序不符合词典序：%q, %q", files[0].Scenarios[0].ID, files[1].Scenarios[0].ID)
	}

	single, err := LoadFile(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatalf("加载单文件失败：%v", err)
	}
	if single.Scenarios[0].ID != "a" {
		t.Fatalf("单文件场景 ID = %q，期望 a", single.Scenarios[0].ID)
	}

	if _, err := LoadDir(filepath.Join(dir, "missing")); err == nil {
		t.Fatalf("目录不存在时应当报错")
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	if _, err := New(nil, []Scenario{{ID: "bad", Match: MatchRule{Triggers: []string{"x"}}}}); err == nil {
		t.Fatalf("缺少 reply/steps 的场景应当被拒绝")
	}
	if _, err := New([]ModelSpec{{ID: "m", Protocols: []string{"gemini"}}}, nil); err == nil {
		t.Fatalf("非法模型协议应当被拒绝")
	}
	if _, err := New(nil, []Scenario{
		{ID: "a", Match: MatchRule{Fallback: true}, Reply: mustReply("a")},
		{ID: "a", Match: MatchRule{Fallback: true}, Reply: mustReply("b")},
	}); err == nil {
		t.Fatalf("重复场景 ID 应当被拒绝")
	}
}

func TestResolvePriorityTriggerAndFallback(t *testing.T) {
	engine := mustNewEngine(t, nil, []Scenario{
		{ID: "fallback", Match: MatchRule{Fallback: true}, Reply: mustReply("fallback")},
		{ID: "low", Priority: 1, Match: MatchRule{Triggers: []string{"hello"}}, Reply: mustReply("low")},
		{ID: "high", Priority: 5, Match: MatchRule{Triggers: []string{"hello"}}, Reply: mustReply("high")},
	})

	turn := mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "mock-model",
		Messages: []Message{{Role: roleUser, Text: "HeLLo World"}},
	})
	if turn.ScenarioID != "high" || turn.Content != "high" {
		t.Fatalf("大小写不敏感触发与优先级选择失败：%+v", turn)
	}

	turn = mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "mock-model",
		Messages: []Message{{Role: roleUser, Text: "nothing matches"}},
	})
	if turn.ScenarioID != "fallback" || turn.Content != "fallback" {
		t.Fatalf("兜底匹配失败：%+v", turn)
	}
}

func TestResolveRegexAndScope(t *testing.T) {
	regexEngine := mustNewEngine(t, nil, []Scenario{
		{ID: "regex", Match: MatchRule{Regex: `^code:\d+$`}, Reply: mustReply("regex")},
	})
	turn := mustResolve(t, regexEngine, Request{
		Protocol: ProtocolOpenAI,
		Messages: []Message{{Role: roleUser, Text: "code:42"}},
	})
	if turn.ScenarioID != "regex" {
		t.Fatalf("正则匹配失败：%+v", turn)
	}

	scopeEngine := mustNewEngine(t, nil, []Scenario{
		{ID: "last", Match: MatchRule{Triggers: []string{"deck"}}, Reply: mustReply("last")},
		{ID: "any", Match: MatchRule{Triggers: []string{"earlier"}, Scope: MatchScopeAnyUser}, Reply: mustReply("any")},
	})
	history := []Message{
		{Role: roleUser, Text: "earlier deck question"},
		{Role: "assistant", Text: "answer"},
		{Role: roleUser, Text: "latest question"},
	}
	turn = mustResolve(t, scopeEngine, Request{Protocol: ProtocolOpenAI, Messages: history})
	if turn.ScenarioID != "any" {
		t.Fatalf("any_user 应命中历史消息，实际 %q", turn.ScenarioID)
	}

	latest := []Message{
		{Role: roleUser, Text: "earlier question"},
		{Role: "assistant", Text: "answer"},
		{Role: roleUser, Text: "deck now"},
	}
	turn = mustResolve(t, scopeEngine, Request{Protocol: ProtocolOpenAI, Messages: latest})
	if turn.ScenarioID != "last" {
		t.Fatalf("last_user 应命中最新用户消息，实际 %q", turn.ScenarioID)
	}
}

func TestResolveModelProtocolAndHasTools(t *testing.T) {
	engine := mustNewEngine(t, nil, []Scenario{
		{ID: "exact", Match: MatchRule{Models: []string{"gpt-4o"}, Protocols: []string{ProtocolOpenAI}}, Reply: mustReply("exact")},
		{ID: "prefix", Match: MatchRule{Models: []string{"claude-*"}, Protocols: []string{ProtocolAnthropic}}, Reply: mustReply("prefix")},
		{ID: "tools", Match: MatchRule{HasTools: boolPointer(true)}, Reply: mustReply("tools")},
		{ID: "no-tools", Match: MatchRule{HasTools: boolPointer(false)}, Reply: mustReply("no-tools")},
	})

	turn := mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "gpt-4o",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
	})
	if turn.ScenarioID != "exact" {
		t.Fatalf("模型精确匹配失败：%q", turn.ScenarioID)
	}

	turn = mustResolve(t, engine, Request{
		Protocol: ProtocolAnthropic,
		Model:    "claude-3-5-sonnet",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
	})
	if turn.ScenarioID != "prefix" {
		t.Fatalf("模型前缀匹配/协议限定失败：%q", turn.ScenarioID)
	}

	turn = mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "other-model",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
	})
	if turn.ScenarioID != "no-tools" {
		t.Fatalf("hasTools=false 匹配失败：%q", turn.ScenarioID)
	}

	turn = mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "other-model",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
		Tools:    []ToolDef{{Name: "t"}},
	})
	if turn.ScenarioID != "tools" {
		t.Fatalf("hasTools=true 匹配失败：%q", turn.ScenarioID)
	}
}

func TestMergeOverridesAndPriorityOrdering(t *testing.T) {
	baseModels := []ModelSpec{
		{ID: "m1", DisplayName: "内置一"},
		{ID: "m2", DisplayName: "内置二", Protocols: []string{ProtocolOpenAI}},
	}
	baseScenarios := []Scenario{
		{ID: "builtin-fallback", Match: MatchRule{Fallback: true, Models: []string{"fallback-model"}}, Reply: mustReply("内置兜底")},
		{ID: "builtin-same", Match: MatchRule{Triggers: []string{"same"}}, Reply: mustReply("内置同优先")},
		{ID: "builtin-high", Priority: 10, Match: MatchRule{Triggers: []string{"high"}}, Reply: mustReply("内置高优")},
	}
	extras := []ScenarioFile{{
		SchemaVersion: SchemaVersion,
		Models: []ModelSpec{
			{ID: "m2", DisplayName: "外挂覆盖二", Protocols: []string{ProtocolAnthropic}},
			{ID: "m3", DisplayName: "外挂三"},
		},
		Scenarios: []Scenario{
			{ID: "external-same", Match: MatchRule{Triggers: []string{"same"}}, Reply: mustReply("外挂同优先")},
			{ID: "builtin-fallback", Match: MatchRule{Fallback: true, Models: []string{"fallback-model"}}, Reply: mustReply("外挂覆盖兜底")},
		},
	}}

	models, scenarios, err := Merge(baseModels, baseScenarios, extras)
	if err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	if len(models) != 3 || models[0].ID != "m1" || models[1].ID != "m2" || models[2].ID != "m3" {
		t.Fatalf("模型合并顺序不符合预期：%+v", models)
	}
	if models[1].DisplayName != "外挂覆盖二" || len(models[1].Protocols) != 1 || models[1].Protocols[0] != ProtocolAnthropic {
		t.Fatalf("同名模型未被外挂覆盖：%+v", models[1])
	}
	if len(scenarios) != 4 {
		t.Fatalf("合并后场景数量 = %d，期望 4", len(scenarios))
	}
	if scenarios[0].ID != "builtin-high" {
		t.Fatalf("高优先级场景应排在最前，实际 %q", scenarios[0].ID)
	}
	externalIndex := slices.IndexFunc(scenarios, func(scenario Scenario) bool { return scenario.ID == "external-same" })
	builtinIndex := slices.IndexFunc(scenarios, func(scenario Scenario) bool { return scenario.ID == "builtin-same" })
	if externalIndex < 0 || builtinIndex < 0 || externalIndex > builtinIndex {
		t.Fatalf("同优先级外挂场景应排在内置场景之前：external=%d builtin=%d", externalIndex, builtinIndex)
	}
	var overridden *Scenario
	for index := range scenarios {
		if scenarios[index].ID == "builtin-fallback" {
			overridden = &scenarios[index]
		}
	}
	if overridden == nil || overridden.Reply == nil || overridden.Reply.Content != "外挂覆盖兜底" {
		t.Fatalf("同名场景未被外挂覆盖：%+v", overridden)
	}

	engine := mustNewEngine(t, models, scenarios)
	turn := mustResolve(t, engine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "m1",
		Messages: []Message{{Role: roleUser, Text: "same"}},
	})
	if turn.Content != "外挂同优先" {
		t.Fatalf("同优先级应优先命中外部场景，实际 %q", turn.Content)
	}

	if _, _, err := Merge(nil, nil, []ScenarioFile{{Scenarios: []Scenario{{ID: "bad"}}}}); err == nil {
		t.Fatalf("非法外部场景应当在合并时报错")
	}
}

func TestEngineModelsAndScenarios(t *testing.T) {
	engine := mustNewEngine(t,
		[]ModelSpec{
			{ID: "all"},
			{ID: "openai-only", Protocols: []string{ProtocolOpenAI}},
			{ID: "anthropic-only", Protocols: []string{ProtocolAnthropic}},
		},
		[]Scenario{
			{
				ID:       "low",
				Name:     "低优先级",
				Priority: 1,
				Match:    MatchRule{Triggers: []string{"low"}},
				Steps:    []TurnPlan{{Content: "one"}, {Content: "two"}},
			},
			{
				ID:       "high",
				Name:     "高优先级",
				Priority: 9,
				Match:    MatchRule{Fallback: true},
				Reply:    mustReply("high"),
			},
		})

	if models := engine.Models(""); len(models) != 3 {
		t.Fatalf("Models(\"\") 数量 = %d，期望 3", len(models))
	}
	openaiModels := engine.Models(ProtocolOpenAI)
	if len(openaiModels) != 2 || openaiModels[0].ID != "all" || openaiModels[1].ID != "openai-only" {
		t.Fatalf("OpenAI 模型过滤失败：%+v", openaiModels)
	}
	anthropicModels := engine.Models(ProtocolAnthropic)
	if len(anthropicModels) != 2 || anthropicModels[1].ID != "anthropic-only" {
		t.Fatalf("Anthropic 模型过滤失败：%+v", anthropicModels)
	}

	summaries := engine.Scenarios()
	if len(summaries) != 2 {
		t.Fatalf("场景摘要数量 = %d，期望 2", len(summaries))
	}
	if summaries[0].ID != "high" || summaries[0].Priority != 9 || summaries[0].StepCount != 1 {
		t.Fatalf("高优先级场景摘要不符合预期：%+v", summaries[0])
	}
	if summaries[1].ID != "low" || summaries[1].StepCount != 2 || !slices.Equal(summaries[1].Triggers, []string{"low"}) {
		t.Fatalf("低优先级场景摘要不符合预期：%+v", summaries[1])
	}
}

func openAIToolMessages() []Message {
	return []Message{
		{Role: "system", Text: "system"},
		{Role: roleUser, Text: "Start now", ImageCount: 2},
		{Role: "assistant", ToolCalls: []IncomingToolCall{{ID: "call_a", Name: "tool_a"}}},
		{Role: roleTool, ToolResults: []IncomingToolResult{{ToolCallID: "call_a", Content: "first result"}}},
		{Role: roleTool, ToolResults: []IncomingToolResult{{ToolCallID: "call_b", Content: "second result"}}},
	}
}

func TestResolveOpenAIToolRounds(t *testing.T) {
	engine := mustNewEngine(t, nil, []Scenario{{
		ID:    "multi-round",
		Match: MatchRule{Triggers: []string{"start"}},
		Steps: []TurnPlan{
			{
				Content:     "round0 prompt={{prompt}} model={{model}} protocol={{protocol}} images={{image_count}} count={{tool_result_count}} last={{last_tool_result}} results={{tool_results}}",
				Reasoning:   "think {{prompt}}",
				RepeatText:  "!",
				RepeatCount: 2,
				Usage:       &UsagePlan{InputTokens: 11, OutputTokens: 7, CachedTokens: 2},
			},
			{
				Content:   "round1 last={{last_tool_result}} count={{tool_result_count}}",
				ToolCalls: []ToolCallPlan{{Name: "$first_tool"}},
			},
			{
				Content: "round2 results={{tool_results}}",
				ToolCalls: []ToolCallPlan{
					{Name: "$tool:1"},
					{Name: "$tool:5", Fallback: "fallback_tool", Arguments: json.RawMessage(`{ "extra" : true }`)},
				},
				FinishReason: "length",
			},
		},
	}})
	baseRequest := Request{
		Protocol: ProtocolOpenAI,
		Model:    "mock-model",
		Messages: []Message{
			{Role: "system", Text: "system"},
			{Role: roleUser, Text: "Start now", ImageCount: 2},
		},
		Tools: []ToolDef{{Name: "tool_a"}, {Name: "tool_b"}},
	}

	turn := mustResolve(t, engine, baseRequest)
	wantContent := "round0 prompt=Start now model=mock-model protocol=openai images=2 count=0 last= results=!!"
	if turn.ToolRound != 0 || turn.Content != wantContent {
		t.Fatalf("第 0 轮展开失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
	if turn.Reasoning != "think Start now" {
		t.Fatalf("reasoning 模板展开失败：%q", turn.Reasoning)
	}
	if turn.Usage != (UsagePlan{InputTokens: 11, OutputTokens: 7, CachedTokens: 2}) {
		t.Fatalf("显式 usage 未生效：%+v", turn.Usage)
	}
	if turn.FinishReason != "stop" || len(turn.ToolCalls) != 0 {
		t.Fatalf("第 0 轮 finishReason/toolCalls 不符合预期：%q %+v", turn.FinishReason, turn.ToolCalls)
	}

	firstRound := baseRequest
	firstRound.Messages = openAIToolMessages()
	turn = mustResolve(t, engine, firstRound)
	if turn.ToolRound != 1 || turn.Content != "round1 last=second result count=2" {
		t.Fatalf("第 1 轮推进失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "tool_a" ||
		turn.ToolCalls[0].ID != "call_mock_1_1" || turn.ToolCalls[0].Arguments != "{}" {
		t.Fatalf("$first_tool 展开失败：%+v", turn.ToolCalls)
	}
	if turn.FinishReason != "tool_calls" {
		t.Fatalf("有工具调用时 finishReason 应为 tool_calls，实际 %q", turn.FinishReason)
	}

	secondRound := baseRequest
	secondRound.Messages = append(openAIToolMessages(),
		Message{Role: "assistant", ToolCalls: []IncomingToolCall{{ID: "call_c", Name: "tool_a"}}},
		Message{Role: roleTool, ToolResults: []IncomingToolResult{{ToolCallID: "call_c", Content: "third result"}}},
	)
	turn = mustResolve(t, engine, secondRound)
	wantResults := "[call_a] first result; [call_b] second result; [call_c] third result"
	if turn.ToolRound != 2 || turn.Content != "round2 results="+wantResults {
		t.Fatalf("第 2 轮推进失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
	if len(turn.ToolCalls) != 2 {
		t.Fatalf("第 2 轮工具调用数量 = %d，期望 2", len(turn.ToolCalls))
	}
	if turn.ToolCalls[0].Name != "tool_b" || turn.ToolCalls[0].ID != "call_mock_2_1" {
		t.Fatalf("$tool:1 展开失败：%+v", turn.ToolCalls[0])
	}
	if turn.ToolCalls[1].Name != "fallback_tool" || turn.ToolCalls[1].ID != "call_mock_2_2" ||
		turn.ToolCalls[1].Arguments != `{"extra":true}` {
		t.Fatalf("动态工具兜底或参数压缩失败：%+v", turn.ToolCalls[1])
	}
	if turn.FinishReason != "length" {
		t.Fatalf("显式 finishReason 未生效：%q", turn.FinishReason)
	}

	thirdRound := baseRequest
	thirdRound.Messages = append(secondRound.Messages,
		Message{Role: "assistant", ToolCalls: []IncomingToolCall{{ID: "call_d", Name: "tool_b"}}},
		Message{Role: roleTool, ToolResults: []IncomingToolResult{{ToolCallID: "call_d", Content: "fourth result"}}},
	)
	turn = mustResolve(t, engine, thirdRound)
	if turn.ToolRound != 3 || !strings.Contains(turn.Content, "[call_d] fourth result") {
		t.Fatalf("超出步骤数后应停留在最后一步：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
	if turn.ToolCalls[0].ID != "call_mock_3_1" {
		t.Fatalf("超轮次工具 ID 未按当前轮次生成：%q", turn.ToolCalls[0].ID)
	}
}

func TestResolveAnthropicToolRounds(t *testing.T) {
	engine := mustNewEngine(t, nil, []Scenario{{
		ID:    "anthropic-rounds",
		Match: MatchRule{Triggers: []string{"go"}, Protocols: []string{ProtocolAnthropic}},
		Steps: []TurnPlan{
			{Content: "round0"},
			{Content: "round1 last={{last_tool_result}}", ToolCalls: []ToolCallPlan{{Name: "$tool:0"}}},
			{Content: "round2 count={{tool_result_count}}"},
		},
	}})
	baseMessages := []Message{
		{Role: roleUser, Text: "go"},
		{Role: "assistant", ToolCalls: []IncomingToolCall{{ID: "toolu_1", Name: "tool_a"}}},
	}
	roundZero := Request{
		Protocol: ProtocolAnthropic,
		Model:    "claude-3-5-sonnet",
		Messages: []Message{{Role: roleUser, Text: "go"}},
		Tools:    []ToolDef{{Name: "tool_a"}},
	}
	turn := mustResolve(t, engine, roundZero)
	if turn.ToolRound != 0 || turn.Content != "round0" {
		t.Fatalf("Anthropic 第 0 轮推进失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}

	firstRound := Request{
		Protocol: ProtocolAnthropic,
		Model:    "claude-3-5-sonnet",
		Messages: append(slices.Clone(baseMessages),
			Message{Role: roleUser, ToolResults: []IncomingToolResult{{ToolCallID: "toolu_1", Content: "result one"}}},
		),
		Tools: []ToolDef{{Name: "tool_a"}},
	}
	turn = mustResolve(t, engine, firstRound)
	if turn.ToolRound != 1 || turn.Content != "round1 last=result one" {
		t.Fatalf("Anthropic 第 1 轮推进失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].ID != "toolu_mock_1_1" || turn.ToolCalls[0].Name != "tool_a" {
		t.Fatalf("Anthropic 工具 ID 生成失败：%+v", turn.ToolCalls)
	}
	if turn.Usage.InputTokens <= 0 || turn.Usage.OutputTokens <= 0 {
		t.Fatalf("默认 usage 应为正整数：%+v", turn.Usage)
	}

	secondRound := firstRound
	secondRound.Messages = append(slices.Clone(firstRound.Messages),
		Message{Role: "assistant", ToolCalls: []IncomingToolCall{{ID: "toolu_2", Name: "tool_a"}}},
		Message{Role: roleUser, ToolResults: []IncomingToolResult{
			{ToolCallID: "toolu_2", Content: "result two"},
			{ToolCallID: "toolu_3", Content: "result three", IsError: true},
		}},
	)
	turn = mustResolve(t, engine, secondRound)
	if turn.ToolRound != 2 || turn.Content != "round2 count=3" {
		t.Fatalf("Anthropic 第 2 轮推进失败：toolRound=%d content=%q", turn.ToolRound, turn.Content)
	}
}

func TestResolveDynamicToolFallbackAndErrors(t *testing.T) {
	fallbackEngine := mustNewEngine(t, nil, []Scenario{{
		ID:    "dynamic",
		Match: MatchRule{Fallback: true},
		Reply: &TurnPlan{Content: "ok", ToolCalls: []ToolCallPlan{
			{Name: "$tool:2", Fallback: "fallback_tool"},
			{Name: "$tool:0", ID: "custom_id"},
		}},
	}})
	turn := mustResolve(t, fallbackEngine, Request{
		Protocol: ProtocolOpenAI,
		Model:    "m",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
		Tools:    []ToolDef{{Name: "tool_zero"}},
	})
	if len(turn.ToolCalls) != 2 {
		t.Fatalf("工具调用数量 = %d，期望 2", len(turn.ToolCalls))
	}
	if turn.ToolCalls[0].Name != "fallback_tool" || turn.ToolCalls[1].Name != "tool_zero" {
		t.Fatalf("动态工具兜底/选取失败：%+v", turn.ToolCalls)
	}
	if turn.ToolCalls[1].ID != "custom_id" {
		t.Fatalf("显式工具 ID 未被保留：%q", turn.ToolCalls[1].ID)
	}

	strictEngine := mustNewEngine(t, nil, []Scenario{{
		ID:    "strict",
		Match: MatchRule{Fallback: true},
		Reply: &TurnPlan{Content: "ok", ToolCalls: []ToolCallPlan{{Name: "$tool:3"}}},
	}})
	if _, err := strictEngine.Resolve(Request{
		Protocol: ProtocolOpenAI,
		Model:    "m",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
	}); err == nil {
		t.Fatalf("动态工具无法解析且无兜底时应当报错")
	}

	firstToolEngine := mustNewEngine(t, nil, []Scenario{{
		ID:    "first-tool",
		Match: MatchRule{Fallback: true},
		Reply: &TurnPlan{Content: "ok", ToolCalls: []ToolCallPlan{{Name: "$first_tool"}}},
	}})
	if _, err := firstToolEngine.Resolve(Request{
		Protocol: ProtocolOpenAI,
		Model:    "m",
		Messages: []Message{{Role: roleUser, Text: "hi"}},
	}); err == nil {
		t.Fatalf("$first_tool 在缺少 tools 时应当报错")
	}
}

func TestResolveNoScenarioMatched(t *testing.T) {
	engine := mustNewEngine(t, nil, []Scenario{{
		ID:    "only",
		Match: MatchRule{Triggers: []string{"needle"}},
		Reply: mustReply("matched"),
	}})
	_, err := engine.Resolve(Request{
		Protocol: ProtocolOpenAI,
		Model:    "m",
		Messages: []Message{{Role: roleUser, Text: "haystack"}},
	})
	if !errors.Is(err, ErrNoScenarioMatched) {
		t.Fatalf("期望 ErrNoScenarioMatched，实际 %v", err)
	}
}

func TestSplitRunes(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		chunkSize int
		want      []string
	}{
		{name: "ASCII", text: "abcdef", chunkSize: 4, want: []string{"abcd", "ef"}},
		{name: "中文", text: "龙娘晶晶", chunkSize: 2, want: []string{"龙娘", "晶晶"}},
		{name: "Emoji", text: "😀😃😄", chunkSize: 2, want: []string{"😀😃", "😄"}},
		{name: "混合", text: "a龙😀b", chunkSize: 2, want: []string{"a龙", "😀b"}},
		{name: "默认分片", text: strings.Repeat("x", 13), chunkSize: 0, want: []string{strings.Repeat("x", 12), "x"}},
		{name: "空文本", text: "", chunkSize: 5, want: nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			chunks := SplitRunes(testCase.text, testCase.chunkSize)
			if !slices.Equal(chunks, testCase.want) {
				t.Fatalf("SplitRunes(%q, %d) = %#v，期望 %#v", testCase.text, testCase.chunkSize, chunks, testCase.want)
			}
			if strings.Join(chunks, "") != testCase.text {
				t.Fatalf("切分后拼接结果与原文不一致")
			}
			for _, chunk := range chunks {
				if !utf8.ValidString(chunk) {
					t.Fatalf("切分产生非法 UTF-8：%q", chunk)
				}
			}
		})
	}
}

func TestSleepContext(t *testing.T) {
	started := time.Now()
	if err := SleepContext(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("正常等待失败：%v", err)
	}
	if elapsed := time.Since(started); elapsed < 5*time.Millisecond {
		t.Fatalf("等待时长过短：%v", elapsed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := SleepContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx 取消后应返回 context.Canceled，实际 %v", err)
	}
	if err := SleepContext(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("d<=0 且 ctx 已取消时应返回 context.Canceled，实际 %v", err)
	}
	if err := SleepContext(context.Background(), 0); err != nil {
		t.Fatalf("d<=0 且 ctx 正常时应返回 nil，实际 %v", err)
	}
	if err := SleepContext(context.Background(), -time.Second); err != nil {
		t.Fatalf("负时长且 ctx 正常时应返回 nil，实际 %v", err)
	}
}

func TestRequestObserverRecentAndReset(t *testing.T) {
	observer := NewObserver(2)
	observer.Record(CapturedRequest{Path: "/one"})
	observer.Record(CapturedRequest{Path: "/two"})
	observer.Record(CapturedRequest{Path: "/three"})

	recent := observer.Recent(0)
	if len(recent) != 2 {
		t.Fatalf("容量淘汰后记录数 = %d，期望 2", len(recent))
	}
	if recent[0].Path != "/two" || recent[0].Seq != 2 || recent[1].Path != "/three" || recent[1].Seq != 3 {
		t.Fatalf("环缓冲区顺序或序号不符合预期：%+v", recent)
	}
	if limited := observer.Recent(1); len(limited) != 1 || limited[0].Path != "/three" {
		t.Fatalf("Recent(1) 结果不符合预期：%+v", limited)
	}

	observer.Reset()
	if recent := observer.Recent(0); len(recent) != 0 {
		t.Fatalf("Reset 后仍存在记录：%+v", recent)
	}
	observer.Record(CapturedRequest{Path: "/fresh"})
	fresh := observer.Recent(0)
	if len(fresh) != 1 || fresh[0].Seq != 1 {
		t.Fatalf("Reset 后序号未重置：%+v", fresh)
	}
}

func TestRequestObserverDefaultCapacity(t *testing.T) {
	observer := NewObserver(0)
	for index := 0; index < defaultObserverCapacity+5; index++ {
		observer.Record(CapturedRequest{Path: fmt.Sprintf("/%d", index)})
	}
	if recent := observer.Recent(0); len(recent) != defaultObserverCapacity {
		t.Fatalf("默认容量 = %d，期望 %d", len(recent), defaultObserverCapacity)
	}
}

func TestRequestObserverHeaderRedaction(t *testing.T) {
	observer := NewObserver(1)
	headers := map[string]string{
		"Authorization": "Bearer super-secret",
		"X-Api-Key":     "plain-secret",
		"Content-Type":  "application/json",
	}
	observer.Record(CapturedRequest{Headers: headers})
	entry := observer.Recent(1)[0]
	if entry.Headers["Authorization"] != redactedHeaderValue || entry.Headers["X-Api-Key"] != redactedHeaderValue {
		t.Fatalf("敏感鉴权头未脱敏：%+v", entry.Headers)
	}
	if entry.Headers["Content-Type"] != "application/json" {
		t.Fatalf("非敏感头被误改：%+v", entry.Headers)
	}
	if headers["Authorization"] != "Bearer super-secret" {
		t.Fatalf("观测器不应修改调用方传入的 Headers")
	}
}

func TestRequestObserverConcurrentWrites(t *testing.T) {
	observer := NewObserver(64)
	var waitGroup sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for index := 0; index < 50; index++ {
				observer.Record(CapturedRequest{Path: fmt.Sprintf("/%d/%d", worker, index)})
			}
		}(worker)
	}
	waitGroup.Wait()

	recent := observer.Recent(0)
	if len(recent) != 64 {
		t.Fatalf("并发写入后记录数 = %d，期望 64", len(recent))
	}
	for index := 1; index < len(recent); index++ {
		if recent[index].Seq != recent[index-1].Seq+1 {
			t.Fatalf("并发写入后序号不连续：%d -> %d", recent[index-1].Seq, recent[index].Seq)
		}
	}
}

func TestRequestObserverWaitCancelledExisting(t *testing.T) {
	observer := NewObserver(4)
	observer.Record(CapturedRequest{MatchedScenarioID: "alpha", Cancelled: true, Path: "/cancelled"})
	entry, err := observer.WaitCancelled(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("等待已有取消记录失败：%v", err)
	}
	if entry.Path != "/cancelled" {
		t.Fatalf("返回的取消记录不符合预期：%+v", entry)
	}
}

func TestRequestObserverWaitCancelledWake(t *testing.T) {
	observer := NewObserver(4)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	results := make(chan CapturedRequest, 1)
	failures := make(chan error, 1)
	go func() {
		entry, err := observer.WaitCancelled(ctx, "alpha")
		if err != nil {
			failures <- err
			return
		}
		results <- entry
	}()
	time.Sleep(10 * time.Millisecond)

	observer.Record(CapturedRequest{MatchedScenarioID: "beta", Cancelled: true})
	observer.Record(CapturedRequest{MatchedScenarioID: "alpha"})
	observer.Record(CapturedRequest{MatchedScenarioID: "alpha", Cancelled: true, Path: "/woken"})

	select {
	case entry := <-results:
		if entry.Path != "/woken" || !entry.Cancelled {
			t.Fatalf("事件驱动唤醒返回的取消记录不符合预期：%+v", entry)
		}
	case err := <-failures:
		t.Fatalf("WaitCancelled 返回错误：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("WaitCancelled 未被取消事件唤醒")
	}
}

func TestRequestObserverWaitCancelledContextExit(t *testing.T) {
	observer := NewObserver(1)
	timeoutCtx, cancelTimeout := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelTimeout()
	if _, err := observer.WaitCancelled(timeoutCtx, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时退出应返回 context.DeadlineExceeded，实际 %v", err)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := observer.WaitCancelled(cancelledCtx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消退出应返回 context.Canceled，实际 %v", err)
	}
}
