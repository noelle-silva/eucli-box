> 归属：[长期验证工具区](../README.md)

# verify-data-migration：版本化数据迁移全场景验证

在完全隔离的系统临时目录内编译真实 `eucli-box` 与迁移替身程序，逐项实测版本化数据迁移的 16 项核心检查（首装、跨版本升级、失败回滚、中断恢复、版本过高拦截与边界安全），并硬校验真实数据目录与源码工作区零改动。规范详见 [版本化数据迁移规范](../../../docs/data-migration.md)。

## 运行方式

```bash
# 在仓库根目录运行（Windows / Linux 通用）
go -C .dev-tools run ./general-verification-tools/verify-data-migration -root ..

# 或使用平台脚本入口
.dev-tools\general-verification-tools\verify-data-migration\verify-data-migration.cmd
./.dev-tools/general-verification-tools/verify-data-migration/verify-data-migration.sh
```

## 参数

- `-root <dir>`：仓库根目录，默认 `.`；
- `-mode <default>`：验证模式，当前仅接受 `default`。

## 验证场景（16 项检查）

1. **基线快照与构建**：记录真实数据目录与源码初始状态、读取目标数据版本、编译业务端与迁移替身程序；
2. **正向演进**：首装初始化、同版本无迁移直接启动、多步骤连续升级；
3. **故障与回滚**：缺少迁移步骤、步骤执行失败、步骤结果核对失败、异常中断后自动恢复、恢复失败保留现场供人工处理；
4. **安全护栏**：数据版本高于程序目标版本时快速拒绝启动、符号链接/路径越界等边界检查；
5. **零污染收尾**：确认仓库真实数据目录与源码树全程未被改写。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-data-migration/main.go @ eb8155b46b2f -->
