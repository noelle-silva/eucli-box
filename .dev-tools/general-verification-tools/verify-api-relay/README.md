> 归属：[长期验证工具区](../README.md)

# verify-api-relay

API 中转真机实例验收工具：通过 `eucli-inst` 命名租约托管真实编译的 `eucli-box.exe`，以黑盒方式验证 API 中转的完整链路。

## 运行方式

```powershell
# 在仓库根目录运行（需要 eucli-inst 已在 PATH，或通过 -inst-bin / EUCLI_INST_BIN 指定）
go -C .dev-tools run ./general-verification-tools/verify-api-relay -root ..

# 指定 eucli-inst 可执行文件
go -C .dev-tools run ./general-verification-tools/verify-api-relay -root .. -inst-bin C:\path\to\eucli-inst.exe
```

- `-root <dir>`：仓库根目录，默认 `.`；会校验 `go.mod` 与 `launch/eucli-inst.toml` 存在。
- `-inst-bin <path>`：`eucli-inst` 可执行文件路径；留空时依次读取 `EUCLI_INST_BIN` 与环境变量 `PATH`。

逐项输出 `[检查] 通过：...` / `[检查] 失败：...`，结束时输出 `[汇总] 全部 N 项检查通过。` 或失败汇总。全部通过退出码为 `0`，任一失败为 `1`。

## 验证阶段

1. **准备与基线**：记录仓库 `data/` 与 `git status` 快照，编译当前源码的真实 `eucli-box.exe`，在进程内启动双协议（OpenAI 兼容 + Anthropic Messages）仿真上游，申请命名租约并拉起真实实例。
2. **Phase 1（首次冷启动全功能）**：全程通过真实 HTTP 管理接口写入请求留痕配置、3 个供应商与 2 个模型组；核验无 Key 时拒绝启用长期端口、仅凭中转密钥启用、真实 Windows DPAPI 加密与明文回读；核验业务长期 Key、直连管理 Key、中转密钥的双向身份隔离与协议原生错误格式；核验双协议模型目录、同协议转发、跨协议双向转换（流式/非流式/多模态/推理/多轮与并行工具调用）、模型组自动故障兜底、前置 429 与流式中途错误，以及请求留痕的密钥脱敏。
3. **Phase 2（真实重启与生命周期）**：停止真实进程后在同一命名租约与同一隔离数据目录重新拉起，核验中转密钥记录保留、DPAPI 明文一致、长期端口自动恢复监听与旧密钥立即可用；随后在流式请求在途时停用中转密钥，断言客户端流立即结束且仿真上游收到取消事件，并核验停用/启用/删除的访问控制。
4. **零污染回收**：停止实例并确认 `protect: clean`，释放命名租约并确认 `eucli-inst ls` 不再包含该租约，最后核对仓库 `data/` 与源码工作区前后完全一致。

## 测试密钥

工具内只使用语义化测试密钥，不依赖任何真实厂商格式：

- 直连管理密钥：`api-relay-verify-direct-key`
- 模拟上游 OpenAI Key：`mock-openai-upstream-key`
- 模拟上游 Anthropic Key：`mock-anthropic-upstream-key`

故障节点 `mock-fail` 同样走 OpenAI 协议，因此与 `mock-openai` 共用 `mock-openai-upstream-key`，使仿真上游对所有 OpenAI 上游请求执行严格校验。
