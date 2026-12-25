> 归属：[文档总索引](README.md)

# eucli-box 供应商插件协议规范

本文档是 `eucli-box` 宿主与独立供应商插件之间的统一协议唯一事实源，涵盖双模供应商调度、单体插件分发与激活流水线、子进程生命周期、标准输入输出 JSON 线协议以及实例级存储隔离边界（代码事实归口于 `pkg/providerplugin` 与 `src/provider-plugin-system`）。

---

## 一、定位、双模调度与分发渠道

### 1. 定位与自包含边界

- **单体原生可执行程序**：每个供应商插件均是零外部语言运行时依赖的独立原生可执行文件，与宿主、AI 工具及系统插件**零共享代码底座**。插件包按 `(goos, goarch)` 声明目标平台二进制，随 `manifest.json` 与 `config.json` 一并发布。
- **协议版本策略**：控制通道当前固定为 `protocolVersion = 1`；协议换代不做旧版兼容，版本不一致在握手阶段即拒绝。

### 2. 双模供应商调度（`types.ProviderConnectionMode`）

`src/model-provider-system` 将模型供应商统一抽象为两种接入模式，在模型组、顺位兜底（`fallback`）、熔断器及 Agent Runtime 调度层完全同构：

| 接入模式（`connectionMode`） | 接入方式 | 调度与鉴权职责 |
| --- | --- | --- |
| `api` | 直连上游 HTTP 接口 | 宿主使用 `baseUrl`、`protocol` 与 `apiKeys` 轮询/加权直连上游；禁止声明 `pluginId` |
| `provider_plugin` | 委托已安装供应商插件 | 宿主仍按目标模型有效协议（`openai` / `anthropic_latest` / `anthropic_legacy`）构造标准协议请求并剥离占位鉴权头（`Authorization` / `x-api-key`），再通过插件控制通道转发，由插件实例完成真实鉴权与上游通信 |

### 3. 本地导入 vs 静态商店索引

供应商插件在发布体系中的成品类别为 `artifact.kind = "provider-plugin"`，支持两种获取渠道并汇入同一条安全激活流水线：

- **本地离线包导入**（`POST /api/provider-plugins/import`）：直接解压并核验本地 ZIP 包内的 `manifest.json`、`config.json`、当前平台可执行文件与 `eucliBoxCompatibility` 兼容区间，跳过远端下载后进入激活。
- **静态商店索引安装/更新**（`POST /api/provider-plugins/{pluginID}/install` / `update`）：读取静态商店候选索引与官方发行清单，逐文件核验压缩包与包内产物 SHA-256 及 `eucliBoxCompatibility`；支持在进入切换阶段前取消（`cancel`），并在异常中断后自动执行未完成操作恢复。
- **统一激活流水线**：`activity`（排空活动与停止旧进程）→ `prepare`（落隔离版本目录）→ `probe`（在临时目录启动并验证 `hello` / `ready` / `stop`）→ `migration`（执行 `--data-migration`）→ `switch`（原子切换当前版本，失败自动回滚上一版）→ `refresh`。

---

## 二、插件清单与进程托管模型

### 1. 插件清单（`manifest.json`）

- **必选字段**：`protocolVersion`（当前 `1`）、`id`、`name`、`description`、`version`、`eucliBoxCompatibility`、`hosting`、`binaries`（每项声明 `goos`、`goarch`、`path`，路径严禁越出插件目录）、`defaultProtocol`（`openai` / `anthropic_latest` / `anthropic_legacy`）。
- **可选字段**：`configSchema`（宿主据此校验实例配置枚举值等约束）、`authMethods`（声明插件支持的交互式认证方式，每项含唯一 `id`、`label`、`type` 为 `browser` 或 `manual` 及可选 `inputSchema`）。
- **默认配置**：插件目录内须提供 `config.json`，每次调用前与供应商实例的 `pluginConfig` 合并并按 `configSchema` 校验。

### 2. 进程托管策略（`hosting`）

| 托管组合 | 生命周期行为 |
| --- | --- |
| `resident: true` + `start: "boot"` | 宿主启动（或启用插件）时立即拉起常驻进程；异常退出按 `restart`（`on-failure` / `never`）决定是否延迟重启 |
| `resident: true` + `start: "lazy"` | 首次业务调用时按需拉起常驻进程，后续复用；异常退出同样遵循 `restart` 策略 |
| `resident: false`（仅允许 `start: "lazy"`） | 每次业务调用临时拉起进程，调用结束后立即发送 `stop` 回收 |

`stopTimeoutMs` 必须大于 `0`，表示宿主下发 `stop` 后等待优雅退出的最长时限，超时后强制终止子进程。

---

## 三、子进程生命周期与 stdio JSON 协议

### 1. 前置数据迁移（`--data-migration`）

在安装/更新切换前以及每次启动插件会话前，宿主均先以独立短进程执行：

```text
<plugin-executable> --data-migration <plugin-data-dir>
```

插件须在标准输出返回单行 JSON（`{"status":"success","migrationState":"...","error":"..."}`）：
- 仅 `status == "success"` 且 `migrationState` 为 `data-unchanged` 或 `migrated` 时放行；
- 返回 `recovered`、未知状态、非零退出码或非法 JSON 一律阻断启动与版本切换，绝不带病激活。

### 2. stdio 按行 JSON 控制通道（`pkg/providerplugin`）

宿主启动插件子进程并独占其 `stdin` / `stdout`，双方按行收发 JSON（NDJSON）格式的统一 `Message` 信封（始终携带 `protocolVersion` 与 `type`，按需携带 `requestId` 等字段，未使用字段省略）。

#### 基础控制与生命周期消息

| 方向 | 消息类型（`type`） | 关键字段与约束 |
| --- | --- | --- |
| 宿主 → 插件 | `hello` | 启动首包：下发 `pluginId`、`hostVersion`、`dataDirectory`、`defaultConfig` |
| 插件 → 宿主 | `ready` | 握手应答：须在超时内返回且 `protocolVersion` 与 `pluginId` 与宿主完全匹配，否则强杀进程 |
| 宿主 ↔ 插件 | `ping` / `pong` | 周期存活心跳（携带递增 `sequence`）；心跳超时视为通道断开，标记故障并按 `restart` 策略处理 |
| 宿主 → 插件 | `stop` | 优雅停机指令；超过 `stopTimeoutMs` 未退出由宿主强杀 |
| 宿主 → 插件 | `cancel` | 携带 `requestId`，在调用方取消、超时、流式回调报错或分片解码失败时立即发送，通知插件终止上游请求 |
| 插件 → 宿主 | `event` | 插件主动上报异步结构化事件（`event` + `payload`） |

#### 认证、模型发现与 HTTP 代理消息

所有业务请求均由宿主注入 `requestId`、`instanceId`、`instanceDataDir`、`instanceConfig`（默认配置与实例覆盖合并后的结果）与 `timeoutMs`：

| 业务动作 | 请求（宿主 → 插件） | 响应（插件 → 宿主） | 关键契约 |
| --- | --- | --- | --- |
| 启动认证 | `auth_start`（`methodId`、`authInput`） | `auth_result`（`auth`） | 回报 `status`（`pending`/`completed`/`failed`/`expired`）、`authSessionId`、`verificationUrl`、`userCode`、`instructions` |
| 轮询认证 | `auth_poll`（`authSessionId`） | `auth_result`（`auth`） | 轮询异步登录直至终态；**真实凭据（Token/Cookie 等）仅由插件存于 `instanceDataDir`，协议绝不上报明文凭据** |
| 查询认证态 | `auth_status` | `auth_result`（`auth`） | 回报 `authenticated`、`accountLabel`、`methodId`、`expiresAt`、`needsReauth`、`message` |
| 注销认证 | `auth_logout` | `auth_result` | 清除目标 `instanceDataDir` 中的登录态，不影响同一插件下其他实例 |
| 发现模型 | `list_models` | `models_result`（`models`） | 每项含 `id`、`name`、可选 `protocol`（缺省回落至 `defaultProtocol`）、`supportsReasoning`、`defaultReasoningEffort` |
| 非流式代理 | `http_request`（`stream: false`） | `http_response` | 请求与响应正文经 `bodyBase64` 透传；携带 `modelId`、`protocol`、`method`、`path`、`headers`，返回 `statusCode`、`responseHeaders`、`status`/`error` |
| 流式代理 | `http_request`（`stream: true`） | `http_head` → 0..N `http_chunk` → `http_end` | `http_head` 先回报状态码与响应头；`http_chunk` 以 `dataBase64` 持续传输原始字节分片且每帧重置空闲超时；`http_end` 标示流终态（`status`/`error`） |

---

## 四、存储隔离、安全边界与网关入口

### 1. 双层物理隔离与删除回收

- **插件级数据目录**：`data/provider-plugins-data/<pluginId>/`——存放宿主托管的启停状态文件 `state.json`，亦作为 `--data-migration` 与 `hello.dataDirectory` 的作用根。
- **供应商实例级数据目录**：`data/provider-plugins-data/<pluginId>/instances/<providerId>/`——同一插件下创建的多个供应商账号实例物理隔离，互不共享凭据与会话缓存；所有 `pluginId` 与 `instanceId` 均做路径穿越拦截（拒绝 `..`、`/`、`\` 及目录逃逸）。
- **删除即清理**：删除 `provider_plugin` 模式供应商时，宿主在移除供应商记录后自动调用 `CleanupInstanceData` 彻底删除对应 `instances/<providerId>/` 目录，不残留孤儿凭据。

### 2. 快速失败护栏（绝不静默兜底）

- **准入校验**：保存供应商或调用认证、模型刷新、对话推理时，若 `pluginId` 不存在、插件状态为 `unavailable`（不兼容或清单/可执行文件异常）、插件已停用（`enabled == false`）、`pluginConfig` 枚举值越界、或请求了未声明的 `methodId` / 不支持的模型协议，均立即快速失败。
- **启停与更新互斥**：停用插件（`disable`）或执行安装/更新前先排空在途请求并停止常驻进程，期间一切新调用直接拒绝；重新启用（`enable`）后恢复服务（`boot` 型常驻插件自动拉起）。

### 3. 宿主 HTTP 网关入口

- **插件托管与生命周期**：`GET /api/provider-plugins`、`GET /api/provider-plugins/{pluginID}`、`PUT /api/provider-plugins/order`、`PUT /api/provider-plugins/{pluginID}/enable|disable`、`POST /api/provider-plugins/import`、`POST /api/provider-plugins/{pluginID}/install|update|cancel`、`GET /api/provider-plugins/{pluginID}/install-state`。
- **供应商实例认证**：`POST /api/providers/{providerID}/plugin-auth/start|poll|logout`、`GET /api/providers/{providerID}/plugin-auth/status`（仅接受 `connectionMode == "provider_plugin"` 的供应商，否则快速失败）。

<!-- edm-dep: pkg/providerplugin/protocol.go @ c59102b93590 -->
<!-- edm-dep: src/provider-plugin-system/system.go @ c59102b93590 -->
<!-- edm-dep: src/provider-plugin-system/session.go @ 6a115c5a65f8 -->
