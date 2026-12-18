> 归属：[开发工具区](../README.md)

# eucli-toolpack：AI 工具打包工具

将 `tools/` 下的独立 AI 工具编译并封装为确定性成品压缩包。

## 核心调用方式

```powershell
go -C .dev-tools run ./eucli-toolpack -tool <id|all>
# 或使用快捷入口（Windows / Linux）
.dev-tools\eucli-toolpack\build-tools.cmd
./.dev-tools/eucli-toolpack/build-tools.sh
```

完整参数以 `go -C .dev-tools run ./eucli-toolpack -h` 为准。

## 读写边界与产物落点

- 只读主仓与各工具源码目录；中间工序与最终成品输出至工具运行区，不污染源码区。

## 构建与自测

```powershell
go -C .dev-tools test ./eucli-toolpack/...
```
