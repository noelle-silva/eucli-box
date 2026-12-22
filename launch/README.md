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
- 开发装配脚本 `.dev-tools/dev-box/prepare-dev-box.ps1`（Windows）与 `.dev-tools/dev-box/prepare-dev-box.sh`（Linux）会把 `launch/launch.local.json` 同步到开发运行目录的程序旁边；本地没有这份文件时，会清掉旧副本。
- 正式发版打包绝不包含这份文件。

## 命令行与环境变量自由覆盖（零外部依赖隔离）

手工多开、AI 交互式排障或自动化验收无需修改任何代码或配置模板，也不依赖任何外部租约进程，直接通过命令行参数或环境变量按需覆盖以下共享资源（优先级：**命令行参数 > 环境变量 > `launch.local.json` > 默认值**）：

| 命令行参数 | 环境变量 | 作用 |
| --- | --- | --- |
| `-data-dir <abs>` | `EUCLI_BOX_DATA_DIR` | 指定当前实例独占的数据根目录（其下自动落 `data` 与 `data.lock`） |
| `-instance <name>` | `EUCLI_BOX_INSTANCE` | 指定实例标识（记录在启动日志 `launch instance: <name>` 中便于区分） |
| `-port <0..65535>` | `EUCLI_BOX_PORT` | 指定监听端口；传入 `0` 时由操作系统动态分配空闲端口（不回写 `0` 到 `service-profile.json`） |
| `-secret-key-path <abs>` | `EUCLI_BOX_SECRET_KEY_PATH` | 非 Windows 下指定本地加密主密钥文件路径；显式指定隔离 `-data-dir` 且未设该项时，默认自动收口到 `<dataDir>/secret.key`，避免触碰宿主机用户目录 |

示例：

```bash
# 同机直接拉起一个完全隔离的临时调试实例（随机空闲端口）
eucli-box -data-dir /tmp/box-debug-1 -instance debug-1 -port 0
```

完整隔离能力的回归校验由仓内自检器 `verify-isolation`（`eucli-run.json` 中的 `atom-verify-isolation`）负责，本机与 GitHub Actions 双平台 CI 共用同一入口。

<!-- edm-dep: launch/launch.example.json @ 4dbd26ba4783 -->
