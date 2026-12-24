> 归属：[长期验证工具区](../README.md)

# verify-background-access：后台运行与长期访问验证

通过仓内零外部依赖的 `localinst` 隔离会话编译并拉起真实 `eucli-box` 实例，黑盒验证长期访问端口、长期 Key 生命周期与权限边界（Windows / Linux 通用，本机与双平台云端 CI 共用同一入口）。

## 运行方式

```bash
# 默认全量验收模式
go -C .dev-tools run ./general-verification-tools/verify-background-access -root ..

# 体验链路模式（快速创建 Key 并启用长期端口）
go -C .dev-tools run ./general-verification-tools/verify-background-access -root .. -mode experience
```

## 参数

- `-root <dir>`：仓库根目录，默认 `.`；
- `-key <string>`：传给隔离实例的直连管理测试密钥，默认 `background-access-fixed-key`；
- `-mode <default|experience>`：验证模式，默认 `default`。

## 验证覆盖

1. **初始与防误开护栏**：长期端口列表初始为空；无有效 Key 时拒绝启用长期端口；
2. **长期 Key 全生命周期**：创建并返回明文、查看复制完整 Key、长期 Key 鉴权通过、错误 Key 拒绝、停用后立即失效、重新启用并设置有效期、删除后鉴权失效；
3. **权限隔离与边界**：长期 Key 无权管理访问控制设置；业务端信息接口可用且已移除与客户端耦合的远程关闭接口；
4. **端口启停与零污染回收**：启用长期端口实际开放监听，停用与删除端口后正确关闭，结束后校验零越界与零污染。

<!-- edm-dep: .dev-tools/general-verification-tools/verify-background-access/main.go @ eb8155b46b2f -->
