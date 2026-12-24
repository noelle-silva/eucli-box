> 归属：[文档总索引](README.md)

# 开发、构建与测试

本仓库通过 `go.work` 组合主仓（`.`）与开发工具模块（`./.dev-tools`）。应用自述清单以 `fw-app.json` 为准，登记动作以 `eucli-run.json` 为准。

多实例启动配置见 [launch/README.md](../launch/README.md)，仓内工具全览见 [.dev-tools/README.md](../.dev-tools/README.md)。

## 双模块编译与测试

`.dev-tools` 依赖主仓 `pkg/*` 导出事实；改动导出包时必须同时验证两个模块：

```powershell
# 主业务端内核
go build ./...
go test ./pkg/... ./src/... ./cmd/...

# 开发工具模块
go -C .dev-tools build ./...
go -C .dev-tools test ./...
```

## 常用开发与打包入口

### Windows（PowerShell / CMD）

```powershell
# 启动开发盒子（编译并按 launch/launch.local.json 启动普通模式服务）
.dev-tools\dev-box\run-dev-box.cmd

# 启动零污染独立预览实例（自动编译、按预设灌入测试数据并输出就绪 JSON，详见 .dev-tools/dev-preview/README.md）
go -C .dev-tools run ./dev-preview -root ..

# 构建命令安全分析器（shell_command 单测依赖此产物）
tools\shell_command\analyzer\build.cmd

# 校验版本号一致性
go -C .dev-tools run ./eucli-version -root .. -target eucli-box

# 制作 eucli-box 本体原始发布包（ZIP）
go -C .dev-tools run ./pack-box -root ..
```

### Linux（Bash）

仓库内所有 Windows `.cmd` / `.ps1` 开发与验证脚本均配有 1:1 Linux `.sh` 版本，且提供统一动作执行器读取根目录 `eucli-run.json`：

```bash
# 查看或执行 eucli-run.json 中任意原子/组合动作
./.dev-tools/run-action.sh --list
./.dev-tools/run-action.sh verify-static   # golangci-lint / gitleaks / edm 文档一跳门禁 / 版本校验
./.dev-tools/run-action.sh verify-unit     # 主仓 / 工具 / 插件 / Rust 分析器 / .dev-tools 单测

# 构建命令安全分析器（shell_command 单测依赖此产物）
./tools/shell_command/analyzer/build.sh

# 启动开发盒子（编译并按 launch/launch.local.json 启动普通模式服务）
./.dev-tools/dev-box/run-dev-box.sh
```

## Linux 跨平台运行说明

- **数据目录进程锁**：`pkg/localrun` 在 Linux/Unix 上采用 `flock` 非阻塞独占锁，双开冲突报错与 Windows 保持一致（`LOCAL_BOX_DATA_IN_USE`）。
- **本地密钥保护**：`src/access-system` 在 Windows 保持 DPAPI `CurrentUser` 加密；在 Linux/非 Windows 上使用当前用户 `0600` 独占主密钥文件（默认 `$XDG_CONFIG_HOME/eucli-box/secret.key` 或 `~/.config/eucli-box/secret.key`，可通过 `-secret-key-path` 或环境变量 `EUCLI_BOX_SECRET_KEY_PATH` 指定；显式传入独立 `-data-dir` / `EUCLI_BOX_DATA_DIR` 时自动收口到 `<dataDir>/secret.key`）配合 AES-256-GCM 认证加密，不退回明文。
- **平台边界**：内核、11 个 AI 工具、3 个系统插件、完整隔离自检器（`verify-isolation`）及除工具商店更新外的全部真实实例验收均零外部依赖、支持 Windows / Linux 双端本机与云端 CI 直接运行；官方商店成品发布（`common/releaseartifact`）与 `verify-tool-plugin-update` 当前仍面向 `windows-x64`。

## 双平台云端 CI 与分支协作流

仓库通过 [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在 GitHub Actions 同时运行 `ubuntu-latest` 与 `windows-latest` 双机验证（覆盖静态检查、密钥扫描、文档一跳门禁、版本校验、全量 Go 单测、`dev-box` 装配，以及 `verify-isolation`、`verify-dev-box`、`verify-background-access`、`verify-data-migration`、`verify-provider-plugins`、`verify-api-relay`、`verify-testdata` 全部真实实例验收；Windows 端额外运行 `verify-tool-plugin-update`，并启用 Go / `golangci-lint` 缓存与同分支并发去重），同时由独立轻量工作流 [`.github/workflows/doc-check.yml`](../.github/workflows/doc-check.yml) 调用 `eucli-doc-manager` 共享可复用工作流在十余秒内完成全仓严格文档门禁（纯 `**/*.md` 文档变更自动跳过重型 `ci.yml`）。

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
