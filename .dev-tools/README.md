> 归属：[仓库总入口](../README.md)

# .dev-tools：开发工具区

所有长期开发工具的统一位置（独立 Go 模块 `devtools`，由仓库根 `go.work` 纳入），与产品源码分离：

- 一个工具一个文件夹，各自自带独立 `README.md`；运行产物（本体、临时目录、缓存）一律落位于工具运行区，不进入 Git。
- `adapter.toml`（契约 4）：供 `eucli-cf` 在开分支时按 `launch/launch.example.json` 渲染生成本分支专用的 `launch/launch.local.json`。
- `run-action.sh`：Linux 动作执行器，直接读取仓库根 `eucli-run.json` 顺序运行任意原子或组合动作（`./.dev-tools/run-action.sh --list` / `verify-static` / `verify-unit`）。
- 与主仓共享的导出 API 为单一事实源，改动 `pkg/*` 时须双模块验证（见 [docs/development.md](../docs/development.md)）。

## 已入住工具导航

| 工具 / 专区 | 干嘛的 | 什么时候必读 |
| --- | --- | --- |
| [dev-box](dev-box/README.md) | 本地开发盒子：编译并启动当前源码业务端，输出连接信息 | 本地联调或手工测试业务端时 |
| [dev-preview](dev-preview/README.md) | 独立隔离预览启动器：自动编译、按预设灌入测试数据并输出就绪 JSON，退出自动回收 | 需要一键拉起零污染预览实例或供视窗联调时 |
| [eucli-testdata](eucli-testdata/README.md) | eucli-box 测试数据生成器：必备基底、主题原子与自由叠层封装 | 需要为真机验证或本地联调铺设受控测试数据时 |
| [eucli-mock-llm](eucli-mock-llm/README.md) | 剧本化双协议（OpenAI 兼容 + Anthropic Messages）仿真模型上游 | 需要可控的模型回复、流式节奏、推理/工具调用与故障演练时 |
| [eucli-version](eucli-version/README.md) | 检查与调整发布物三段式版本号及文档一致性 | 发版前核对或推进版本号时 |
| [pack-box](pack-box/README.md) | 业务端本体（`eucli-box`）轻量化原始打包工具（`go -C .dev-tools run ./pack-box -root ..`） | 制作 `eucli-box` 原始发布 ZIP 或排查打包产物时 |
| [ci-route](ci-route/README.md) | 重型验证默认云端 CI 路由器（核验分支已推送后自动接管/触发云端 CI，离线可用 `*-local`） | 理解 `verify-all` / `verify-instances` 默认走云端 CI 的逻辑时 |
| [common](common/README.md) | 工具族私有共享模块与隔离运行底座 | 修改多工具共用的辅助代码或隔离底座时 |
| [general-verification-tools](general-verification-tools/README.md) | 长期自动化验证工具专区 | 运行端到端专项验证或新增长期验证工具时 |

<!-- edm-dep: .dev-tools/adapter.toml @ 4dbd26ba4783 -->
<!-- edm-dep: .dev-tools/go.mod @ 57cb2bbfe526 -->
