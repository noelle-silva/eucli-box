# eucli-testdata：eucli-box 测试数据生成器

在指定目录铺设一套真实可用的 eucli-box 测试数据：数据版本事实、最小供应商、模型组、角色与长期访问 Key，并按主题扩展受控测试数据。生成结果完全由 `--seed` 决定（访问 Key 除外：它必须是真实随机凭据）。

## 快速开始

```powershell
# 生成最小可启动基底（自动定位仓库根）
go -C .dev-tools run ./eucli-testdata generate --out "$env:TEMP\eucli-data" --json

# 增量追加第二批
go -C .dev-tools run ./eucli-testdata generate --out "$env:TEMP\eucli-data" --append --json

# 列出预设与主题
go -C .dev-tools run ./eucli-testdata list --json

# 安全清理（仅删除含本工具批次清单的目录）
go -C .dev-tools run ./eucli-testdata clean --out "$env:TEMP\eucli-data" --json
```

## 子命令

### `generate`

| 参数 | 说明 |
| --- | --- |
| `--out <dir>` | 输出目录（必填） |
| `--root <repoRoot>` | eucli-box 仓库根；默认从当前目录向上定位含 `internal/boxrelease/release.json` 的目录 |
| `--preset <name>` | 预设名称；未指定主题时默认 `minimal` |
| `--topics <a,b,c>` | 逗号分隔的主题名，可与 `--preset` 叠加去重 |
| `--seed <int64>` | 确定性随机种子，默认 `20261211` |
| `--scale <int>` | 规模参数，默认 `1`，供压测主题消费 |
| `--reset` | 清空生成器目录后重建 |
| `--append` | 在既有批次清单上增量追加 |
| `--custom-file <path>` | 定向注入 JSON 文件（预留给 custom 主题） |
| `--custom-json <json>` | 定向注入内联 JSON（预留给 custom 主题） |
| `--json` | 输出稳定结构化 JSON |

写入模式规则：

- `fresh`（默认）：目录不存在则创建；存在且非空直接报错。
- `--reset`：仅当目录为空或含合法 `.testdata-manifest.json` 时才清空；非生成器目录绝不删除。
- `--append`：要求既有合法清单且 `dataVersion` 与当前仓库一致；`batchIndex` 顺延，`base` 幂等复用既有实体与访问 Key。
- 任何常规主题都会自动先执行 `base`；`StandaloneRaw` 主题不可与常规主题混跑，且跳过基底初始化。

安全守卫：输出目录不能是文件系统根、用户主目录、当前工作目录、仓库根及其内部或上级目录。外部临时目录正常放行。

### `list`

列出全部已注册预设与主题（名称、类别、简介）；`--json` 输出稳定结构化 JSON。

### `clean`

仅当目标目录存在 `.testdata-manifest.json` 且 `tool == "eucli-testdata"` 时删除整个目录，否则明确拒绝。

## 目录结构

```
eucli-testdata/
  main.go                 CLI 入口（generate / list / clean）
  engine/                 核心引擎：注册表、计划解析、路径守卫、清单、确定性 PRNG、批次执行
  topics/base/            必备基底主题：数据版本、供应商、模型组、角色、长期访问 Key
```

批次清单落在 `<outDir>/.testdata-manifest.json`，记录批次序号、模式、种子、主题、计数与 `baseEntities`。同一批次内的主题通过 `BatchContext.State` 共享权威实体 ID。

## 扩展新主题（阶段二）

在 `topics/<name>/` 新建包，实现 `engine.Topic` 并在 `init` 中调用 `engine.RegisterTopic`，随后在 `main.go` 以 blank import 引入即可。主题按 `Name + Category + StandaloneRaw` 声明职责与落盘模式，通过 `BatchContext` 使用真实存储、访问控制与占位符系统；每个主题拿到的是由 `Seed + BatchIndex + TopicName` 确定性派生的独立随机源。
