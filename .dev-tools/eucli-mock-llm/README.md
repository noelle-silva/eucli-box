# eucli-mock-llm：双协议剧本化仿真模型上游

`eucli-mock-llm` 是常驻本地的仿真模型上游：同一进程同时提供 **OpenAI 兼容 Chat Completions** 与 **Anthropic Messages** 两套协议。内置 5 个仿真模型与 18 套标准剧本，在用户消息中输入触发词即可精准控制非流式/流式节奏、推理块、多模态、单/并行/多轮工具调用与各类故障演练。

它有两类长期用途：

1. **日常客户端联调与流式性能压测**：`eucli-studio`、`eucli-box`、外部 Agent 客户端直接接入，随时切换剧本复现边界场景。
2. **`verify-api-relay` 真机验收复用**：`engine`、`scenarios`、`server` 三个包可直接嵌入 Go 验收代码；`serve` 子命令也可作为独立进程，让真实 `eucli-box.exe` 实例指向它完成全链路中转验收。

本目录只负责独立进程与文档；协议实现分别位于 `engine/`、`scenarios/`、`server/`。

## 快速开始

所有命令在仓库根目录执行。`go -C .dev-tools` 会把工作目录切到 `.dev-tools`，因此 **工具内的相对路径都以 `.dev-tools` 为基准**；建议把自定义场景放在被 Git 忽略的 `.dev-workspace/mock-llm-scenarios/`（即 `.dev-tools/.dev-workspace/mock-llm-scenarios/`）。

```powershell
# 1. 查看内置模型与 18 套场景
go -C .dev-tools run ./eucli-mock-llm list
go -C .dev-tools run ./eucli-mock-llm list --json

# 2. 生成一份可直接加载的自定义场景模板
go -C .dev-tools run ./eucli-mock-llm init-example --out .dev-workspace/mock-llm-scenarios/custom.json

# 3. 静态校验自定义场景（目录按词典序加载全部 .json）
go -C .dev-tools run ./eucli-mock-llm validate --scenarios-dir .dev-workspace/mock-llm-scenarios

# 4. 启动服务（默认 127.0.0.1:18080），加载内置场景与自定义目录
go -C .dev-tools run ./eucli-mock-llm serve --scenarios-dir .dev-workspace/mock-llm-scenarios

# 5. 运行中新增/修改场景文件后触发热重载（原子替换，失败保留旧配置）
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18080/_mock/reload

# 6. 自动分配空闲端口并输出一行就绪 JSON（脚本与验收集成推荐）
go -C .dev-tools run ./eucli-mock-llm serve --addr 127.0.0.1:0 --json
```

`serve --json` 就绪输出示例（单行）：

```json
{"ok":true,"addr":"127.0.0.1:18080","baseUrl":"http://127.0.0.1:18080","openaiBaseUrl":"http://127.0.0.1:18080/openai/v1","anthropicBaseUrl":"http://127.0.0.1:18080/anthropic/v1","models":5,"scenarios":18}
```

## 子命令

### `serve`：启动双协议仿真上游

```text
go -C .dev-tools run ./eucli-mock-llm serve [参数]
```

| 参数 | 说明 |
| --- | --- |
| `--addr <host:port>` | 监听地址，默认 `127.0.0.1:18080`；支持 `127.0.0.1:0` / `:0` 自动分配空闲端口 |
| `--scenarios <path>` | 外挂自定义场景 JSON 文件，可重复传入多次 |
| `--scenarios-dir <dir>` | 外挂自定义场景目录，按词典序加载目录下全部 `.json` |
| `--no-builtin` | 不加载内置模型与 18 套场景，必须配合至少一个 `--scenarios` 或 `--scenarios-dir` |
| `--api-key <key>` | 通用鉴权 Key；未配置时所有请求直接放行 |
| `--openai-key <key>` | OpenAI 协议专用 Key，优先于通用 Key |
| `--anthropic-key <key>` | Anthropic 协议专用 Key，优先于通用 Key |
| `--json` | 就绪后向 stdout 输出一行结构化 JSON，不再输出中文摘要 |

- 默认输出简洁中文启动摘要（两个 BaseURL、模型/场景数量、`/_mock/scenarios` 查看地址与 `POST /_mock/reload` 提示）。
- 收到 `Ctrl+C`、`SIGINT` 或 `SIGTERM` 后优雅关机，最长等待在途请求 5 秒。
- `POST /_mock/reload` 会重新读取 `--scenarios` 与 `--scenarios-dir`，原子替换当前生效的模型与场景；重载失败时返回 400 并保留旧配置。

### `list`：列出当前生效的模型与场景

```text
go -C .dev-tools run ./eucli-mock-llm list [--scenarios ...] [--scenarios-dir ...] [--no-builtin] [--json]
```

- 文本模式展示模型的 ID/名称/协议，以及场景的 ID/优先级/触发词或模型条件/步数/简介。
- `--json` 输出 `{"ok":true,"models":[...],"scenarios":[...]}`，字段与场景配置中的 `models`、`scenarios` 对应。

### `validate`：静态校验场景配置

```text
go -C .dev-tools run ./eucli-mock-llm validate [--scenarios ...] [--scenarios-dir ...] [--no-builtin] [--json]
```

- 未传 `--scenarios` / `--scenarios-dir` 且未禁用内置时，校验内置剧本库。
- 否则加载并合并内置与自定义配置后整体校验：未知字段、多余内容、非法结构、重复场景 ID 一律拒绝。
- 通过返回 0；失败输出明确原因并返回非零码。`--json` 失败时输出 `{"ok":false,"error":"..."}`。

### `init-example`：生成自定义场景模板

```text
go -C .dev-tools run ./eucli-mock-llm init-example [--out <file>] [--force]
```

- 未传 `--out` 时把模板 JSON 输出到 stdout。
- 传入 `--out` 时写入目标文件（必要时创建父目录）；文件已存在且未加 `--force` 时拒绝覆盖。

## 接入 eucli-box / eucli-studio

服务同时暴露协议专用路径与根路径别名，按客户端的协议类型选择填写。

### OpenAI 兼容接入

| 配置项 | 填写值 |
| --- | --- |
| 协议类型 | OpenAI 兼容 / Chat Completions |
| Base URL | `http://127.0.0.1:18080/openai/v1` |
| API Key | 启动时 `--openai-key` 或 `--api-key` 的值；两者都未配置时填任意非空占位串 |
| 模型 | `mock-gpt`、`mock-gpt-reasoning`、`mock-fail-primary`，或自定义场景声明的模型 ID |

客户端会在 Base URL 后拼接 `/chat/completions`；若客户端只接受站点根地址，也可使用根路径别名 `http://127.0.0.1:18080/v1`。鉴权使用 `Authorization: Bearer <key>`。

### Anthropic Messages 接入

| 配置项 | 填写值 |
| --- | --- |
| 协议类型 | Anthropic / Messages |
| Base URL | `http://127.0.0.1:18080/anthropic/v1` |
| API Key | 启动时 `--anthropic-key` 或 `--api-key` 的值；两者都未配置时填任意非空占位串 |
| 模型 | `mock-claude`、`mock-claude-thinking`、`mock-fail-primary`，或自定义模型 ID |

鉴权接受 `x-api-key: <key>` 或 `Authorization: Bearer <key>`；根路径别名 `http://127.0.0.1:18080/v1/messages` 同样可用。

### 两条典型链路

- **eucli-studio 直连**：在 studio 的供应商/模型配置中按上表填写 Base URL、API Key 与模型，然后在聊天输入中加入触发词（如 `@mock:basic`）。
- **经 eucli-box 中转**：在 eucli-box 的上游供应商配置中把上表填为上游地址与密钥，studio 仍指向 eucli-box 暴露的 Base URL。这样即可验证真实中转链路上的鉴权、流式透传与错误透传。

## 内置模型

| 模型 ID | 协议 | 说明 |
| --- | --- | --- |
| `mock-gpt` | OpenAI | 通用对话模型 |
| `mock-gpt-reasoning` | OpenAI | 推理模型（返回 `reasoning_content`） |
| `mock-claude` | Anthropic | 通用对话模型 |
| `mock-claude-thinking` | Anthropic | 思考模型（返回 thinking 块） |
| `mock-fail-primary` | OpenAI + Anthropic | 固定返回 503 的故障模型，用于模型组故障切换演练 |

## 内置触发词速查表

触发词按大小写不敏感的子串匹配，默认只看最近一条真实用户消息；任一触发词命中即可。

| 触发词 / 条件 | 场景 ID | 行为 |
| --- | --- | --- |
| `@mock:basic` | `basic` | 基础单轮回显（含模型与协议），日常冒烟 |
| `@mock:stream-fast` | `stream-fast` | 6 字符/片、2ms/片，约 1000+ 字符高频平滑流 |
| `@mock:stream-burst` | `stream-burst` | 4 字符/片、零延迟，6000+ 字符极限吞吐压测 |
| `@mock:stream-slow` | `stream-slow` | 首包延迟 120ms、4 字符/40ms，观察打字机效果 |
| `@mock:reasoning` | `reasoning` | 先输出可见推理块与签名，再输出正文 |
| `@mock:redacted-thinking` | `redacted-thinking` | 返回加密思考块、可见推理块与签名 |
| `@mock:rich-markdown` | `rich-markdown` | 标题、表格、代码块、数学公式与 Mermaid 流程图 |
| `@mock:multimodal` | `multimodal` | 回显请求携带的图片数量 |
| `@mock:tool-single` | `tool-single` | 第一轮发出单个工具调用，第二轮回显工具结果 |
| `@mock:tool-parallel` | `tool-parallel` | 单轮发出两个并行工具调用，下一轮汇总 |
| `@mock:tool-chain` | `tool-chain` | 连续两轮串行工具调用后汇总全部结果 |
| `@mock:error-429` | `error-429` | 首包提交前返回 429 限流错误 |
| `@mock:error-500` | `error-500` | 首包提交前返回 500 内部错误 |
| `@mock:stream-error-mid` | `stream-error-mid` | 先发 3 片正常内容，再发流内错误事件并结束 |
| `@mock:stream-drop-mid` | `stream-drop-mid` | 先发 2 片内容后异常断流，不发送结束标记 |
| `@mock:stream-hang` | `stream-hang` | 先发 2 片内容后挂起，等待客户端取消 |
| 模型条件 `mock-fail-primary` | `model-fail-primary` | 固定返回 503 服务不可用 |

未命中任何触发词时命中兜底的 `default-echo`，回显协议、模型、图片数与用户输入。

## 积累与扩展自定义场景

### 组织方式

- `--scenarios <path>`：挂载单个文件，可重复传入多个文件。
- `--scenarios-dir <dir>`：挂载整个目录，按文件名词典序加载全部 `.json`（忽略子目录与非 `.json`）。
- 自定义场景与内置场景按 ID 覆盖：后加载的同 ID 定义替换先前的定义；有效优先级越高越先匹配，同优先级时外挂规则优先于内置规则。
- 新增或修改文件后无需重启，调用 `POST /_mock/reload` 即可生效；重载时会重新执行完整校验。

### 文件结构

`init-example` 生成的模板包含一个自定义模型、一个单轮流式场景与一个两轮工具调用场景。最小结构如下：

```json
{
  "schemaVersion": 1,
  "models": [
    { "id": "mock-custom-demo", "displayName": "Mock Custom Demo", "protocols": ["openai", "anthropic"] }
  ],
  "scenarios": [
    {
      "id": "custom-hello",
      "name": "自定义问候",
      "description": "单轮触发词流式回显示例。",
      "priority": 50,
      "match": { "triggers": ["@custom:hello"], "models": ["mock-custom-demo"] },
      "reply": {
        "content": "你好，这是来自自定义场景模板的流式回复（模型：{{model}}）。",
        "stream": { "chunkSize": 10, "chunkDelayMs": 5 }
      }
    }
  ]
}
```

顶层字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `schemaVersion` | 是 | 当前固定为 `1` |
| `models` | 否 | 可供请求的模型列表；同 ID 覆盖 |
| `scenarios` | 是 | 场景列表；文件内 ID 不得重复 |

`models[]` 字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | 是 | 模型 ID |
| `displayName` | 否 | 展示名称 |
| `protocols` | 否 | `openai` / `anthropic`；留空表示两种协议都支持 |

`scenarios[]` 字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | 是 | 场景唯一 ID |
| `name` | 是 | 场景名称 |
| `description` | 否 | 简介，出现在 `list` 与 `/_mock/scenarios` |
| `priority` | 否 | 数值越大越先匹配；同优先级外挂优先、先加载先匹配 |
| `match` | 是 | 匹配规则 |
| `reply` | 二选一 | 单轮回复简写 |
| `steps` | 二选一 | 多轮剧本，按工具回合推进 |

`match` 字段：

| 字段 | 说明 |
| --- | --- |
| `triggers` | 大小写不敏感子串列表，任一命中即匹配 |
| `regex` | 可选 Go 正则表达式 |
| `scope` | `last_user`（默认，只看最近一条用户消息）或 `any_user`（历史任意用户消息） |
| `models` | 模型 ID 列表；支持以 `*` 结尾的前缀匹配 |
| `protocols` | `openai` / `anthropic`；留空表示全部 |
| `hasTools` | 布尔值；要求请求是否声明了 tools |
| `fallback` | `true` 表示兜底规则，不要求触发词 |

非 `fallback` 场景必须至少声明一个过滤条件（触发词、正则、模型、协议或 `hasTools`）。

### 多轮工具调用与动态工具名

`steps` 是按“工具回合”推进的数组：第一轮返回工具调用，客户端执行后把结果回传，引擎按工具结果轮数选择下一步；超出步数时重复最后一步。

```json
{
  "steps": [
    {
      "content": "正在查询...",
      "toolCalls": [
        { "name": "$first_tool", "fallback": "custom_lookup", "arguments": { "query": "demo" } }
      ],
      "stream": { "chunkSize": 10, "chunkDelayMs": 5, "toolArgChunkSize": 8 }
    },
    {
      "content": "工具完成，共 {{tool_result_count}} 条结果：{{tool_results}}"
    }
  ]
}
```

- `$first_tool`：选择请求声明的第一个工具；请求未声明工具时使用 `fallback`。
- `$tool:<N>`：选择第 N 个工具（从 0 开始）；越界时使用 `fallback`。
- `arguments` 必须是 JSON 对象；省略时输出 `{}`。工具调用 ID 省略时按协议与回合自动生成。
- 可在 `content`、`reasoning` 中使用模板变量：`{{prompt}}`、`{{model}}`、`{{protocol}}`、`{{image_count}}`、`{{tool_result_count}}`、`{{last_tool_result}}`、`{{tool_results}}`。

### 流式节奏参数

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `initialDelayMs` | `0` | 首包前延迟毫秒 |
| `chunkSize` | `12` | 正文字符分片大小（按 UTF-8 字符切分） |
| `chunkDelayMs` | `0` | 相邻分片之间的延迟毫秒 |
| `toolArgChunkSize` | `16` | 工具参数 JSON 的分片大小 |
| `hangAfterChunks` | `0` | 大于 0 时输出指定数量正文分片后挂起，等待客户端取消 |

其他单轮字段：`content`、`repeatText` + `repeatCount`（重复正文，适合压测）、`reasoning`、`reasoningSignature`、`redactedThinking`、`finishReason`、`usage`（`inputTokens` / `outputTokens` / `cachedTokens`）。

### 故障注入

`fault.mode` 支持：

| 模式 | 行为 |
| --- | --- |
| `http_error` | 首包提交前返回协议原生 HTTP 错误（`statusCode` 默认 500） |
| `mid_stream_error` | 发送 `afterChunks`（默认 2）片正文后发送流内错误事件并结束 |
| `mid_stream_drop` | 发送 `afterChunks` 片正文后直接异常断开连接，无结束标记 |
| `hang_before_headers` | 发送响应头前阻塞，直到客户端取消或超时 |

`errorType`、`errorMessage` 可自定义；未填写时按状态码推导。

## 运维观测端点

| 端点 | 说明 |
| --- | --- |
| `GET /health` | 健康状态与当前模型/场景数量 |
| `GET /_mock/scenarios` | 当前生效场景的元数据列表 |
| `GET /_mock/requests?limit=N` | 最近请求观测记录（敏感鉴权头已脱敏） |
| `DELETE /_mock/requests` | 清空请求观测记录 |
| `POST /_mock/reload` | 重新读取外挂场景并原子替换；失败返回 400 且保留旧配置 |

## 与 verify-api-relay 的关系

`verify-api-relay` 会拉起真实 `eucli-box.exe` 实例，并把它的上游供应商指向本工具，从而验证真实进程上的中转、鉴权、流式与错误透传。日常手工复现同一链路时，按上文“经 eucli-box 中转”的方式填写即可。验收命令：

```powershell
go -C .dev-tools run ./general-verification-tools/verify-api-relay -root ..
```
