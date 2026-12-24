> 归属：[长期验证工具区](../README.md)

# verify-static-lint：统一静态检查原子

按仓库根 `.golangci.yml` 依次校验配置有效性，并对主仓库模块与 `.dev-tools` 工具模块执行 `golangci-lint` 全量静态检查（缺陷防护、复杂度控制、错误处理与分层边界），任一步失败立即中止。

## 运行方式

```bash
# 在仓库根目录运行（Windows / Linux 通用）
go -C .dev-tools run ./general-verification-tools/verify-static-lint -root ..

# 或使用平台脚本入口
.dev-tools\general-verification-tools\verify-static-lint\verify-static-lint.cmd
./.dev-tools/general-verification-tools/verify-static-lint/verify-static-lint.sh
```

## 参数与可执行文件定位

- `-root <dir>`：仓库根目录，默认 `.`（强制校验 `go.mod` 存在）；
- `-golangci-lint-bin <path>`：显式指定 `golangci-lint` 路径；缺省按「`-golangci-lint-bin` > 环境变量 `GOLANGCI_LINT_BIN` > `PATH`」顺序查找。

## 检查步骤

1. 校验 `.golangci.yml` 配置合法性（`golangci-lint config verify`）；
2. 对主仓模块执行 `golangci-lint run ./...`；
3. 对 `.dev-tools` 子模块执行 `golangci-lint run ./...`。

全部通过退出码为 `0`，任一步失败为 `1`。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-static-lint/main.go @ 57cb2bbfe526 -->
