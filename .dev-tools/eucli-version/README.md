> 归属：[开发工具区](../README.md)

# eucli-version：版本号检查与推进工具

检查或推进 `eucli-box` 及各发布单元的三段式正式版本号（同步校验清单、`changelog.json` 等版本事实一致性）。

## 核心调用方式

```powershell
go run devtools/eucli-version -root . -target eucli-box
go -C .dev-tools run ./eucli-version -h
```

## 读写边界与产物落点

- 检查模式只读不写；显式推进版本时按目标更新对应版本清单与变更记录文件。

## 构建与自测

```powershell
go -C .dev-tools test ./eucli-version/...
```
