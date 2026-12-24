> 归属：[长期验证工具区](../README.md)

# verify-data-migration：版本化数据迁移全场景验证

在完全隔离的系统临时目录内编译真实 `eucli-box` 与迁移替身程序，逐项实测版本化数据迁移的 19 项核心检查（首装、无迁移、重负载无关文件范围备份排除与耗时红线、迁移期早期进度闸门与写拒绝、跨版本升级、失败回滚、中断恢复、版本过高拦截与边界安全），并硬校验真实数据目录与源码工作区零改动。规范详见 [版本化数据迁移规范](../../../docs/data-migration.md)。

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

## 验证场景（19 项检查）

1. **基线快照与构建**：记录真实数据目录与源码初始状态、读取目标数据版本、编译业务端与迁移替身程序；
2. **正向演进与重负载红线**：首装初始化、同版本无迁移直接启动、基于 `eucli-testdata`（`migration-heavy-v130`）验证 2,100+ 无关文件与多 MB 大文件的范围备份排除与 `< 10s` 迁移红线（且全部无关文件字节级原样未动）、迁移期早期进度闸门实时上报进度与 `503 gateway.box_migrating` 写拒绝及就绪后同端口平滑接管、多步骤连续升级；
3. **故障与回滚**：缺少迁移步骤、步骤执行失败、步骤结果核对失败、异常中断后自动恢复、恢复失败保留现场供人工处理；
4. **安全护栏**：数据版本高于程序目标版本时快速拒绝启动、符号链接/路径越界等边界检查；
5. **零污染收尾**：确认仓库真实数据目录与源码树全程未被改写。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-data-migration/main.go @ eb8155b46b2f -->
