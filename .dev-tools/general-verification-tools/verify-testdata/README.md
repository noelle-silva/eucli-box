> 归属：[长期验证工具区](../README.md)

# verify-testdata：eucli-testdata 真机端到端验证

基于仓内零外部依赖的 `localinst` 隔离会话，把 `eucli-testdata` 生成的数据灌入隔离数据目录，再拉起真实 `eucli-box` 实例，用生成器产出的真实长期访问 Key 直连 HTTP 接口逐项核验。

## 运行方式

零外部前置依赖，Windows / Linux 本机与云端 CI 均可直接执行：

```bash
# 在仓库根执行
go -C .dev-tools run ./general-verification-tools/verify-testdata -root ..

# 或使用便捷入口（Windows / Linux）
.dev-tools\general-verification-tools\verify-testdata\verify-testdata.cmd
./.dev-tools/general-verification-tools/verify-testdata/verify-testdata.sh
```

参数：

| 参数 | 说明 |
| --- | --- |
| `-root <dir>` | 仓库根目录，默认 `.`；需含 `go.mod` 与 `fw-app.json` |

## 验证阶段

1. **构建准备**：编译当前源码的 `eucli-box` 与 `eucli-testdata`（Windows 带 `.exe` 后缀）到临时目录。
2. **建立隔离会话**：通过 `localinst.Acquire` 分配独占临时数据目录、哨兵主目录与空闲端口，退出时无条件释放清理。
3. **数据灌入**：向隔离数据目录执行：
   - `generate --preset dev-rich`（fresh 批次）；
   - `generate --append --topics custom-inject --custom-json ...`（增量批次）。
   同时断言两批次的主题计划、批次序号与基底实体幂等复用。
4. **真机核验**：用生成器产出的 `accessKey` 启动业务端，逐项读取：
   - 启动画像访问钥匙与生成器 `accessKey` 一致；
   - 供应商、角色、模型组、群组与工作区清单；
   - 长期访问 Key 列表包含 `baseEntities.accessKeyId`；
   - 占位符库、角色作用域提示词库与任务树；
   - 角色会话清单包含 rich-render 的 4 类高质量会话与增量注入的定制会话；
   - 高质量会话的消息正文、结构化工具部件、独立分支标识与附件；
   - 定制会话的正文、思考部件、分支、父链与错误样本。
5. **零污染回收**：`Down` 后断言 `ProtectReport.Clean == true`（哨兵主目录全空、端口关闭、仓库 `data/` 与源码工作区无改动），`Release` 后确认隔离临时目录已彻底删除。
6. **独立回收演练**：在临时目录生成 `legacy-migration` 样本，核对 `v1-clean/.meta/version.json`，再执行 `eucli-testdata clean` 并确认目录彻底删除。
7. **源码完整性**：前后比对 `git status --porcelain`，验证过程不向源码仓写入任何文件。

全部通过时退出码为 `0`，并输出 `[汇总] 全部 N 项检查通过。`；任一失败都会逐项列出并以非零码退出。
