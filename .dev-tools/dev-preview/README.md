> 归属：[开发工具区](../README.md)

# dev-preview：独立隔离预览启动器

为 `eucli-box` 一键拉起零污染的独立隔离预览实例：自动编译当前源码业务端、按预设灌入受控测试数据、等待服务与鉴权就绪并输出单行紧凑 JSON 状态，退出时自动回收进程与临时目录。

## 运行方式

```bash
# 零参数一键启动（默认使用 studio-showcase 预设与动态空闲端口）
go -C .dev-tools run ./dev-preview -root ..

# 或通过仓根动作清单直接触发
eucli-run run eucli-box dev-preview
```

## 常用参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `--root <dir>` | `eucli-box` 仓库根目录 | `.` |
| `--preset <name>` | 测试数据预设：`studio-showcase`、`dev-rich`、`stress`、`none`（空库） | `studio-showcase` |
| `--instance <id>` | 显式实例标识 | 自动生成 |
| `--data-dir <absPath>` | 显式隔离根目录（传入时退出永不自动删除） | 自动创建临时目录 |
| `--keep-data` | 退出时保留自动创建的临时预览目录 | `false` |
| `--port <0\|1024-65535>` | HTTP 监听端口（`0` 表示自动分配空闲回环端口） | `0` |
| `--no-build` | 跳过编译，配合 `--exe` 复用已编译二进制 | `false` |
| `--exe <absPath>` | 已编译的 `eucli-box` 可执行文件路径 | 空 |
| `--ready-file <absPath>` | 原子写入就绪状态 JSON 的文件路径 | 空 |
| `--stop-on-stdin-eof` | 监听 stdin EOF 或 `stop` 行触发优雅停机 | `false` |

## 就绪状态与生命周期

- 服务启动并通过鉴权探活后，标准输出打印一行扁平 JSON（包含 `app`、`branch`、`instance`、`pid`、`dataDir`、`url`、`port`、`accessKey`、`preset`），可直接交由 `eucli-studio` 预览器或联调脚本消费；
- 收到 `SIGINT` / `SIGTERM`（或 `--stop-on-stdin-eof` 触发）时优雅停机，并仅在自动创建临时目录且未指定 `--keep-data` 时清理临时数据；
- 退出码：`0` 正常结束，`1` 运行失败，`2` 参数错误。

<!-- edm-dep: .dev-tools/dev-preview/options.go @ 0d8f3543e7fe -->
<!-- edm-dep: .dev-tools/dev-preview/status.go @ 0d8f3543e7fe -->
