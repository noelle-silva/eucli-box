> 归属：[开发工具区](../README.md)

# ci-route：重型验证默认云端 CI 路由器

让仓库里的重型验证入口（`verify-all`、`verify-instances`）在入口层默认走 GitHub Actions 云端 CI，避免开发机或手机因全量编译与真机验收卡顿，同时把纯本机能力完整保留在 `*-local` 兜底动作中。

## 工作流与安全守卫

1. **防套娃守卫**：检测到 `GITHUB_ACTIONS=true` 或 `CI=true` 时立刻拒绝递归调用，提示使用本机动作 `*-local`。
2. **绝不擅自推送草稿**：先核验工作区零未提交改动，且本地 `HEAD` 与远端 `origin/<branch>` 提交哈希完全一致；若未提交或未推送，明确给出 `git push` 或离线改用 `*-local` 的指引并退出（退出码 `2`）。
3. **低频接管与结果复用**：
   - 若当前 `HEAD` 已有已完成的云端 CI 记录：通过则直接汇报并秒退 `0`，失败则打印失败日志末尾并退出 `1`（传入 `-rerun` 可强制重跑）；
   - 若正在运行：以 `--interval 30` 低频间隔接管 `gh run watch`；
   - 若尚未触发：自动执行 `gh workflow run ci.yml --ref <branch>` 并低频跟踪到结束。

## 调用方式

```bash
eucli-run run eucli-box verify-all             # 默认走云端 CI
eucli-run run eucli-box verify-instances       # 默认走云端 CI
eucli-run run eucli-box verify-all-local       # 显式本机全量运行
eucli-run run eucli-box verify-instances-local # 显式本机真机实例运行
```
