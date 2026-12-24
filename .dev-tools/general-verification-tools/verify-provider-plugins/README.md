> 归属：[长期验证工具区](../README.md)

# verify-provider-plugins：供应商插件全生命周期真机验证

跨平台（Windows / Linux）真机验收原子：在隔离临时目录现场编译确定性模拟供应商插件单文件二进制并打包为标准导入包，经仓内零外部依赖的 [localinst](../../common/README.md) 拉起真实 `eucli-box` 实例，端到端实测供应商插件全生命周期与零污染回收。

## 运行方式

```bash
# 在仓库根目录运行（Windows / Linux 通用）
go -C .dev-tools run ./general-verification-tools/verify-provider-plugins -root ..

# 或使用平台脚本入口
.dev-tools\general-verification-tools\verify-provider-plugins\verify-provider-plugins.cmd
./.dev-tools/general-verification-tools/verify-provider-plugins/verify-provider-plugins.sh
```

## 参数

- `-root <dir>`：仓库根目录，默认 `.`。

## 验证覆盖

1. **安装与注册**：通过 `POST /api/provider-plugins/import` 导入并安装模拟插件，校验 `--data-migration`、`hello/ready` 探活握手、安装终态、列表摘要与详情视图；
2. **输入边界与双实例隔离认证**：验证未知插件与非法配置枚举返回 `400` 快速失败；创建双实例插件供应商，验证 `auth_start → auth_poll → auth_status → auth_logout → 重登录` 全闭环及跨实例凭据严格物理隔离；
3. **模型发现与全链路对话调度**：验证 `POST /api/providers/{id}/models/refresh` 发现 `openai` + `anthropic_latest` 双协议模型，并通过真实 `eucli-box` 网关验证 OpenAI 非流式/流式、Anthropic 非流式/流式以及 `POST /api/runs` Agent Runtime 会话调度；
4. **启停与清理边界**：验证 `disable` 后刷新、认证与对话全部快速失败，`enable` 后自动恢复常驻进程，删除供应商后回读 `404` 且插件实例隔离目录彻底回收；
5. **停机与零污染收尾**：验证进程退出、端口关闭、哨兵主目录（`HOME` / `APPDATA`）零越界、仓库 `data/` 与源码工作区零改动。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-provider-plugins/main.go @ 2fdc572ade19 -->
