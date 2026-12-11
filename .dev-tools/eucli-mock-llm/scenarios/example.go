package scenarios

import (
	"encoding/json"
	"fmt"

	"devtools/eucli-mock-llm/engine"
)

// ExampleScenarioFileJSON 返回一份合法、可直接被 eucli-mock-llm 加载的自定义场景 JSON 示例（格式化缩进，UTF-8）。
// 示例包含 1 个自定义模型、1 个单轮触发词流式场景与 1 个两轮可控工具调用场景，
// 供开发者复制为 --scenarios 外挂文件后按需修改。
func ExampleScenarioFileJSON() []byte {
	data, err := json.MarshalIndent(exampleScenarioFile(), "", "  ")
	if err != nil {
		// 示例结构固定且全部字段可序列化，编码失败意味着代码缺陷，直接快速失败。
		panic(fmt.Sprintf("编码自定义场景示例失败：%v", err))
	}
	return append(data, '\n')
}

// exampleScenarioFile 构造示例场景配置。
func exampleScenarioFile() engine.ScenarioFile {
	return engine.ScenarioFile{
		SchemaVersion: engine.SchemaVersion,
		Models: []engine.ModelSpec{
			{
				ID:          "mock-custom-demo",
				DisplayName: "Mock Custom Demo",
				Protocols:   []string{engine.ProtocolOpenAI, engine.ProtocolAnthropic},
			},
		},
		Scenarios: []engine.Scenario{
			{
				ID:          "custom-hello",
				Name:        "自定义问候",
				Description: "单轮触发词流式回显示例。",
				Priority:    50,
				Match: engine.MatchRule{
					Triggers: []string{"@custom:hello"},
					Models:   []string{"mock-custom-demo"},
				},
				Reply: &engine.TurnPlan{
					Content: "你好，这是来自自定义场景模板的流式回复（模型：{{model}}）。",
					Stream: engine.StreamProfile{
						ChunkSize:    10,
						ChunkDelayMs: 5,
					},
				},
			},
			{
				ID:          "custom-tool",
				Name:        "自定义两轮工具调用",
				Description: "第一轮发出工具调用，第二轮汇总工具结果。",
				Priority:    50,
				Match: engine.MatchRule{
					Triggers: []string{"@custom:tool"},
					Models:   []string{"mock-custom-demo"},
				},
				Steps: []engine.TurnPlan{
					{
						Content: "正在调用自定义工具获取数据...",
						ToolCalls: []engine.ToolCallPlan{
							{
								Name:      "$first_tool",
								Fallback:  "custom_lookup",
								Arguments: json.RawMessage(`{"query":"demo"}`),
							},
						},
						Stream: engine.StreamProfile{
							ChunkSize:        10,
							ChunkDelayMs:     5,
							ToolArgChunkSize: 8,
						},
					},
					{
						Content: "自定义工具调用完成，共收到 {{tool_result_count}} 条结果：{{tool_results}}",
					},
				},
			},
		},
	}
}
