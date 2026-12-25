# eucli-testdata：eucli-box 测试数据生成器

在指定目录铺设一套真实可用的 eucli-box 测试数据：数据版本事实、最小供应商、模型组、角色与长期访问 Key，并按主题原子扩展受控测试数据。生成结果完全由 `--seed` 决定（访问 Key 除外：它必须是真实随机凭据）。

## 快速开始

```powershell
# 生成 minimal 封装（自动定位仓库根）
go -C .dev-tools run ./eucli-testdata generate --out "$env:TEMP\eucli-data" --json

# 使用日常开发全景封装
go -C .dev-tools run ./eucli-testdata generate --out "$env:TEMP\eucli-data" --preset dev-rich --json

# 增量追加第二批（幂等复用既有基底与访问 Key）
go -C .dev-tools run ./eucli-testdata generate --out "$env:TEMP\eucli-data" --append --topics custom-inject --custom-json '{"sessions":[{"title":"定向会话","messages":[{"type":"user","content":"复现输入"}]}]}' --json

# 列出全部预设与主题
go -C .dev-tools run ./eucli-testdata list --json

# 安全清理（仅删除含本工具批次清单的目录）
go -C .dev-tools run ./eucli-testdata clean --out "$env:TEMP\eucli-data" --json
```

> **工作目录提示**：`go -C .dev-tools` 会先将工作目录切入 `.dev-tools/`；若向 `--out` 或 `--custom-file` 传入相对路径，该路径会相对 `.dev-tools/` 解析（落入仓库目录内部，从而被路径安全守卫直接拒绝）。请始终传入**绝对外部路径**（如 `"$env:TEMP\eucli-data"` 或 `/tmp/eucli-data`）。

## 子命令

### `generate`

| 参数 | 说明 |
| --- | --- |
| `--out <dir>` | 输出目录（必填） |
| `--root <repoRoot>` | eucli-box 仓库根；默认从当前目录向上定位含 `internal/boxrelease/release.json` 的目录 |
| `--preset <name>` | 自由叠层封装名称；未指定主题时默认 `minimal` |
| `--topics <a,b,c>` | 逗号分隔的主题名，可与 `--preset` 叠加去重 |
| `--seed <int64>` | 确定性随机种子，默认 `20261211` |
| `--scale <int>` | 规模参数，默认 `1`，供压测主题消费 |
| `--reset` | 清空生成器目录后重建 |
| `--append` | 在既有批次清单上增量追加 |
| `--custom-file <path>` | 定向注入 JSON 文件（`custom-inject` 与 `legacy-migration` 消费） |
| `--custom-json <json>` | 定向注入内联 JSON（与 `--custom-file` 互斥） |
| `--json` | 输出稳定结构化 JSON |

写入模式规则：

- `fresh`（默认）：目录不存在则创建；存在且非空直接报错。
- `--reset`：仅当目录为空或含合法 `.testdata-manifest.json` 时才清空；非生成器目录绝不删除。
- `--append`：要求既有合法清单且 `dataVersion` 与当前仓库一致；`batchIndex` 顺延，`base` 幂等复用既有实体与访问 Key。
- 任何常规主题都会自动先执行 `base`；`StandaloneRaw` 主题不可与常规主题混跑，且跳过基底初始化。

安全守卫：输出目录不能是文件系统根、用户主目录、当前工作目录、仓库根及其内部或上级目录；外部临时目录正常放行。

### `list`

列出全部已注册预设与主题（名称、类别、简介）；`--json` 输出稳定结构化 JSON。

### `clean`

仅当目标目录存在 `.testdata-manifest.json` 且 `tool == "eucli-testdata"` 时删除整个目录，否则明确拒绝。

## 自由叠层封装（presets）

封装是主题的命名组合，可用 `--topics` 随时覆盖或叠加；`base` 由引擎自动前置，无需写入封装。

| 封装 | 主题组合 | 用途 |
| --- | --- | --- |
| `minimal` | 仅基底（由引擎预注册） | 最小可启动态 |
| `dev-rich` | `catalog`、`rich-render`、`prompts-and-knowledge` | 日常开发全景 |
| `stress` | `catalog`、`bulk-sessions` | 压测与吞吐 |
| `studio-showcase` | `catalog`、`rich-render`、`bulk-sessions`、`prompts-and-knowledge` | 演示橱窗 |
| `provider-plugins-ready` | `catalog`、`provider-plugins` | 双模供应商与插件状态就绪态 |
| `migration-heavy-v130` | `legacy-v130-heavy` | 重负载 v1.3.0 范围迁移与备份排除压测现场 |

## 主题原子（topics）

| 主题 | 类别 | 职责 |
| --- | --- | --- |
| `base` | base | 必备基底：数据版本、供应商、模型组、角色与长期访问 Key |
| `catalog` | curated | 实体骨架：多协议供应商、模型组、角色、工作区与桌面组织 |
| `provider-plugins` | curated | 双模供应商与插件登记集：合法 v1.4.0 API/插件双模供应商、混合兜底模型组与插件状态登记项 |
| `rich-render` | curated | 高质量渲染全集：复杂 Markdown、数学公式与 Mermaid 图表、思考/工具/多模态、分支消息树 |
| `prompts-and-knowledge` | curated | 提示词与配置生态：提示词库、Hook 预设、占位符、任务树、贴纸与请求记录 |
| `bulk-sessions` | synthetic | 受控随机压测集：固定种子批量生成多角色/工作区会话、长对话与分支树 |
| `unrelated-blobs` | synthetic | 非核心无关目录与大文件集：在 `uploads/`、`workspaces/unrelated-blobs/`、`cache/` 生成受控小文件与多 MB 二进制块 |
| `custom-inject` | custom | 参数化定向注入：按 JSON 规格向指定隔离目录写入定制会话、消息与分支 |
| `legacy-migration` | legacy | 冻结历史迁移样本：1.0.0 干净数据区、损坏版本文件、中断损坏备份现场与 `v130-clean` 样本 |
| `legacy-v130-heavy` | legacy | 重负载 v1.3.0 待升级现场：直接产出可引导 1.3.0 数据区并叠加 2,100+ 无关文件与多 MB 大文件 |

`legacy-migration` 与 `legacy-v130-heavy`（预设 `migration-heavy-v130` 使用的主题）均是原始落盘主题（`StandaloneRaw`）：直接写出冻结的历史/异常磁盘结构，不初始化基底，不支持 `--append`，也不可与常规当前态主题混跑：

- **`legacy-migration`**：默认（不传 `--custom-json` 或 `variant: "all-variants"`）写出 `<out>/v1-clean/`、`<out>/corrupt-version/` 与 `<out>/corrupt-backup/`；显式传入 `--custom-json '{"variant":"v130-clean"}'` 时写出 `<out>/v130-clean/`（也可单独指定上述任一变体名）。
- **`legacy-v130-heavy`**：直接把可引导的 v1.3.0 数据区与重负载无关文件集落盘到 `<out>` 根部，便于直接作为 `eucli-box` 的 `-data-dir` 实测重负载范围迁移。

`--scale` 与定向参数交互说明：

- **`unrelated-blobs`**：小文件数量按 `300 * scale` 线性放大（默认 `scale=1` 为 300 个），二进制大文件默认固定为 `2 × 1 MiB`（不随 `--scale` 倍增）；可通过 `--custom-json` / `--custom-file` 精确覆盖 `smallFiles`、`blobCount`、`blobSizeBytes`、`directories`。
- **`legacy-v130-heavy`（及预设 `migration-heavy-v130`）**：小文件数量按 `2100 * scale` 线性放大（默认 `scale=1` 为 2,100 个），二进制大文件默认固定为 `2 × 2 MiB`（同样不随 `--scale` 倍增）；除上述无关文件参数外，还支持通过 `--custom-json` 传入 `extraProviders` 与 `modelsPerProvider` 放大待迁移供应商规模。

`custom-inject` 规格示例：

```json
{
  "sessions": [
    {
      "title": "排障复现会话",
      "messages": [
        { "type": "user", "content": "复现输入" },
        { "type": "assistant", "content": "复现回复", "reasoning": "可选思考内容" }
      ]
    }
  ]
}
```

`roleId` 可省略（缺省使用基底角色）；`parentIndex` 指向更早的消息，`branchId` 显式声明独立分支，`errorMessage` 生成错误样本。

## 与隔离实例配合

真机端到端验收由 [verify-testdata](../general-verification-tools/verify-testdata/README.md) 通过仓内零外部依赖的 `localinst` 全自动编排：建立临时隔离目录、灌入 `dev-rich` 与增量批次、用生成器 `accessKey` 拉起真实业务端并逐项核验 HTTP 接口：

```bash
go -C .dev-tools run ./general-verification-tools/verify-testdata -root ..
```

手工联调时直接用 `eucli-box` 的自隔离参数启动即可，无需任何外部租约服务：

```bash
# 1. 向独立临时目录灌入测试数据（记下 JSON 输出中的 accessKey）
go -C .dev-tools run ./eucli-testdata generate --out /tmp/eucli-testdata-demo --preset dev-rich --json

# 2. 直接用隔离参数拉起 eucli-box（-port 0 自动选空闲端口，或显式指定端口）
go run ./cmd/eucli-box -data-dir /tmp/eucli-testdata-demo -instance testdata-demo -port 0

# 3. 结束调试后按需安全清理测试数据目录
go -C .dev-tools run ./eucli-testdata clean --out /tmp/eucli-testdata-demo --json
```

## 目录结构

```
eucli-testdata/
  main.go                 CLI 入口（generate / list / clean）
  presets.go              CLI 侧预设名称常量引用
  presets/                自由叠层封装唯一权威注册包（与 dev-preview 共享）
  engine/                 核心引擎：注册表、计划解析、路径守卫、清单、确定性 PRNG、批次执行
  topics/all/             标准主题统一注册入口（eucli-testdata 与 dev-preview 共享）
  topics/base/            必备基底主题
  topics/catalog/         实体骨架主题
  topics/providerplugins/ 双模供应商与插件登记主题
  topics/richrender/      高质量渲染主题
  topics/prompts/         提示词与配置生态主题
  topics/bulksessions/    受控随机压测主题
  topics/unrelatedblobs/  非核心无关目录与多 MB 大文件压测主题
  topics/custominject/    参数化定向注入主题
  topics/legacymigration/ 冻结历史迁移样本与重负载 v1.3.0 主题
```

批次清单落在 `<outDir>/.testdata-manifest.json`，记录批次序号、模式、种子、主题、计数与 `baseEntities`。同一批次内的主题通过 `BatchContext.State` 共享权威实体 ID。

## 扩展机制

- **新增主题**：在 `topics/<name>/` 新建包，实现 `engine.Topic` 并在 `init` 中调用 `engine.RegisterTopic`，随后在 `topics/all/register.go` 以 blank import 引入（`eucli-testdata` 与 `dev-preview` 会自动同步可见）。
- **新增封装**：在 `presets/presets.go` 的 `init` 中调用 `engine.RegisterPreset`；`minimal` 已由引擎预注册，不得重复注册（重复会直接 panic）。常规非历史封装会自动同步至 `dev-preview` 支持列表。

主题按 `Name + Category + StandaloneRaw` 声明职责与落盘模式，通过 `BatchContext` 使用真实存储、访问控制与占位符系统；每个主题拿到的是由 `Seed + BatchIndex + TopicName` 确定性派生的独立随机源。
