# verify-testdata：eucli-testdata 真机端到端验证

基于 `eucli-inst` 命名租约，把 `eucli-testdata` 生成的数据灌入租约隔离目录，再拉起真实 `eucli-box` 实例，用生成器产出的真实长期访问 Key 直连 HTTP 接口逐项核验。

## 运行方式

前置条件：`eucli-inst` 可执行文件已加入 PATH（或通过 `-inst-bin` / `EUCLI_INST_BIN` 指定），且 `eucli-inst-server` 正在运行。

```powershell
# 在仓库根执行
go -C .dev-tools run ./general-verification-tools/verify-testdata -root ..

# 或使用便捷入口（Windows / Linux）
.dev-tools\general-verification-tools\verify-testdata\verify-testdata.cmd
./.dev-tools/general-verification-tools/verify-testdata/verify-testdata.sh
```

参数：

| 参数 | 说明 |
| --- | --- |
| `-root <dir>` | 仓库根目录，默认 `.`；需含 `go.mod` 与 `launch/eucli-inst.toml` |
| `-inst-bin <path>` | `eucli-inst` 可执行文件路径；缺省依次读取 `EUCLI_INST_BIN` 与 PATH |

## 验证阶段

1. **构建准备**：编译当前源码的 `eucli-box` 与 `eucli-testdata`（Windows 带 `.exe` 后缀）到临时目录。
2. **命名租约**：以 `profile=verify` 申请唯一命名租约，退出时无条件释放。
3. **数据灌入**：清空租约申请阶段渲染的启动画像后，向 `lease.Dirs.Data` 执行：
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
5. **零污染回收**：`down` 后断言 `ProtectReport.Clean == true`，释放租约后断言 `eucli-inst ls --json` 不含本次租约。
6. **独立回收演练**：在临时目录生成 `legacy-migration` 样本，核对 `v1-clean/.meta/version.json`，再执行 `eucli-testdata clean` 并确认目录彻底删除。
7. **源码完整性**：前后比对 `git status --porcelain`，验证过程不向源码仓写入任何文件。

全部通过时退出码为 `0`，并输出 `[汇总] 全部 N 项检查通过。`；任一失败都会逐项列出并以非零码退出。
