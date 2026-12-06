> 归属：[仓库总入口](../README.md)

# launch：启动配置

让同一个服务端在一台机器上同时跑多份、互不干扰。

## 文件

- `launch.example.json`：示例，进 git。花括号里的是占位，开分支时由 eucli-cf 替换成这个分支的值。
- `launch.local.json`：真正生效的那份，不进 git。开分支时自动生成；手工使用时把示例复制过来，把占位换成实际的值。

## 配置项

| 项 | 作用 | 不写时 |
|---|---|---|
| `instance` | 实例名，记录在启动日志中用于区分实例 | 无 |
| `dataDir` | 实例根目录（绝对路径），其下放 `data`（应用数据）与 `data.lock`（单实例数据锁） | 程序本体所在目录（或由 `EUCLI_BOX_DATA_DIR` 指定） |
| `port` | 网关监听端口（`1..=65535`）；填写时同步写入本实例数据目录的 `service-profile.json` | 不改服务画像，沿用已有画像或默认值 `8765` |

三项都可省略；整个文件不存在时，服务按默认方式启动，且绝不改动已有的 `service-profile.json`。

## 生效路径

- 服务端启动时只读可执行文件旁边的 `launch.local.json`，与从哪个工作目录启动无关。
- 开发装配脚本 `.dev-tools/dev-box/prepare-dev-box.ps1` 会把 `launch/launch.local.json` 同步到开发运行目录的程序旁边；本地没有这份文件时，会清掉旧副本。
- 正式发版打包绝不包含这份文件。

<!-- edm-dep: launch/launch.example.json @ ab341e5d3178 -->
