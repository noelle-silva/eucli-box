> 归属：[开发工具区](../README.md)

# eucli-release-assets：发布随包资产准备工具

为正式发布包准备并校验所需的随包外部资产与说明文件（复用 [.dev-tools/common/releaseasset](../common/README.md)）。

## 核心调用方式

```powershell
go -C .dev-tools run ./eucli-release-assets -h
```

## 读写边界与产物落点

- 只读主仓源码与模板；资产缓存与产出落位于开发运行区，不写入源码目录。

## 构建与自测

```powershell
go -C .dev-tools build ./eucli-release-assets
```
