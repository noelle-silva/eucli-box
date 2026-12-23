> 归属：[长期验证工具区](../README.md)

# verify-isolation：完整隔离自检器

无需外部租约服务，直接编译真实 `eucli-box` 业务端，在同机同时拉起多份隔离实例，自动校验仓库的实例隔离能力是否完整且无退化。本机（Windows / Linux）与云端双平台 CI 共用同一入口。

## 怎么跑

```bash
go -C .dev-tools run ./general-verification-tools/verify-isolation -root ..
```

便捷入口：
- Windows：`.dev-tools\general-verification-tools\verify-isolation\verify-isolation.cmd`
- Linux：`./.dev-tools/general-verification-tools/verify-isolation/verify-isolation.sh`

`eucli-run.json` 登记为 `atom-verify-isolation`，已纳入 `verify-instances` 与 `verify-all` 薄封装，并直接接入 GitHub Actions 双平台 CI。

## 校验的硬事实

1. **同机双实例并发隔离**：以 `-data-dir`、`-instance`、`-port 0` 同时拉起 `box-alpha` 与 `box-beta`，校验动态端口不同、访问钥匙独立、跨实例钥匙访问返回 `401`；向 `alpha` 写入长期访问 Key 后，`beta` 列表仍为空；非 Windows 下加密主密钥自动收口于 `<data-dir>/secret.key`。
2. **数据目录锁冲突拒绝**：向同一 `-data-dir` 启动第二份实例，断言非零退出并报告 `LOCAL_BOX_DATA_IN_USE`。
3. **端口冲突显式拒绝**：向已被占用的端口启动冲突实例，断言非零退出且不报 `is ready`。
4. **参数覆盖与优先级**：验证 `EUCLI_BOX_DATA_DIR` / `EUCLI_BOX_INSTANCE` / `EUCLI_BOX_PORT` 独立生效，且命令行参数严格优先于环境变量。
5. **零越界与停机清零**：停机后断言所有端口关闭、全部哨兵主目录（`HOME` / `XDG_*` / `APPDATA`）仍为空、仓库 `data/` 与源码树 `git status` 零改动。
