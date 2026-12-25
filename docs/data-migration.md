> 归属：[文档总索引](README.md)

# eucli-box 版本化数据迁移编写规范

本文档规定 `eucli-box` 本体数据格式演进的标准做法，供维护者与后续 AI 严格遵循。

---

## 一、核心红线（必须遵守）

1. **三层彻底隔离**
   - **迁移引擎层**（`src/data-migration-system`）：只管通用调度、按本次执行链声明的作用域（`Scope`）做精准 SHA-256 备份与恢复（绝不扫描或复制 `uploads/`、`workspaces/`、`cache/` 等范围外无关目录）、过程记录与崩溃回滚，绝不内嵌任何具体业务迁移步骤。
   - **正式步骤登记层**（`src/data-migration-system/migrations`）：存放本体全部正式版本迁移步骤，由 `cmd/eucli-box` 在启动阶段显式调用 `RegisterAll()` 登记。
   - **业务与存储层**（`src/data-storage-system` 及各业务系统）：**只认当前最新数据版本格式**，严禁在业务代码里堆砌 `if 旧格式` 兜底补丁。
2. **数据自治边界不可越界**
   - Box 只迁移 Box 自身拥有的数据（含 Box 宿主托管的 `tool-data/<id>/settings.json`）。
   - AI 工具、系统插件与供应商插件各自拥有独立的数据版本与迁移骨架；Box 迁移步骤严禁读取、修改或覆盖工具/插件自管的私有业务数据、配置区文件或它们各自的 `.meta/version.json`。
3. **历史步骤只增不改**
   - 已发布的迁移步骤永久保留，形成连续链（当前为 `1.0.0 → 1.1.0 → 1.2.0 → 1.3.0 → 1.4.0`，最新目标版本以 `src/data-migration-system/migrations/register.go` 的 `TargetDataVersion` 与 `internal/boxrelease/release.json` 的 `dataVersion` 为准），确保任意老版本数据都能逐级安全升级。

---

## 二、新增一级迁移的标准步骤

参照正式样板 `src/data-migration-system/migrations/v1_0_0_to_v1_1_0.go`（以及 `v1_2_0_to_v1_3_0.go`）：

1. **创建独立步骤文件**：按起止版本命名，例如 `v1_4_0_to_v1_5_0.go`，声明：
   - `ID`：固定格式 `"<from>-to-<to>"`；
   - `FromVersion` / `ToVersion`：严格三段语义化版本且向前递增；
   - `Scope`：仅覆盖本级迁移确实触及的相对数据目录前缀（引擎据此精准做 SHA-256 备份与回滚，避免无谓拷贝海量无关文件）；
   - `Precheck`：只读核验前置条件与源文件完整性，有问题立即快速失败；
   - `Apply`：执行确定性、幂等、原子写入（临时文件 + `Sync` + `Rename`）的数据转换；
   - `Verify`：逐项复核转换后的磁盘结果符合目标版本契约。
2. **登记并同步版本号**：
   - 在 `src/data-migration-system/migrations/register.go` 的 `Steps()` 末尾追加新步骤并更新 `TargetDataVersion`；
   - 同步更新 `internal/boxrelease/release.json` 中的 `dataVersion`（单元测试强制守卫两者一致）。
3. **编写配套单测与真机回归验收**：
   - 正常旧版数据经 `Prepare → Run → Complete` 升级到新版，且无关/自治文件一字节不动；
   - 损坏旧数据触发前置检查失败并自动回滚到升级前状态；
   - 升级后再次启动返回 `data-unchanged`；
   - 通过 `eucli-testdata` 的 `migration-heavy-v130` 预设与 [verify-data-migration](../.dev-tools/general-verification-tools/verify-data-migration/README.md)（19 项真机检查，覆盖重负载范围备份排除、`< 10s` 启动迁移耗时红线、迁移期早期进度闸门与 `503 gateway.box_migrating` 写拒绝、连续升级、失败回滚、中断恢复与版本过高拦截）完成端到端回归验收。

<!-- edm-dep: src/data-migration-system/migrations/register.go @ 000000000000 -->
