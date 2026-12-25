> 归属：[文档总索引](README.md)

# 开发、构建与测试

本仓库通过 `go.work` 组合主仓（`.`）与开发工具模块（`./.dev-tools`）。应用自述清单以 `fw-app.json` 为准，登记动作以 `eucli-run.json` 为准。AI 工具、系统插件与供应商插件均已拆分为独立仓库发布演进，本仓库聚焦 `eucli-box` 内核本体与开发验证工具族。

多实例启动配置见 [launch/README.md](../launch/README.md)，仓内工具全览见 [.dev-tools/README.md](../.dev-tools/README.md)。

## 双模块编译与测试

`.dev-tools` 依赖主仓 `pkg/*` 与部分内部契约；改动导出包时必须同时验证两个模块：

```powershell
# 主业务端内核（对应 eucli-run.json 中的 atom-test-core）
go build ./...
go test ./pkg/... ./src/... ./cmd/... ./internal/...

# 开发工具模块（对应 eucli-run.json 中的 atom-test-devtools）
go -C .dev-tools build ./...
go -C .dev-tools test ./...
```

> **`go -C .dev-tools` 工作目录注意事项**：`go -C .dev-tools ...` 会在执行前把工作目录切换到 `.dev-tools/`。因此：
> 1. 接受 `-root` / `--root` 的工具须显式传入 `-root ..` 以指向仓库根目录；
> 2. 任何相对路径参数（如 `--out`、`--data-dir`、`--ready-file`、`--exe`、`--custom-file`）都会相对 `.dev-tools/` 解析（落入仓库内部，可能触发 `eucli-testdata` 路径安全拦截），请始终传入**绝对外部路径**（如 `"$env:TEMP\..."` 或 `/tmp/...`）。

## 三种动作执行方式与本机静态检查前置

本仓库支持三种等价调用方式，均以 `eucli-run.json` 为单一动作事实源：

1. **`eucli-run`（外部工作区调度器 CLI）**：面向多仓工作区的统一入口，在任意工作区目录执行 `eucli-run run eucli-box <action>`；
2. **`.dev-tools/run-action.sh`（仓库内 Linux/macOS 本地执行器）**：无需安装 `eucli-run`，依赖本机 `python3`，直接读取仓根 `eucli-run.json` 递归展开并执行原子/组合动作；
3. **直调 `go` 命令（全平台通用）**：Windows / Linux / macOS 均可直接运行 `go test ...` 或 `go -C .dev-tools run ...`，零额外脚本依赖。

本机执行 `verify-static`（静态检查组合动作）需具备以下外部 CLI（加入 `PATH` 或通过对应环境变量/参数显式指定）：

| 工具 | 最低版本 | 消费原子 | 显式覆盖方式 |
| --- | --- | --- | --- |
| `golangci-lint` | v2（匹配 `.golangci.yml`） | `verify-static-lint` | `-golangci-lint-bin` / `GOLANGCI_LINT_BIN` |
| `gitleaks` | v8+ | `verify-secret-scan` | `-gitleaks-bin` / `GITLEAKS_BIN` |
| `edm`（`eucli-doc-manager`） | v0.4+ | `verify-doc-check` | `-edm-bin` / `EDM_BIN` |

## 常用开发与打包入口

### Windows（PowerShell / CMD）

```powershell
# 启动开发盒子（编译并按 launch/launch.local.json 启动普通模式服务）
.dev-tools\dev-box\run-dev-box.cmd

# 启动零污染独立预览实例（自动编译、按预设灌入测试数据并输出就绪 JSON，详见 .dev-tools/dev-preview/README.md）
go -C .dev-tools run ./dev-preview -root ..

# 校验版本号一致性
go -C .dev-tools run ./eucli-version -root .. -target eucli-box

# 制作 eucli-box 本体原始发布包（ZIP）
go -C .dev-tools run ./pack-box -root ..
```

### Linux / macOS（Bash）

仓库内所有 Windows `.cmd` / `.ps1` 开发与验证脚本均配有 1:1 `.sh` 版本，亦可通过 `.dev-tools/run-action.sh`（需 `python3`）直接消费 `eucli-run.json`：

```bash
# 查看或执行 eucli-run.json 中任意原子/组合动作
./.dev-tools/run-action.sh --list
./.dev-tools/run-action.sh verify-static   # golangci-lint / gitleaks / edm 文档一跳门禁 / 版本校验
./.dev-tools/run-action.sh verify-unit     # atom-test-core（主仓）+ atom-test-devtools（.dev-tools）

# 启动开发盒子（编译并按 launch/launch.local.json 启动普通模式服务）
./.dev-tools/dev-box/run-dev-box.sh
```

> **`prepare-dev-box` 与 `verify-dev-box` 的关系**：运行 `verify-dev-box` **不需要**事先执行 `prepare-dev-box`——`verify-dev-box` 会通过 `localinst.BuildTempBox` 在系统临时目录现场编译并拉起独立隔离的 `eucli-box` 实例，用完即焚。`prepare-dev-box`（`.cmd` / `.sh`）仅用于将成品装配到 `.dev-workspace/.dev-runtime/eucli-box/` 供人工运行 `start-dev-box` 或向 Fast Window 宿主注册；云端 `ci.yml` 中单独运行 `prepare-dev-box` 只是独立验证开发目录装配脚本本身可用。

## Linux 跨平台运行说明

- **数据目录进程锁**：`pkg/localrun` 在 Linux/Unix 上采用 `flock` 非阻塞独占锁，双开冲突报错与 Windows 保持一致（`LOCAL_BOX_DATA_IN_USE`）。
- **本地密钥保护**：`src/access-system` 在 Windows 保持 DPAPI `CurrentUser` 加密；在 Linux/非 Windows 上使用当前用户 `0600` 独占主密钥文件（默认 `$XDG_CONFIG_HOME/eucli-box/secret.key` 或 `~/.config/eucli-box/secret.key`，可通过 `-secret-key-path` 或环境变量 `EUCLI_BOX_SECRET_KEY_PATH` 指定；显式传入独立 `-data-dir` / `EUCLI_BOX_DATA_DIR` 时自动收口到 `<dataDir>/secret.key`）配合 AES-256-GCM 认证加密，不退回明文。
- **平台边界**：`eucli-box` 内核本体、完整隔离自检器（`verify-isolation`）及除商店成品更新外的全部真实实例验收均零外部依赖、支持 Windows / Linux 双端本机与云端 CI 直接运行；官方商店成品发布（`common/releaseartifact`）与 `verify-tool-plugin-update` 当前仍面向 `windows-x64`。

## 双平台云端 CI 与分支协作流

仓库通过 [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在 GitHub Actions 同时运行 `ubuntu-latest` 与 `windows-latest` 双机验证（覆盖静态检查、密钥扫描、文档一跳门禁、版本校验、全量 Go 单测、`dev-box` 装配，以及 `verify-isolation`、`verify-dev-box`、`verify-background-access`、`verify-data-migration`、`verify-provider-plugins`、`verify-api-relay`、`verify-testdata` 全部真实实例验收；Windows 端额外运行 `verify-tool-plugin-update`，并启用 Go / `golangci-lint` 缓存与同分支并发去重），同时由独立轻量工作流 [`.github/workflows/doc-check.yml`](../.github/workflows/doc-check.yml) 调用 `eucli-doc-manager` 共享可复用工作流在十余秒内完成全仓严格文档门禁。

- **云端 CI 自动触发规则**：`ci.yml` 在推送到 `main`、`feat/**`、`fix/**`、`chore/**` 分支或向 `main` 发起 PR 时自动触发（纯 `**/*.md` 文档变更自动跳过重型 `ci.yml`，只跑 `doc-check.yml`）；若分支不命中上述前缀，需通过 `gh workflow run ci.yml --ref <branch>` 或 `ci-route` 手动触发。
- **`ci-route` 洁净与已推送前置**：`verify-all` 与 `verify-instances` 默认经 `.dev-tools/ci-route` 路由至云端 CI；运行前强制要求**工作区无未提交改动**且本地 `HEAD` 已推送至 `origin/<branch>`，否则以退出码 `2` 中止并提示提交推送或离线改用 `verify-all-local` / `verify-instances-local`。

推荐日常开发流程：

```bash
# 1. 从最新 main 开独立开发分支（main 保持干净，不直接提交）
git switch main && git pull --ff-only
git switch -c feat/your-feature

# 2. 本地修改并运行轻量局部单测；需要全量或真机双端体检时，提交并推分支后直接跑 verify-all / verify-instances
#    （两个重型入口默认经 .dev-tools/ci-route 路由到云端 CI 并以 30 秒低频跟踪；离线本机兜底用 verify-all-local / verify-instances-local）
git push -u origin feat/your-feature
eucli-run run eucli-box verify-all               # 默认自动接管/触发双平台云端 CI 并返回结果
eucli-run run eucli-box verify-instances         # 默认路由到云端 CI 真机实例验收

# 也可随时手动查看或按 30 秒低频跟踪指定 Run：
gh workflow run ci.yml --ref feat/your-feature
eucli-run run eucli-box ci-status
eucli-run run eucli-box ci-watch -- <run-id>     # 等价于 gh run watch --interval 30 --exit-status <run-id>

# 3. 确认云端双端全绿后，正式发起 PR 合入 main 并删除临时分支
gh pr create --base main --head feat/your-feature
```

## 发布（Release）

- **默认云端发布**：通过 GitHub Actions 工作流 [`.github/workflows/release.yml`](../.github/workflows/release.yml) 手动触发（底层调用 `eucli-projects/fast-window-release-workflows/.github/workflows/release-fw-app.yml@main`），自动执行版本校验、单测、Windows 原始包构建与商店化封装校验，将成品发布至本仓 GitHub Releases 并自动更新 `eucli-projects/fast-window-plugins-download`：

  ```bash
  gh workflow run release.yml -f dry_run=true   # 预演构建、商店化封装与离线校验（不上传、不改索引）
  gh workflow run release.yml                   # 正式发布
  ```

- **可选本地发布**：如需显式在本地执行发布，可先运行 `go -C .dev-tools run ./pack-box -root ..` 打出原始 ZIP，再复用 `eucli-projects/fast-window-release-workflows`（`node <fast-window-release-workflows>/bin/fw-release.mjs app --core <release-workflows> ...`）。

<!-- edm-dep: go.work @ 428e853a9d84 -->
<!-- edm-dep: fw-app.json @ 0a5554972203 -->
<!-- edm-dep: eucli-run.json @ 2fdc572ade19 -->
