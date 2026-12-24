> 归属：[长期验证工具区](../README.md)

# verify-tool-plugin-update：工具与系统插件安装更新验证

在本地启动隔离的模拟官方发行索引与压缩包下载服务，并通过 `localinst` 拉起真实编译的 `eucli-box`，黑盒验证 AI 工具与系统插件的首次安装、目录隔离、升级切换、失败回滚与活动请求保护（当前商店成品验证面向 `windows-x64`）。

## 运行方式

```bash
# 默认全量验收模式（Windows）
go -C .dev-tools run ./general-verification-tools/verify-tool-plugin-update -root ..

# 体验链路模式
go -C .dev-tools run ./general-verification-tools/verify-tool-plugin-update -root .. -mode experience
```

## 参数

- `-root <dir>`：仓库根目录，默认 `.`；
- `-key <string>`：传给隔离实例的测试访问密钥，默认 `tool-plugin-update-key`；
- `-mode <default|experience>`：验证模式，默认 `default`。

## 验证覆盖

1. **首次安装与名册无关性**：未安装态查询、按索引首次安装 AI 工具与系统插件、验证官方索引中名册外发布物同样可直接安装；
2. **程序区与数据区隔离**：校验版本目录、`current.json`、插件清单与二进制落地在程序区，长期用户配置独立写入数据区；
3. **更新切换与失败保护**：常驻/按需插件托管与控制通道探针、版本升级、损坏包拒切换与回滚；
4. **活动请求与并发控制**：工具/插件存在在途活动请求时的更新阻止与取消边界，结束后回收实例并确认零污染。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-tool-plugin-update/main.go @ eb8155b46b2f -->
