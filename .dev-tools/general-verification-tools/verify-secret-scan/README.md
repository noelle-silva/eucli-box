# verify-secret-scan：静态密钥扫描原子

基于 `gitleaks`（v8+）对当前工作区（含未跟踪文件）、暂存区与全量提交历史执行密钥扫描，统一使用仓库根 `.gitleaks.toml`（继承官方默认规则，仅排除非源码产物）。

## 运行方式

前置条件：`gitleaks` 可执行文件已加入 PATH（或通过 `-gitleaks-bin` / `GITLEAKS_BIN` 指定）。

```powershell
# 在仓库根执行
go -C .dev-tools run ./general-verification-tools/verify-secret-scan -root ..

# 或使用便捷入口（Windows / Linux）
.dev-tools\general-verification-tools\verify-secret-scan\verify-secret-scan.cmd
./.dev-tools/general-verification-tools/verify-secret-scan/verify-secret-scan.sh
```

参数：

| 参数 | 说明 |
| --- | --- |
| `-root <dir>` | 仓库根目录，默认 `.`；需同时含 `go.mod` 与 `.gitleaks.toml` |
| `-gitleaks-bin <path>` | `gitleaks` 可执行文件路径；缺省依次读取 `GITLEAKS_BIN` 与 PATH |
| `-mode <all\|dir\|staged\|git>` | 扫描模式，默认 `all` |

## 扫描模式

1. **`dir`**：`gitleaks dir` 扫描当前工作区（含未跟踪文件）。
2. **`staged`**：`gitleaks git --staged` 扫描待提交暂存区变更。
3. **`git`**：`gitleaks git --log-opts=--all` 扫描仓库全量提交历史。
4. **`all`**（默认）：依次执行 `dir` → `staged` → `git`，任一步非零退出立即中止。

所有命令强制携带 `--config <root>/.gitleaks.toml`、`--no-banner` 与 `--redact`，命中内容不会以明文出现在终端日志中。全部通过时退出码为 `0` 并输出中文汇总；任一失败以非零码退出。
