> 归属：[开发工具区](../README.md)

# eucli-tool-scaffold：新 AI 工具脚手架生成器

基于 `tools/_tool_template` 复制并渲染占位符，快速创建结构合规的新 AI 工具目录（含 `tool.json`、`README.md`、`changelog.json` 等）。

## 核心调用方式

Windows：

```powershell
.dev-tools\eucli-tool-scaffold\create-tool.cmd
# 或直接运行 Go 入口
go -C .dev-tools run ./eucli-tool-scaffold -h
```

Linux：

```bash
./.dev-tools/eucli-tool-scaffold/create-tool.sh -h
```

## 读写边界与产物落点

- 读取 `tools/_tool_template/`，在 `tools/<new-tool-id>/` 下生成新工具源码目录；若目标目录已存在则报错拒绝覆盖。

## 构建与自测

```powershell
go -C .dev-tools test ./eucli-tool-scaffold/...
```
