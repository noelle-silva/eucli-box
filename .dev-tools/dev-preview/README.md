> 归属：[开发工具区](../README.md)

# dev-preview：独立隔离预览启动器

为 `eucli-box` 一键拉起零污染的独立隔离预览实例：自动编译当前源码业务端、按预设灌入受控测试数据、等待服务与鉴权就绪并输出单行紧凑 JSON 状态，退出时自动回收进程与临时目录。

## 运行方式

```bash
# 零参数一键启动（默认使用 studio-showcase 预设与动态空闲端口）
go -C .dev-tools run ./dev-preview -root ..

# 使用双模供应商与插件就绪预设启动
go -C .dev-tools run ./dev-preview -root .. --preset provider-plugins-ready

# 复用既有预置数据目录（--preset none 跳过灌数，且显式 --data-dir 退出永不删除）
go -C .dev-tools run ./dev-preview -root .. --preset none --data-dir /tmp/my-preview-root

# 或通过仓根动作清单直接触发
eucli-run run eucli-box dev-preview
```

> **工作目录提示**：`go -C .dev-tools` 会先将工作目录切换至 `.dev-tools/`，因此仓库根须传 `-root ..`；凡涉及文件或目录的路径参数（`--data-dir`、`--exe`、`--ready-file`）请传入**绝对路径**，避免相对路径落入 `.dev-tools/` 内部。

## 常用参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `--root <dir>` | `eucli-box` 仓库根目录 | `.` |
| `--preset <name>` | 测试数据预设（动态派生自 `eucli-testdata` 非历史预设，另加 `none`；详见下文） | `studio-showcase` |
| `--instance <id>` | 显式实例标识 | 自动生成 |
| `--data-dir <absPath>` | 显式隔离根目录（传入时退出永不自动删除，内部数据落于 `<absPath>/data`） | 自动创建临时目录 |
| `--keep-data` | 退出时保留自动创建的临时预览目录 | `false` |
| `--port <0\|1024-65535>` | HTTP 监听端口（`0` 表示自动分配空闲回环端口） | `0` |
| `--no-build` | 跳过编译，配合 `--exe` 复用已编译二进制 | `false` |
| `--exe <absPath>` | 已编译的 `eucli-box` 可执行文件路径 | 空 |
| `--ready-file <absPath>` | 原子写入就绪状态 JSON 的文件路径 | 空 |
| `--stop-on-stdin-eof` | 监听 stdin EOF 或 `stop` 行触发优雅停机 | `false` |

## 可用预设与 `--preset none` 行为

`dev-preview` 直接从 `eucli-testdata` 注册表动态派生所有非历史/非原始落盘的常规预设，并与 `eucli-testdata` 保持单一事实源同步：

- **常规预览预设**：`studio-showcase`（默认）、`dev-rich`、`stress`、`minimal`、`provider-plugins-ready`（以及未来新增到 `eucli-testdata/presets` 的任意常规预设）；
- **历史迁移/原始落盘预设**（如 `migration-heavy-v130`）：`dev-preview` 会明确拒绝直接作为常规预设传入；若需预览历史数据升级现场，请先用 `eucli-testdata generate --out <absRoot>/data --preset migration-heavy-v130` 铺设数据，再通过 `--preset none --data-dir <absRoot>` 启动；
- **`--preset none` 行为**：
  - **未传 `--data-dir`**：创建全新临时隔离根目录，不运行 `eucli-testdata`，直接写入随机 `accessKey` 到 `service-profile.json` 并以空库启动（退出自动删除，除非指定 `--keep-data`）；
  - **传入既有 `--data-dir <absRoot>`**：跳过 `eucli-testdata` 灌数，**原样保留 `<absRoot>/data` 内已有业务数据**（例如上一次 `--keep-data` 保留的目录或外部预生成的数据），仅更新 `<absRoot>/data/service-profile.json` 中的监听端口与本次访问密钥并拉起服务，退出时永不删除 `<absRoot>`。

## 就绪状态与生命周期

- 服务启动并通过鉴权探活后，标准输出打印一行扁平 JSON（包含 `app`、`branch`、`instance`、`pid`、`dataDir`、`url`、`port`、`accessKey`、`preset`），可直接交由 `eucli-studio` 预览器或联调脚本消费；
- 收到 `SIGINT` / `SIGTERM`（或 `--stop-on-stdin-eof` 触发）时优雅停机，并仅在自动创建临时目录且未指定 `--keep-data` 时清理临时数据；
- 退出码：`0` 正常结束，`1` 运行失败，`2` 参数错误。

<!-- edm-dep: .dev-tools/dev-preview/options.go @ 7e12fc030cdd -->
<!-- edm-dep: .dev-tools/dev-preview/status.go @ 7e12fc030cdd -->
