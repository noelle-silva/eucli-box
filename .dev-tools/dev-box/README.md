> 归属：[开发工具区](../README.md)

# dev-box：本地开发盒子

编译当前源码的 `eucli-box` 业务端、同步本分支启动配置、以普通模式拉起服务并输出连接信息。

## 核心调用方式

Windows：

```powershell
.dev-tools\dev-box\run-dev-box.cmd      # 装配并直接运行
.dev-tools\dev-box\prepare-dev-box.cmd  # 仅编译并装配开发目录
.dev-tools\dev-box\start-dev-box.cmd    # 启动已装配的开发目录
```

Linux：

```bash
./.dev-tools/dev-box/run-dev-box.sh      # 装配并直接运行
./.dev-tools/dev-box/prepare-dev-box.sh  # 仅编译并装配开发目录
./.dev-tools/dev-box/start-dev-box.sh    # 启动已装配的开发目录
```

## 读写边界与产物落点

- 同步 `launch/launch.local.json` 到开发运行目录下的程序本体旁边（本地不存在时清理旧副本，详见 [launch/README.md](../../launch/README.md)）。
- 产物与运行现场落位于开发运行区，不向源码目录写入运行资料。

## 自测

可由 [general-verification-tools](../general-verification-tools/README.md) 中的 `verify-dev-box` 验证全链路。
