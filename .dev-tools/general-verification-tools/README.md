> 归属：[开发工具区](../README.md)

# general-verification-tools

长期验证工具区：不随单次任务归档的长期验证工具统一存放于此，一个工具一个子文件夹。

- 真实实例类验证通过仓内零外部依赖的 [.dev-tools/common/localinst/](../common/README.md) 隔离会话直接拉起真实业务端进程，产物统一落在系统临时目录并在停机后做零越界与零污染回收，本机与双平台 CI 共用同一入口；
- 非实例轻量原子直接独立运行，公共辅助逻辑复用 [.dev-tools/common/](../common/README.md)；
- 每个验证目录均提供 Windows（`verify-*.cmd`）与 Linux（`verify-*.sh`）1:1 入口脚本；也可直接通过 `go -C .dev-tools run ./general-verification-tools/<工具名> -root ..` 或仓根 `eucli-run.json` 动作执行。

## 当前入住工具

### 真实实例类（仓内自隔离直跑，本机与 CI 共用）

- [verify-isolation](verify-isolation/README.md)：完整隔离自检器：同机双实例并发隔离、数据目录锁冲突（`LOCAL_BOX_DATA_IN_USE`）、端口冲突拒绝、环境变量与命令行优先级、哨兵主目录与源码树零污染。
- [verify-api-relay](verify-api-relay/README.md)：API 中转真机实例验收：真实进程启动、本地密钥加密持久恢复（Windows DPAPI / 非 Windows AES-256-GCM）、双协议双向转换、模型组兜底与在途流式断流。
- [verify-background-access](verify-background-access/README.md)：后台运行与长期访问设置验证：长期端口、长期 Key 生命周期、权限隔离与鉴权边界。
- [verify-data-migration](verify-data-migration/README.md)：版本化数据迁移全场景验证：首装、无迁移、重负载无关文件范围备份排除与耗时红线、迁移期早闸门写拒绝、多步连续升级、失败回滚、中断恢复与版本过高拦截等 19 项检查。
- [verify-dev-box](verify-dev-box/README.md)：开发态业务端基础链路验证：健康版本、分类安装来源与鉴权边界。
- [verify-provider-plugins](verify-provider-plugins/README.md)：跨平台供应商插件全生命周期真机验收：模拟插件导入安装、双实例隔离认证、多协议模型发现、流式/非流式与运行时调度、启停边界与实例回收。
- [verify-testdata](verify-testdata/README.md)：eucli-testdata 真机端到端验证：隔离目录灌入、真实 HTTP 接口逐项核验与零污染回收。
- [verify-tool-plugin-update](verify-tool-plugin-update/README.md)：AI 工具与系统插件首次安装、隔离存储与升级回滚验证（面向 `windows-x64`）。

### 非实例轻量原子（直接独立运行）

- [verify-doc-check](verify-doc-check/README.md)：基于 `edm`（`eucli-doc-manager`）的静态文档体检原子（死链、野文档、一跳直达硬门禁与 Git 依赖锚点）。
- [verify-secret-scan](verify-secret-scan/README.md)：基于 `gitleaks` 的工作区、暂存区与全量历史静态密钥扫描原子（配置见仓库根 `.gitleaks.toml`）。
- [verify-static-lint](verify-static-lint/README.md)：统一静态检查原子：主仓与 `.dev-tools` 模块经 `golangci-lint`（配置见仓库根 `.golangci.yml`）全量检查。

<!-- edm-dep: eucli-run.json @ 8294c9ef782e -->
