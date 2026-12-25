# eucli-box

本地通用 AI Agent 内核（Go 实现，Fast Window v5 `service-app`），负责角色、会话、模型供应商、工具调用、系统插件、数据存储与服务暴露。

**职责与边界**
- **内核唯一事实源**：承担真实运行、工具与插件生命周期、权限及状态裁决；不感知外部视窗应用（如 `eucli-studio`）的存在，也不代管任何外围界面数据。
- **子单元彻底自包含**：`tools/` 下的全部 AI 工具与 `system-plugins/` 下的全部系统插件均为独立发布、独立演进的单元，彼此之间以及与主内核之间**零共享代码底座**。

## 场景速查（先用现成工具，不另起炉灶）

- **本地看效果 / 供视窗联调**：用 [dev-preview](.dev-tools/dev-preview/README.md) 一键拉起零污染隔离实例，或用 [dev-box](.dev-tools/dev-box/README.md) 按分支配置启动普通开发盒子。
- **造测试数据 / 挂仿真模型**：优先用 [eucli-testdata](.dev-tools/eucli-testdata/README.md) 与 [eucli-mock-llm](.dev-tools/eucli-mock-llm/README.md)，缺场景往生成器里补，不临时手拼散装数据。
- **改动验收**：统一走 `eucli-run.json` 动作（轻检跑本机 `verify-static` / `verify-unit` / `verify-fast`，重型真机 `verify-instances` / `verify-all` 默认经 [ci-route](.dev-tools/ci-route/README.md) 走云端 CI）。

## 完整总目录

### 一、开发、配置与协议专题（[文档总索引](docs/README.md)）

| 章节 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [开发、构建与测试](docs/development.md) | 主仓与 `.dev-tools` 双模块编译测试、动作清单、Linux 跨平台与云端 CI 协作流 | 初次接手、本地开发、跑验证或提 PR 时 |
| [AI 工具协议规范](docs/tool-protocol.md) | 工具清单、生命周期、控制通道、同构能力模型、权限中间层与商店声明 | 新增能力、调整工具协议或排查工具授权时 |
| [供应商插件协议规范](docs/provider-plugin-protocol.md) | 双模供应商调度、单体插件分发、stdio JSON 协议、交互认证、流式代理与实例存储隔离 | 开发或排查供应商插件、调整控制通道协议或实例边界时 |
| [版本化数据迁移规范](docs/data-migration.md) | 本体数据格式演进三层隔离、自治边界与新增迁移步骤标准范式 | 变更持久化结构或新增数据版本迁移步骤时 |
| [启动配置 (`launch/`)](launch/README.md) | 同机多实例隔离标识、数据目录与网关端口配置 | 本机多分支并行调试服务端时 |

### 二、本地联调、造数与打包工具（[开发工具区](.dev-tools/README.md)）

| 工具 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [dev-preview](.dev-tools/dev-preview/README.md) | 独立隔离预览启动器：自动编译、按预设灌入测试数据、输出就绪 JSON 并自动回收 | 一键起零污染预览或与视窗联调时 |
| [dev-box](.dev-tools/dev-box/README.md) | 本地开发盒子：编译当前源码并按分支启动配置以普通模式拉起业务端 | 日常按固定分支端口手工调试时 |
| [eucli-testdata](.dev-tools/eucli-testdata/README.md) | 测试数据生成器：确定性种子、必备基底与主题原子自由叠层 | 需要为真机验收或本地联调铺设受控数据时 |
| [eucli-mock-llm](.dev-tools/eucli-mock-llm/README.md) | 剧本化双协议（OpenAI 兼容 + Anthropic Messages）仿真模型上游 | 演练流式回复、推理、工具调用或故障场景时 |
| [eucli-version](.dev-tools/eucli-version/README.md) | 三段式版本号一致性校验与推进工具 | 升版前核对清单与变更日志一致性时 |
| [pack-box](.dev-tools/pack-box/README.md) | 本体轻量化原始发布包（ZIP）制作工具 | 本地核对打包产物或排查打包问题时 |
| [ci-route](.dev-tools/ci-route/README.md) | 重型验证默认云端 CI 路由器（自动接管/触发云端，保留 `*-local` 本机兜底） | 理解或排查 `verify-all` / `verify-instances` 路由行为时 |
| [common](.dev-tools/common/README.md) | 工具族共享辅助包与零外部依赖 `localinst` 隔离实例底座 | 维护或新增隔离验证与开发工具时 |

### 三、自动化验证工具（[长期验证工具区](.dev-tools/general-verification-tools/README.md)）

| 验证工具 | 干嘛的 | 覆盖边界 |
| --- | --- | --- |
| [verify-static-lint](.dev-tools/general-verification-tools/verify-static-lint/README.md) | 统一静态检查原子 | 主仓与 `.dev-tools` 双模块 `golangci-lint` |
| [verify-secret-scan](.dev-tools/general-verification-tools/verify-secret-scan/README.md) | 静态密钥扫描原子 | 工作区、暂存区与全量历史 `gitleaks` 扫描 |
| [verify-doc-check](.dev-tools/general-verification-tools/verify-doc-check/README.md) | 静态文档体检原子 | 死链、野文档、根目录一跳直达硬门禁与锚点 `edm` 体检 |
| [verify-isolation](.dev-tools/general-verification-tools/verify-isolation/README.md) | 完整隔离自检器（真机） | 同机双实例并发隔离、目录锁、端口冲突与零污染 |
| [verify-dev-box](.dev-tools/general-verification-tools/verify-dev-box/README.md) | 开发态基础链路验证（真机） | 冷启动健康版本、分类安装来源与鉴权边界 |
| [verify-background-access](.dev-tools/general-verification-tools/verify-background-access/README.md) | 后台与长期访问验证（真机） | 长期端口、长期 Key 生命周期与权限隔离 |
| [verify-data-migration](.dev-tools/general-verification-tools/verify-data-migration/README.md) | 版本化数据迁移全场景验证（真机） | 首装、重负载范围迁移红线、早闸门写拒绝、连续升级、失败回滚、中断恢复与版本过高拦截（19 项） |
| [verify-provider-plugins](.dev-tools/general-verification-tools/verify-provider-plugins/README.md) | 供应商插件全生命周期验证（真机） | 单文件模拟插件导入、双实例隔离认证、双协议模型发现与流式/非流式调度、启停与实例回收 |
| [verify-api-relay](.dev-tools/general-verification-tools/verify-api-relay/README.md) | API 中转真机验收（真机） | 双协议双向转换、密钥加密恢复、模型组兜底与在途断流 |
| [verify-testdata](.dev-tools/general-verification-tools/verify-testdata/README.md) | 造数器真机端到端验收（真机） | 隔离灌入、真实 HTTP 逐项核验与零污染回收 |
| [verify-tool-plugin-update](.dev-tools/general-verification-tools/verify-tool-plugin-update/README.md) | 工具与系统插件安装更新验证（真机） | Windows 首次安装、程序/数据隔离、升级切换与回滚保护 |

## 发布（Release）

- **默认云端发布**：手动触发 [`.github/workflows/release.yml`](.github/workflows/release.yml)（调用 `eucli-projects/fast-window-release-workflows/.github/workflows/release-fw-app.yml@main`），自动完成构建、商店化封装校验、发布至本仓 GitHub Releases 并更新 `eucli-projects/fast-window-plugins-download`：

  ```bash
  gh workflow run release.yml -f dry_run=true   # 预演（不上传、不写远端索引）
  gh workflow run release.yml                   # 正式发布
  ```

- **可选本地发布**：显式要求本地执行时复用 `eucli-projects/fast-window-release-workflows`（`node <fast-window-release-workflows>/bin/fw-release.mjs app --core <release-workflows> ...`）。

<!-- edm-dep: eucli-run.json @ 2fdc572ade19 -->
