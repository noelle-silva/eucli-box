> 归属：[长期验证工具区](../README.md)

# verify-doc-check：静态文档体检原子

基于 `eucli-doc-manager`（`edm` v0.4+）对仓库文档执行零污染静态体检：校验死链、野文档、**根 `README.md` 一跳直达硬门禁（`depth-exceeded`）**、命名与边界纪律、AI 污染文件以及全部 Git 依赖锚点。

## 运行方式

前置条件：`edm` 可执行文件已加入 `PATH`（或通过 `-edm-bin` / `EDM_BIN` 指定）。

```powershell
# 在仓库根执行
go -C .dev-tools run ./general-verification-tools/verify-doc-check -root ..

# 或使用便捷入口（Windows / Linux）
.dev-tools\general-verification-tools\verify-doc-check\verify-doc-check.cmd
./.dev-tools/general-verification-tools/verify-doc-check/verify-doc-check.sh
```

参数：

| 参数 | 说明 |
| --- | --- |
| `-root <dir>` | 仓库根目录，默认 `.`；需同时含 `go.mod` 与 `README.md` |
| `-edm-bin <path>` | `edm` 可执行文件路径；缺省按 `-edm-bin` > `EDM_BIN` > `PATH` 定位 |
| `-mode <auto\|source\|management>` | 扫描模式，默认 `source` |
| `-max-depth <N>` | 最大链接跳数覆盖；默认 `-1` 沿用 `edm` 内置规则（`source` 默认 `1`，`0` 表示不限） |
| `-strict` | 是否将锚点漂移等告警视为失败，默认 `true` |

## 反证验证方法

单测包含负向反证：在临时目录构造两跳文档链（`README.md` → `docs/README.md` → `docs/deep.md`）与死链，调用真实 `edm` 执行检查，断言非零退出且同时命中 `depth-exceeded` 与 `dead-link`。
