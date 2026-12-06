> 归属：[仓库总入口](../README.md)

# tools：AI 工具区

本目录存放 `eucli-box` 全部独立 AI 工具源码，一个工具一个文件夹，彼此之间及与主内核之间零共享代码底座。

## 已入住 AI 工具

| 工具 | 干嘛的 | 什么时候必读 |
| --- | --- | --- |
| [ai-image](ai-image/README.md) | 多运营商 AI 绘图工具（支持参考图与结果挂回会话） | 修改或排查 AI 绘图工具时 |
| [context7](context7/README.md) | Context7 文档查询工具 | 修改或排查文档查询工具时 |
| [everything](everything/README.md) | 本机文件极速搜索工具 | 修改或排查 Everything 搜索工具时 |
| [file_editor](file_editor/README.md) | 受限文本文件写入、精确替换与结构化补丁编辑工具 | 修改或排查文件编辑工具时 |
| [file_reader](file_reader/README.md) | 只读文本文件查看、目录列举、通配与正则搜索工具 | 修改或排查文件读取工具时 |
| [hypercortex_reader](hypercortex_reader/README.md) | HyperCortex 知识库只读访问工具 | 修改或排查知识库只读工具时 |
| [hypercortex_writer](hypercortex_writer/README.md) | HyperCortex 知识库写入与收藏夹管理工具 | 修改或排查知识库写入工具时 |
| [image_reader](image_reader/README.md) | 从文件系统读取并按需压缩本地图片加载进会话 | 修改或排查本地读图工具时 |
| [session_image](session_image/README.md) | 按 ID 引用当前会话已有图片 | 修改或排查会话图片工具时 |
| [shell_command](shell_command/README.md) | 本地一次性命令执行工具（含多终端提供方） | 修改或排查命令执行工具时 |
| [subagent](subagent/README.md) | 向指定角色发送消息并取回回复的子代理工具 | 修改或排查子代理工具时 |
| [web_fetch](web_fetch/README.md) | 网页内容抓取工具 | 修改或排查网页抓取工具时 |
| [web_search](web_search/README.md) | 统一网络搜索工具 | 修改或排查网络搜索工具时 |
| [zhihu_search](zhihu_search/README.md) | 知乎开放平台搜索工具 | 修改或排查知乎搜索工具时 |
| [_tool_template](_tool_template/README.md) | 新 AI 工具公共底座模板（配合 `eucli-tool-scaffold`） | 新建 AI 工具或升级工具公共底座时 |

## 构建与本地铺货

进入任意工具目录执行一条命令，即可按该目录的 `tool.json` 构建成品并铺入本地开发货架（`.dev-workspace/.dev-tools-runtime/eucli-store-sync/output/ai-tools`）：

```powershell
cd tools/file_reader
go run devtools/build
go run devtools/build -version 0.2.0.9   # 显式固定四段开发版本
```

底层构建入口见 [.dev-tools/build/README.md](../.dev-tools/build/README.md) 与 [.dev-tools/eucli-store-sync/README.md](../.dev-tools/eucli-store-sync/README.md)。
