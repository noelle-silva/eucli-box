> 归属：[长期验证工具区](../README.md)

# verify-dev-box：开发态业务端链路验证

通过仓内零外部依赖的 `localinst` 隔离会话编译并拉起当前源码的真实 `eucli-box` 实例，验证业务端冷启动后的基础对外契约与鉴权边界（Windows / Linux 通用，本机与双平台云端 CI 共用同一入口）。

## 运行方式

```bash
# 在仓库根目录运行
go -C .dev-tools run ./general-verification-tools/verify-dev-box -root ..

# 或使用平台脚本入口
.dev-tools\general-verification-tools\verify-dev-box\verify-dev-box.cmd
./.dev-tools/general-verification-tools/verify-dev-box/verify-dev-box.sh
```

## 参数

- `-root <dir>`：仓库根目录，默认 `.`；
- `-key <string>`：传给隔离实例的测试访问密钥，默认 `devbox-verify-key`。

## 验证覆盖

1. **业务端健康与版本**：核验服务就绪、发布资料与数据版本事实可读；
2. **安装来源按类独立可读**：核验各类发布物的安装来源接口独立返回合法状态；
3. **鉴权边界**：核验错误 Key 被明确拒绝，不泄漏内部数据；
4. **零污染回收**：停机后校验端口关闭、哨兵主目录全空与源码工作区零改动。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-dev-box/main.go @ eb8155b46b2f -->
