> 归属：[开发工具区](../README.md)

# general-verification-tools

长期验证工具区：不随单次任务归档的长期验证工具统一存放于此，一个工具一个子文件夹。

- 运行本体、工作目录与验证产物统一落位于 `.dev-workspace/.dev-tools-runtime/`，不污染主仓源码或产品运行区；
- 公共辅助逻辑复用 [.dev-tools/common/](../common/README.md)。

## 当前入住工具

- `verify-background-access`：后台运行与业务端访问设置验证。
- `verify-command-execution-limit-protection`：命令执行时限保护验证。
- `verify-data-migration`：数据迁移验证。
- `verify-dev-box`：开发态业务端链路验证。
- `verify-release-build`：正式成品构建验证。
- `verify-release-publish`：发布预检与远端成品复核。
- `verify-tool-plugin-update`：工具与插件首次安装和手动更新验证。
- `verify-tool-import-boundary`：导入边界验证（AI 工具与系统插件仅引用自身目录内代码）。
