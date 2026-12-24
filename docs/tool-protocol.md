> 归属：[文档总索引](README.md)

# eucli-box AI 工具协议规范

本文档是 `eucli-box` 宿主与独立 AI 工具之间的统一协议唯一事实源。所有工具描述、生命周期动作、运行时通道、同构能力模型、独立权限中间层与商店索引声明均归口于本协议。

---

## 一、总览与边界

- **宿主自治边界**：`eucli-box` 是协议裁决与运行事实的唯一来源，不感知任何外部客户端（如桌面视窗）的存在。
- **工具自治边界**：每个 AI 工具为独立可执行进程，拥有独立数据目录、配置区（`config/`）与独立数据版本迁移；宿主只托管工具外部开关与配置，不触碰工具私有业务数据。

---

## 二、协议五层结构

### 1. 描述层（工具清单 `tool.json` / `definition.json`）

- 身份与兼容：`id`、`name`、`description`、`version`、`eucliBoxCompatibility`、`type`（`local`/`network`）、`defaultInvocationMode`（`sync`/`async`）。
- 交互契约：`inputSchema`（参数结构；`format: "filepath"` 参数由工作区路径围栏识别）、`userConfigSchema`、`defaultConfig`、`promptDescription`。
- 能力声明：`capabilities` 仅允许声明宿主标准能力目录中的 `(id, access)` 组合，每项必须提供展示名 `name`，不得重复，且禁止自行声明宿主派生字段（`grantRequired`、`domain`、`delivery`）。

### 2. 生命周期层（标准输入输出交接）

每次调用由宿主启动工具进程，标准输入传入结构化 `ToolExecutionInput`，标准输出返回结构化 `ToolExecutionOutput`。按 `requestKind` 区分四种标准生命周期动作：

| 动作 | 触发时机 | 说明 |
| --- | --- | --- |
| 正式执行（留空） | 会话运行工具调用 | 注入已授权上下文，开启运行时能力服务与实时输出上报 |
| 探测（`probe`） | 安装/更新/导入校验 | 空业务参数验证协议握手与结构化返回 |
| 数据迁移（`migration`） | 安装/更新激活前 | 由工具自行迁移工具私有数据，回报四态迁移结果 |
| 预热（`warmup`） | 宿主后台保热 | 工具自愿声明参与，不经过用户权限与会话记录 |

### 3. 运行时通道层（`pkg/toolcontrol`）

宿主为每次工具执行启动临时本地回环 TCP 控制通道，通过环境变量注入地址、单次令牌与协议版本：
- **基础控制消息**：`hello` / `ready`（握手鉴权）、`ping` / `pong`（存活心跳）、`output_update`（实时进度预览）。
- **运行时能力消息**：`capability_request` / `capability_response`（工具主动发起，宿主被动响应；支持 `success` / `denied` / `failed` 三态回执，并受请求总量与并发上限保护）。

### 4. 同构能力模型与全景目录（`pkg/types/capability.go`）

**核心原则：注入型与主动索取型能力彻底同构。** 无论是启动时由宿主注入还是运行中由工具主动索取，本质都是同一种「宿主能力」，交付方式（`inject` / `request` / `both`）仅表示数据传递时机，不代表特权豁免。

| 资源域（`domain`） | 能力标识（`id`） | 访问方式（`access`） | 交付方式（`delivery`） | 职责说明 |
| --- | --- | --- | --- | --- |
| `workspace` | `workspace` | `read` | `both` | 读取当前工作区目录表（启动注入 + 运行时读取） |
| `workspace` | `workspace-identity` | `read` | `inject` | 读取当前工作区标识（启动注入） |
| `workspace` | `workspace-directory` | `read` | `request` | 读取宿主全部工作区名册 |
| `session` | `session-state` | `read` | `request` | 读取当前会话动态状态（时间、标题、消息数、上下文规模等） |
| `session` | `session-directory` | `read` | `request` | 读取指定作用域或当前作用域的会话摘要列表 |
| `session` | `session-messages` | `read` | `request` | 分页读取当前或指定会话的历史消息只读投影 |
| `session` | `session-message` | `write` | `request` | 向指定角色发送会话消息并取回停下后的最新回复 |
| `session-attachments` | `session-attachments` | `read` | `request` | 列出并读取当前会话的图片附件 |
| `session-attachments` | `session-attachments` | `write` | `request` | 由宿主代写新图片附件并挂入本次工具产物 |
| `session-attachments` | `session-attachments` | `reference` | `request` | 按逻辑标识引用会话既有图片附件（不落盘、ID 不变） |
| `role` | `role-directory` | `read` | `request` | 按全局或工作区范围读取角色名册 |
| `role` | `role-profile` | `read` | `request` | 读取单个角色的只读详情概况 |
| `interaction` | `tool-confirmation` | `write` | `request` | 把别处待人工裁决的工具确认转呈到当前运行台面 |

> 未来扩展预留域：`model`（可用模型目录/代调）、`interaction`（宿主通知与人工输入询问）。新增能力只需在标准目录中登记规格并补齐对应处理器与自动化测试。

### 5. 独立权限中间层与持久化模型

- **单一权限闸门（`src/tool-calling-system/capability_permission.go`）**：启动前上下文注入与运行中能力请求经过同一道裁决函数——未声明一律拒绝（`undeclared`），已声明且未被禁用一律放行（`allowed`），被显式禁用一律拒绝（`denied`）。
- **默认全开、记录显式禁用项（v1.1.0 存储模型）**：
  - 磁盘上仅持久化 `disabledCapabilities`（显式关闭的能力键列表）；
  - 新安装工具或升级新增的能力天然默认开启；已手动关闭的能力在工具更新后继续保持关闭；
  - 对外 API 返回完整展开的 `capabilityGrants` 开关映射（每项已声明能力均明确给出 `true`/`false`），并接受注入型与索取型能力的统一开关更新。

---

## 三、统一商店索引与安装核对

- 统一版本索引中，工具版本记录支持可选 `capabilities` 数组（兼容尚未带此字段的旧版索引）：
  - 字段存在（含空数组 `[]`）：`capabilitiesDeclared = true`，外部视窗可在发起下载前直接展示完整能力清单；
  - 字段缺失：`capabilitiesDeclared = false`，向下兼容旧版线上索引。
- 宿主在下载校验阶段会核对工具包内真实 `definition.json` 与索引声明的能力集合是否一致，不一致则以包核验失败拒绝激活，防止索引谎报能力。
