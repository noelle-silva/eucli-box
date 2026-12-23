# pack-box

业务端本体（`eucli-box`）的轻量化打包工具，服务于仓库根目录 `eucli-run.json` 的 `package` 动作与 FastWindow 上游打包协议。

## 用法

```bash
go -C .dev-tools run ./pack-box -root ..
```

输出 JSON 包含 `ArchivePath`、`Manifest.archive.name`、`Manifest.archive.sha256` 等字段。
