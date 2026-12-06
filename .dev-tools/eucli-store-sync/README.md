> 归属：[开发工具区](../README.md)

# eucli-store-sync：本地开发货架铺货工具

构建 AI 工具成品并以本地货架形态铺入开发货架目录，供运行中的 `eucli-box` 开发实例直接发现和安装。

## 核心调用方式

```powershell
go -C .dev-tools run ./eucli-store-sync -h
```

日常开发单个工具时，优先使用更轻量的 [build](../build/README.md) 入口；需要显式覆盖工作区或输出根时直接调用本工具。

## 读写边界与产物落点

- 只读主仓源码，默认输出至 `.dev-workspace/.dev-tools-runtime/eucli-store-sync/output/ai-tools`。

## 构建与自测

```powershell
go -C .dev-tools build ./eucli-store-sync
```
