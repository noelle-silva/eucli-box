> 归属：[开发工具区](../README.md)

# eucli-release：正式发布成品构建与目录工具

负责 `eucli-box` 及仓内发布单元的成品构建、发布、远端查询与下架动作（子命令：`build / publish / remote / list / delist`）。

## 核心调用方式

Windows：

```powershell
.dev-tools\eucli-release\release.cmd -h
go -C .dev-tools run ./eucli-release build -root .. -target eucli-box
```

Linux：

```bash
./.dev-tools/eucli-release/release.sh -h
```

## 读写边界与产物落点

- 源码树纯只读；成品与发布中间目录统一落位于 `.dev-workspace/.release/` 及工具运行区，绝不污染主仓源码。

## 构建与自测

```powershell
go -C .dev-tools build ./eucli-release
```

端到端验证见 [general-verification-tools](../general-verification-tools/README.md) 中的 `verify-release-build`、`verify-release-preflight` 与 `verify-release-remote`。
