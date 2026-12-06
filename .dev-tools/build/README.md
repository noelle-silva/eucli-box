> 归属：[开发工具区](../README.md)

# build：AI 工具本地开发构建入口

面向单个 AI 工具目录的轻量构建薄入口，底层直接转调 [eucli-store-sync](../eucli-store-sync/README.md)，不重复构建逻辑。

## 核心调用方式

在任意 AI 工具目录（如 `tools/file_reader`）下执行：

```powershell
go run devtools/build
go run devtools/build -version 0.2.0.9   # 显式指定四段开发版本
```

## 读写边界与产物落点

- 从当前工作目录的 `tool.json` 读取工具身份；在非工具目录运行直接报错。
- **对工具源码目录只读**，不向工具目录写入任何文件；成品输出到 `.dev-workspace/.dev-tools-runtime/eucli-store-sync/output/ai-tools`。

## 构建与自测

```powershell
go -C .dev-tools build ./build
```
