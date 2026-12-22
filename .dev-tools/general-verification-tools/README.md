> 归属：[开发工具区](../README.md)

# general-verification-tools

长期验证工具区：不随单次任务归档的长期验证工具统一存放于此，一个工具一个子文件夹。

- 真实实例类验证通过仓内零外部依赖的 [.dev-tools/common/localinst/](../common/README.md) 隔离会话直接拉起真实业务端进程，产物统一落在系统临时目录并在停机后做零越界与零污染回收，本机与双平台 CI 共用同一入口；
- 非实例轻量原子直接独立运行，公共辅助逻辑复用 [.dev-tools/common/](../common/README.md)；
- 发布类验证拆分为离线预检、成品制作、远端复核与可复现性四个独立原子；
- 每个验证目录均提供 Windows（`verify-*.cmd`）与 Linux（`verify-*.sh`）1:1 入口脚本；Linux 下也可通过仓库根动作执行器 `./.dev-tools/run-action.sh <action>` 按 `eucli-run.json` 顺序运行原子或组合验证（如 `verify-static`、`verify-unit`）。

## 当前入住工具

### 真实实例类（仓内自隔离直跑，本机与 CI 共用）

- [verify-isolation](verify-isolation/README.md)：完整隔离自检器：同机双实例并发隔离、数据目录锁冲突（`LOCAL_BOX_DATA_IN_USE`）、端口冲突拒绝、环境变量与命令行优先级、哨兵主目录与源码树零污染。
- [verify-api-relay](verify-api-relay/README.md)：API 中转真机实例验收：真实进程启动、本地密钥加密持久恢复（Windows DPAPI / 非 Windows AES-256-GCM）、双协议双向转换、模型组兜底与在途流式断流。
- `verify-background-access`：后台运行与业务端访问设置验证。
- `verify-data-migration`：数据迁移验证。
- `verify-dev-box`：开发态业务端链路验证。
- [verify-testdata](verify-testdata/README.md)：eucli-testdata 真机端到端验证：隔离目录灌入、真实 HTTP 接口逐项核验与零污染回收。
- `verify-tool-plugin-update`：工具与插件首次安装和手动更新验证（商店产物面向 `windows-x64`）。

### 非实例轻量原子（直接独立运行）

- `verify-command-execution-limit-protection`：命令执行时限保护验证。
- `verify-rust-analyzer`：命令安全分析器 Rust 单测。
- [verify-secret-scan](verify-secret-scan/README.md)：基于 `gitleaks` 的工作区、暂存区与全量历史静态密钥扫描原子（配置见仓库根 `.gitleaks.toml`）。
- `verify-static-lint`：静态检查原子：主仓与开发工具模块经 `golangci-lint`（配置见仓库根 `.golangci.yml`，含缺陷防护、复杂度控制与分层/禁延迟规矩），命令安全分析器经 `cargo clippy`（含 `[lints.clippy]` 与 `clippy.toml`）检查。
- `verify-tool-import-boundary`：AI 工具与系统插件仅引用自身目录内代码的导入约束验证。

### 发布类

- `verify-release-preflight`：版本一致性检查与离线发布预检。
- `verify-release-build`：正式成品制作验证。
- `verify-release-remote`：远端已发布成品复核。
- `verify-reproducibility`：发布产物与工具本体的构建可复现性验证。
