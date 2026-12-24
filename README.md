# eucli-box

本地通用 AI Agent 内核（Go 实现，Fast Window v5 `service-app`），负责角色、会话、模型供应商、工具调用、系统插件、数据存储与服务暴露。

**职责与边界**
- **内核唯一事实源**：承担真实运行、工具与插件生命周期、权限及状态裁决；不感知外部视窗应用（如 `eucli-studio`）的存在，也不代管任何外围界面数据。
- **子单元彻底自包含**：`tools/` 下的全部 AI 工具与 `system-plugins/` 下的全部系统插件均为独立发布、独立演进的单元，彼此之间以及与主内核之间**零共享代码底座**。

## 导航

| 文档 | 干嘛的 | 什么时候必读 |
| --- | --- | --- |
| [文档总索引](docs/README.md) | 本地构建、双模块测试与发版打包入口 | 准备编译内核、修改共享包或执行验证时 |
| [开发工具区 (`.dev-tools/`)](.dev-tools/README.md) | 仓内构建、打包、版本、开发盒子与验证工具总索引 | 使用或维护仓内长期开发/验证工具时 |
| [启动配置 (`launch/`)](launch/README.md) | 同机多实例隔离标识、数据目录与网关端口配置 | 本机多分支并行调试服务端时 |

## 发布（Release）

- **默认云端发布**：手动触发 [`.github/workflows/release.yml`](.github/workflows/release.yml)（调用 `eucli-projects/fast-window-release-workflows/.github/workflows/release-fw-app.yml@main`），自动完成构建、商店化封装校验、发布至本仓 GitHub Releases 并更新 `eucli-projects/fast-window-plugins-download`：

  ```bash
  gh workflow run release.yml -f dry_run=true   # 预演（不上传、不写远端索引）
  gh workflow run release.yml                   # 正式发布
  ```

- **可选本地发布**：显式要求本地执行时复用 `eucli-projects/fast-window-release-workflows`（`node <fast-window-release-workflows>/bin/fw-release.mjs app --core <release-workflows> ...`）。
