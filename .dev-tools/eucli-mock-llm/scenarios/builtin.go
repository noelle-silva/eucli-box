// Package scenarios 提供 eucli-mock-llm 的内置仿真模型清单、18 套标准剧本
// 以及可供开发者随时扩展参考的自定义场景模板。
package scenarios

import (
	"encoding/json"
	"strings"

	"devtools/eucli-mock-llm/engine"
)

// builtinScenarioCount 是 Builtin 返回的标准剧本数量。
const builtinScenarioCount = 18

// markdownCodeFence 是 Markdown 围栏代码块的定界符；
// 独立成常量以便在 Go 字符串中安全拼装代码块内容。
const markdownCodeFence = "```"

// streamFastRepeatText 是高频平滑流式场景的重复正文（约 42 字）。
const streamFastRepeatText = "- 流式数据段落：用于检验客户端高频 SSE 渲染帧率、增量排版与自动滚动平滑度。\n"

// streamBurstRepeatText 是极限吞吐压测场景的重复正文（约 165 字，含代码块与 Markdown 列表）。
const streamBurstRepeatText = "- **吞吐条目**：高频分片用于压测客户端渲染与背压处理。\n" +
	"- 列表项：服务端零延迟逐片推送，客户端需保持稳定消费。\n" +
	markdownCodeFence + "json\n" +
	"{\"chunk\":true,\"delayMs\":0}\n" +
	markdownCodeFence + "\n" +
	"- 验收关注：分片顺序、UTF-8 完整性、结束标记与吞吐统计。\n" +
	"- 稳定 1500+ 分片：请观察 CPU 占用与内存回收曲线。\n"

// DefaultModels 返回内置仿真模型清单。
func DefaultModels() []engine.ModelSpec {
	return []engine.ModelSpec{
		{
			ID:          "mock-gpt",
			DisplayName: "Mock GPT",
			Protocols:   []string{engine.ProtocolOpenAI},
		},
		{
			ID:          "mock-gpt-reasoning",
			DisplayName: "Mock GPT Reasoning",
			Protocols:   []string{engine.ProtocolOpenAI},
		},
		{
			ID:          "mock-claude",
			DisplayName: "Mock Claude",
			Protocols:   []string{engine.ProtocolAnthropic},
		},
		{
			ID:          "mock-claude-thinking",
			DisplayName: "Mock Claude Thinking",
			Protocols:   []string{engine.ProtocolAnthropic},
		},
		{
			ID:          "mock-fail-primary",
			DisplayName: "Mock Fail Primary (503)",
			Protocols:   []string{engine.ProtocolOpenAI, engine.ProtocolAnthropic},
		},
	}
}

// Builtin 返回全部内置场景剧本。
// 每次调用都构造独立的模型与场景副本，调用方修改返回值不会影响后续调用。
func Builtin() []engine.Scenario {
	scenarios := make([]engine.Scenario, 0, builtinScenarioCount)
	scenarios = append(scenarios, faultScenarios()...)
	scenarios = append(scenarios, toolScenarios()...)
	scenarios = append(scenarios, reasoningScenarios()...)
	scenarios = append(scenarios, streamingScenarios()...)
	scenarios = append(scenarios, defaultEchoScenario()...)
	return scenarios
}

// DefaultFile 返回包含 DefaultModels 与 Builtin 的完整场景配置文件。
func DefaultFile() engine.ScenarioFile {
	return engine.ScenarioFile{
		SchemaVersion: engine.SchemaVersion,
		Models:        DefaultModels(),
		Scenarios:     Builtin(),
	}
}

// faultScenarios 返回故障演练类剧本：模型级故障、HTTP 错误、流内错误、断流与挂起。
func faultScenarios() []engine.Scenario {
	return []engine.Scenario{
		{
			ID:          "model-fail-primary",
			Name:        "主模型故障（503）",
			Description: "固定命中 mock-fail-primary 模型并返回 503 服务不可用，用于验证模型组故障兜底切换。",
			Priority:    200,
			Match: engine.MatchRule{
				Models: []string{"mock-fail-primary"},
			},
			Reply: &engine.TurnPlan{
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultHTTPError,
					StatusCode:   503,
					ErrorType:    "service_unavailable",
					ErrorMessage: "mock primary upstream temporarily unavailable",
				},
			},
		},
		{
			ID:          "error-429",
			Name:        "上游限流错误（429）",
			Description: "在首包提交前返回 429 限流错误，用于验证客户端限流重试策略。",
			Priority:    120,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:error-429"},
			},
			Reply: &engine.TurnPlan{
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultHTTPError,
					StatusCode:   429,
					ErrorType:    "rate_limit_error",
					ErrorMessage: "mock upstream rate limit exceeded",
				},
			},
		},
		{
			ID:          "error-500",
			Name:        "上游内部错误（500）",
			Description: "在首包提交前返回 500 内部错误，用于验证客户端错误透传与提示。",
			Priority:    120,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:error-500"},
			},
			Reply: &engine.TurnPlan{
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultHTTPError,
					StatusCode:   500,
					ErrorType:    "api_error",
					ErrorMessage: "mock upstream internal server error",
				},
			},
		},
		{
			ID:          "stream-error-mid",
			Name:        "流内错误注入",
			Description: "先推送若干正常分片，再在流中返回错误事件并结束，用于验证流内错误处理。",
			Priority:    120,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-error-mid"},
			},
			Reply: &engine.TurnPlan{
				Content: "流式错误演练开始：服务端将先推送若干正常分片，随后在流中返回错误事件并立即结束响应，用于验证客户端的流内错误提示、重试策略与部分内容已渲染状态下的回滚展示。",
				Stream: engine.StreamProfile{
					ChunkSize:    8,
					ChunkDelayMs: 5,
				},
				Fault: &engine.FaultPlan{
					Mode:         engine.FaultMidStreamError,
					AfterChunks:  3,
					StatusCode:   500,
					ErrorType:    "api_error",
					ErrorMessage: "mock mid-stream failure",
				},
			},
		},
		{
			ID:          "stream-drop-mid",
			Name:        "流式异常断流",
			Description: "推送若干分片后直接异常中止连接且不发送结束标记，用于验证截断流检测。",
			Priority:    120,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-drop-mid"},
			},
			Reply: &engine.TurnPlan{
				Content: "流式断流演练开始：服务端将推送若干分片后直接异常中断连接，不发送结束标记与完成事件，用于验证客户端对截断流的超时检测、异常提示与重试恢复能力。",
				Stream: engine.StreamProfile{
					ChunkSize:    8,
					ChunkDelayMs: 5,
				},
				Fault: &engine.FaultPlan{
					Mode:        engine.FaultMidStreamDrop,
					AfterChunks: 2,
				},
			},
		},
		{
			ID:          "stream-hang",
			Name:        "流式挂起等待取消",
			Description: "输出两片正文后阻塞等待 ctx.Done()，专门用于验证中途停用中转密钥与客户端取消。",
			Priority:    120,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-hang"},
			},
			Reply: &engine.TurnPlan{
				Content: "流式挂起测试开始：已推送首段内容，等待外部取消信号...",
				Stream: engine.StreamProfile{
					ChunkSize:       8,
					ChunkDelayMs:    5,
					HangAfterChunks: 2,
				},
			},
		},
	}
}

// toolScenarios 返回工具调用类剧本：单工具、并行工具与多轮串行工具。
func toolScenarios() []engine.Scenario {
	return []engine.Scenario{
		{
			ID:          "tool-chain",
			Name:        "多轮串行工具调用",
			Description: "连续两轮发出工具调用后汇总全部工具结果，用于验证多轮工具调用状态机。",
			Priority:    110,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:tool-chain"},
			},
			Steps: []engine.TurnPlan{
				{
					Content: "正在执行第一步工具检查...",
					ToolCalls: []engine.ToolCallPlan{
						{
							Name:      "$first_tool",
							Fallback:  "mock_step_tool",
							Arguments: json.RawMessage(`{"stage":1,"action":"inspect"}`),
						},
					},
					Stream: toolStreamProfile(),
				},
				{
					Content: "第一步完成，继续第二步工具调用...",
					ToolCalls: []engine.ToolCallPlan{
						{
							Name:      "$first_tool",
							Fallback:  "mock_step_tool",
							Arguments: json.RawMessage(`{"stage":2,"action":"summarize"}`),
						},
					},
					Stream: toolStreamProfile(),
				},
				{
					Content: "多轮工具调用全部完成（共 {{tool_result_count}} 条结果）：{{tool_results}}",
				},
			},
		},
		{
			ID:          "tool-parallel",
			Name:        "并行工具调用",
			Description: "单轮同时发出两个并行工具调用并汇总结果，用于验证并行工具调用解析。",
			Priority:    110,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:tool-parallel"},
			},
			Steps: []engine.TurnPlan{
				{
					ToolCalls: []engine.ToolCallPlan{
						{
							Name:      "$tool:0",
							Fallback:  "mock_weather",
							Arguments: json.RawMessage(`{"city":"Shanghai"}`),
						},
						{
							Name:      "$tool:1",
							Fallback:  "mock_clock",
							Arguments: json.RawMessage(`{"timezone":"Asia/Shanghai"}`),
						},
					},
					Stream: toolStreamProfile(),
				},
				{
					Content: "并行工具调用结果汇总（{{tool_result_count}} 项）：{{tool_results}}",
				},
			},
		},
		{
			ID:          "tool-single",
			Name:        "单工具调用",
			Description: "单轮发出一个工具调用并在下一轮回显最后一条工具结果，用于验证单工具调用。",
			Priority:    110,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:tool-single"},
			},
			Steps: []engine.TurnPlan{
				{
					ToolCalls: []engine.ToolCallPlan{
						{
							Name:      "$first_tool",
							Fallback:  "mock_lookup",
							Arguments: json.RawMessage(`{"query":"status"}`),
						},
					},
					Stream: toolStreamProfile(),
				},
				{
					Content: "工具执行结果已收到：{{last_tool_result}}",
				},
			},
		},
	}
}

// reasoningScenarios 返回推理与富内容类剧本：推理块、加密思考块、多模态与 Markdown。
func reasoningScenarios() []engine.Scenario {
	return []engine.Scenario{
		{
			ID:          "redacted-thinking",
			Name:        "加密思考块与可见推理",
			Description: "同时返回加密思考块、可见推理块与其签名，用于验证 Anthropic 思考块渲染。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:redacted-thinking"},
			},
			Reply: &engine.TurnPlan{
				RedactedThinking:   "mock-redacted-opaque-blob-v1",
				Reasoning:          "补充可见推理步骤：结合脱敏思考块得出结论。",
				ReasoningSignature: "sig_mock_redacted_1",
				Content:            "已返回包含加密思考块与可见思考块的完整回答（模型：{{model}}）。",
				Stream: engine.StreamProfile{
					ChunkSize:    10,
					ChunkDelayMs: 5,
				},
			},
		},
		{
			ID:          "reasoning",
			Name:        "可见推理过程",
			Description: "返回包含多步推理过程的可见思考块与其签名，用于验证推理流式渲染。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:reasoning"},
			},
			Reply: &engine.TurnPlan{
				Reasoning:          "第一步：分析请求目标与上下文。\n第二步：确认模型 {{model}} 与协议 {{protocol}}。\n第三步：组织简洁清晰的最终答复。",
				ReasoningSignature: "sig_mock_reasoning_1",
				Content:            "这是带有完整推理过程的仿真答复（模型：{{model}}，协议：{{protocol}}）。",
				Stream: engine.StreamProfile{
					ChunkSize:    8,
					ChunkDelayMs: 5,
				},
			},
		},
		{
			ID:          "multimodal",
			Name:        "多模态图片计数",
			Description: "回显本次请求携带的图片数量，用于验证多模态内容解析与计数。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:multimodal"},
			},
			Reply: &engine.TurnPlan{
				Content: "多模态校验通过：本次请求共携带 {{image_count}} 张图片，模型={{model}}，协议={{protocol}}。",
				Stream: engine.StreamProfile{
					ChunkSize:    10,
					ChunkDelayMs: 5,
				},
			},
		},
		{
			ID:          "rich-markdown",
			Name:        "富 Markdown 渲染",
			Description: "返回包含标题、表格、代码块、数学公式与 Mermaid 流程图的 Markdown 文档。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:rich-markdown"},
			},
			Reply: &engine.TurnPlan{
				Content: richMarkdownContent(),
				Stream: engine.StreamProfile{
					ChunkSize:    12,
					ChunkDelayMs: 5,
				},
			},
		},
	}
}

// streamingScenarios 返回流式性能与基础回显类剧本。
func streamingScenarios() []engine.Scenario {
	return []engine.Scenario{
		{
			ID:          "stream-fast",
			Name:        "高频平滑流式",
			Description: "以 6 字符分片、2ms 间隔输出约 1000+ 字符，用于检验高频 SSE 渲染与自动滚动。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-fast"},
			},
			Reply: &engine.TurnPlan{
				Content:     "# 高频流式性能测试\n\n",
				RepeatText:  streamFastRepeatText,
				RepeatCount: 25,
				Stream: engine.StreamProfile{
					ChunkSize:    6,
					ChunkDelayMs: 2,
				},
			},
		},
		{
			ID:          "stream-burst",
			Name:        "极限吞吐突发流式",
			Description: "以 4 字符分片、零延迟输出 6000+ 字符，用于极限流式吞吐压测。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-burst"},
			},
			Reply: &engine.TurnPlan{
				Content:     "# 极限流式吞吐压测\n\n",
				RepeatText:  streamBurstRepeatText,
				RepeatCount: 40,
				Stream: engine.StreamProfile{
					ChunkSize:    4,
					ChunkDelayMs: 0,
				},
			},
		},
		{
			ID:          "stream-slow",
			Name:        "慢速首字与逐字流式",
			Description: "首包延迟 120ms、每 4 字符间隔 40ms，用于观察首字等待与打字机效果。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:stream-slow"},
			},
			Reply: &engine.TurnPlan{
				Content: "这是一段刻意放慢节奏的流式回复，用于观察首字等待态、打字机效果以及客户端手动停止按钮的响应体验。",
				Stream: engine.StreamProfile{
					InitialDelayMs: 120,
					ChunkSize:      4,
					ChunkDelayMs:   40,
				},
			},
		},
		{
			ID:          "basic",
			Name:        "基础回显",
			Description: "最基础的单轮文本回复，用于日常联调与冒烟测试。",
			Priority:    100,
			Match: engine.MatchRule{
				Triggers: []string{"@mock:basic"},
			},
			Reply: &engine.TurnPlan{
				Content: "基础仿真响应正常（模型={{model}}，协议={{protocol}}）。",
				Stream: engine.StreamProfile{
					ChunkSize:    12,
					ChunkDelayMs: 2,
				},
			},
		},
	}
}

// defaultEchoScenario 返回默认兜底回显剧本。
func defaultEchoScenario() []engine.Scenario {
	return []engine.Scenario{
		{
			ID:          "default-echo",
			Name:        "默认兜底回显",
			Description: "未命中任何触发词或模型条件时回显请求上下文，便于日常联调观察。",
			Priority:    -100,
			Match: engine.MatchRule{
				Fallback: true,
			},
			Reply: &engine.TurnPlan{
				Content: "【仿真上游回显】协议={{protocol}}，模型={{model}}，图片数={{image_count}}，收到输入：{{prompt}}",
				Stream: engine.StreamProfile{
					ChunkSize:    16,
					ChunkDelayMs: 2,
				},
			},
		},
	}
}

// toolStreamProfile 返回工具调用剧本统一使用的流式节奏。
func toolStreamProfile() engine.StreamProfile {
	return engine.StreamProfile{
		ChunkSize:        8,
		ChunkDelayMs:     5,
		ToolArgChunkSize: 10,
	}
}

// richMarkdownContent 返回覆盖常见 GFM 渲染能力的 Markdown 文档。
func richMarkdownContent() string {
	return strings.Join([]string{
		"## 仿真 Markdown 渲染验收集",
		"",
		"### 文本与列表",
		"",
		"这是一段包含 **粗体**、*斜体*、`行内代码` 与 [链接](https://example.com) 的说明文本。",
		"",
		"- 无序列表项：验证流式增量排版",
		"- 二级列表项：验证自动滚动",
		"",
		"1. 有序步骤：命中 `@mock:rich-markdown`",
		"2. 有序步骤：观察分片渲染",
		"",
		"### GFM 表格",
		"",
		"| 场景 | 协议 | 流式 | 说明 |",
		"| --- | --- | --- | --- |",
		"| `basic` | openai | 否 | 基础文本 |",
		"| `stream-fast` | openai | 是 | 高频分片 |",
		"| `tool-chain` | anthropic | 是 | 多轮工具 |",
		"",
		"### Go 代码块",
		"",
		markdownCodeFence + "go",
		"func MockReply(model string) string {",
		"\treturn \"mock: \" + model",
		"}",
		markdownCodeFence,
		"",
		"### JSON 代码块",
		"",
		markdownCodeFence + "json",
		"{",
		"  \"model\": \"mock-gpt\",",
		"  \"stream\": true,",
		"  \"messages\": [{\"role\": \"user\", \"content\": \"@mock:rich-markdown\"}]",
		"}",
		markdownCodeFence,
		"",
		"### 数学公式",
		"",
		"行内公式：$E = mc^2$，以及 $a^2 + b^2 = c^2$。",
		"",
		"块级公式：",
		"",
		"$$",
		"\\int_{0}^{1} x^2 \\, dx = \\frac{1}{3}",
		"$$",
		"",
		"### Mermaid 流程图",
		"",
		markdownCodeFence + "mermaid",
		"flowchart LR",
		"    A[客户端请求] --> B{命中场景?}",
		"    B -- 是 --> C[展开剧本分片]",
		"    B -- 否 --> D[默认兜底回显]",
		"    C --> E[SSE 流式返回]",
		"    D --> E",
		markdownCodeFence,
	}, "\n")
}
