# cf-adapter（eucli-code-factory 契约 3 适配器）

为 `eucli-box` 实现 `eucli-code-factory` 契约 3（`.dev-tools/adapter.toml`）要求的 7 条命令：

- `deps`：准备共享区 Go 模块缓存与分支依赖目录，并在主模块与 `.dev-tools` 执行 `go mod download`。
- `build`：正式构建 `eucli-box` 可执行文件至 `EUCLI_CF_BUILD_DIR`（`programs/` 自动跟随构建目录隔离，不污染源码树）。
- `start`：校验实例身份后缀与分配端口，在 `EUCLI_CF_DATA_ROOT` 准备隔离的 `service-profile.json`（端口固定为 `EUCLI_CF_PORT_BASE`），并通过 `EUCLI_BOX_DATA_DIR` 在后台拉起正式产物。
- `health`：使用当前实例 `service-profile.json` 中的访问钥匙探测 `GET /api/box/info`。
- `stop`：幂等终止当前实例进程树并等待端口释放。
- `seed`：本服务启动时自动完成初始化与数据迁移，无需外部预置基线数据，按契约返回 `not-applicable`。
- `test`：先对运行中正式实例执行关键网关接口联调校验，再执行业务端（`./pkg/... ./src/... ./cmd/...`）与 `.dev-tools`（`./...`）双模块自动化测试。

## package：面向 eucli-run 的隔离打包

`package` 是契约 7 条命令之外的第八个子命令（`go -C .dev-tools run ./cf-adapter package`），由 `eucli-cf exec` 注入环境变量后执行：直接调用同模块的 `releaseartifact.PackBox` 制作业务端本体 ZIP，不经 `eucli-release` 命令行、不写工作树 `.dev-workspace/`。全部中间文件与成品都落在当前分支运行区 `EUCLI_CF_BUILD_DIR` 的 `release-work/`、`release-out/` 内，模块缓存与编译缓存来自 `EUCLI_CF_DEPS_STORE`，`TEMP`/`TMP`/`TMPDIR`/`GOTMPDIR` 一律指向打包临时目录，保证零写 C 盘 `%TEMP%` 与默认缓存；打包结束立即清理 `release-work/`，只留 `release-out/` 下的 ZIP 待临时分支退役时销毁。

面向 `eucli-run` 的 stdout 契约与 7 条契约命令不同：成功时只输出单行紧凑 JSON，不包 `{"status":"ok"}` 外壳；失败时把可读原因写到 stderr 并以退出码 `1` 结束。

```json
{"appId":"eucli-box","version":"0.1.30","zipName":"eucli-box_0.1.30_windows-x64.zip","zipPath":"...","sha256":"...","sizeBytes":12345,"outputDir":"..."}
```

## run-ephemeral.mjs：临时分支调度脚本

`run-ephemeral.mjs` 是仓库根 `eucli-run.json` 的极薄调度层，仅使用 Node 内置模块，不读写任何磁盘文件。所有动作都通过 `eucli-cf` 开出的临时分支执行，完成后一次性退役分支、工作树与运行区：

- `node .dev-tools/cf-adapter/run-ephemeral.mjs package`：开临时分支 `000-ephemeral/pkg-<ts>-<pid>`，在分支工作树内执行 `cf-adapter package`，成功时输出单行 JSON（打包事实 + `branch` 字段）并**保留临时分支**，失败时立即退役该分支并以退出码 `1` 结束。
- `node .dev-tools/cf-adapter/run-ephemeral.mjs package-cleanup [branch]`：发布收尾动作。传入临时分支时校验 `000-ephemeral/pkg-` 前缀后退役；未传入时扫描 `eucli-cf status` 退役所有残留临时打包分支，输出 `{"status":"ok","retired":[...]}`。
- `node .dev-tools/cf-adapter/run-ephemeral.mjs test`：开临时分支 `000-ephemeral/test-<ts>-<pid>`，在分支工作树内执行业务端正式回归测试（`go test ./pkg/... ./src/... ./cmd/...`），无论成败都在 `finally` 中退役该分支，并透传测试退出码。

完整发布链路：`eucli-run run eucli-box package` 产出 ZIP 与 `branch` → `fw-release-protocol publish --build` 读取 `zipPath` 封装商店包并发布 → 无论成败自动调用 `package-cleanup <branch>` 把临时分支、工作树与运行区一次性销毁干净。
