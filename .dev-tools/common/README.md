> 归属：[开发工具区](../README.md)

# common：工具族共享区

存放多个开发工具共用的私有辅助代码与规则模块，**产品源码不依赖本目录**；与产品共享的公共约定只存在主仓库 `pkg/*` 一份，不在此复制。

## 共享包概览

- `toolkit/`：通用运行路径、命令与文件辅助
- `localinst/`：零外部依赖的仓内隔离实例管理底座，负责临时编译当前源码业务端、分配独立数据目录与空闲端口、注入哨兵主目录环境变量、托管进程启停与重启，并在停机后校验零越界与零污染
- `artifactdiscovery/`、`releaseartifact/`、`releaseasset/`、`releasecredentials/`、`releaseops/`、`releasepublish/`：打包、资产准备、凭据与发布链路共用模块
- `releaseverify/`：仅服务发布构建与复核，提供 `VerifyReleaseBuild` 与 `VerifyReleasePublish` 的 `preflight` / `remote` 模式

## 随包终端说明模板（`releaseasset/notices/`）

打包随包资产时引用的终端说明文本：

| 文档 | 干嘛的 | 什么时候必读 |
| --- | --- | --- |
| [git-bash.md](releaseasset/notices/git-bash.md) | Git Bash 随包说明 | 调整随包 Git Bash 提示内容时 |
| [nushell.md](releaseasset/notices/nushell.md) | Nushell 随包说明 | 调整随包 Nushell 提示内容时 |
| [powershell.md](releaseasset/notices/powershell.md) | PowerShell 随包说明 | 调整随包 PowerShell 提示内容时 |
