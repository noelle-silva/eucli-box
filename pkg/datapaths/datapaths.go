// Package datapaths 是业务端数据目录布局的单一事实源。
// 数据区的一切目录层级、相对位置与关键文件在此集中声明和计算，
// 任何系统都通过本包获取路径，不自行拼接数据区路径。
package datapaths

import (
	"path/filepath"

	"eucli-box/pkg/types"
)

// 数据区相对路径常量（一律以 / 分隔，基准为数据根目录）。
// 目录与文件的事实命名只在出现于本列表。
const (
	RelMetaDir                 = ".meta"
	RelAccessDir               = ".meta/access"
	RelVersionFile             = ".meta/version.json"
	RelServiceProfileFile      = "service-profile.json"
	RelPlaceholdersFile        = ".meta/placeholders.json"
	RelInstallSourceToolFile           = ".meta/install-source-tool.json"
	RelInstallSourcePluginFile         = ".meta/install-source-plugin.json"
	RelInstallSourceProviderPluginFile = ".meta/install-source-provider-plugin.json"
	RelStickerNamingFile       = ".meta/sticker-naming.json"
	RelMermaidFixFile          = ".meta/mermaid-fix.json"
	RelChatTitleNamingFile     = ".meta/chat-title-naming.json"
	RelContextCompressionFile  = ".meta/context-compression.json"
	RelModelRequestFile        = ".meta/model-request.json"
	RelConversationImageFile   = ".meta/conversation-image.json"
	RelToolAutoAsyncFile       = ".meta/tool-auto-async.json"
	RelToolParallelLimitFile   = ".meta/tool-parallel-limit.json"
	RelToolWorkDirectoryFile   = ".meta/tool-work-directory.json"
	RelModelGroupsFile         = ".meta/model-groups.json"
	RelHookPromptsFile         = ".meta/hook-prompts.json"
	RelRequestRecordFile       = ".meta/request-record.json"
	RelSessionsDir             = "sessions"
	RelSessionRolesDir         = "sessions/roles"
	RelSessionWorkspacesDir    = "sessions/workspaces"
	RelRolesDir                = "roles"
	RelWorkspacesDir           = "workspaces"
	RelProvidersDir            = "providers"
	RelStickersDir             = "stickers"
	RelRecycleDir              = "recycle"
	RelRequestRecordsDir       = "request-records"
	RelToolDataDir             = "tool-data"
	RelToolBodiesDir           = "tool-bodies"
	RelSystemPluginsDataDir   = "system-plugins-data"
	RelProviderPluginsDataDir = "provider-plugins-data"
)

// 提示词仓库与收藏夹的文件名：一个作用域各一份，作用域目录由数据存储层解析。
const (
	RelPromptLibraryFile = "prompt-library.json"
	RelPromptFoldersFile = "prompt-folders.json"
)

// 任务树的文件名：角色与工作区各一份，作用域目录由数据存储层解析。
const RelTaskTreeFile = "task-tree.json"

// Join 以数据根目录为基准合并相对路径。
func Join(root string, rel string) string {
	return filepath.Join(root, filepath.FromSlash(rel))
}

// MetaDir 返回数据区系统管理目录（hidden、置顶）。
func MetaDir(root string) string {
	return Join(root, RelMetaDir)
}

// AccessDir 返回访问控制数据目录。
func AccessDir(root string) string {
	return Join(root, RelAccessDir)
}

// ToolDataDir 返回工具数据目录。
func ToolDataDir(root string) string {
	return Join(root, RelToolDataDir)
}

// ToolBodiesDir 返回工具程序内置落点（非托管形态下位于数据区内）。
func ToolBodiesDir(root string) string {
	return Join(root, RelToolBodiesDir)
}

// SystemPluginsDataDir 返回系统插件数据目录。
func SystemPluginsDataDir(root string) string {
	return Join(root, RelSystemPluginsDataDir)
}

// ProviderPluginsDataDir 返回供应商插件数据目录。
func ProviderPluginsDataDir(root string) string {
	return Join(root, RelProviderPluginsDataDir)
}

// SessionsDir 返回会话存储根目录。
func SessionsDir(root string) string {
	return Join(root, RelSessionsDir)
}

// VersionFile 返回数据版本事实文件。
func VersionFile(root string) string {
	return Join(root, RelVersionFile)
}

// ServiceProfileFile 返回启动配置画像文件（公开契约，平台按固定读法查看与编辑）。
func ServiceProfileFile(root string) string {
	return Join(root, RelServiceProfileFile)
}

// PlaceholdersFile 返回占位符库文件。
func PlaceholdersFile(root string) string {
	return Join(root, RelPlaceholdersFile)
}

// InstallSourceFile 返回某类别安装来源状态文件；未知类别返回空字符串。
func InstallSourceFile(root string, kind string) string {
	switch kind {
	case types.ReleaseArtifactKindTool:
		return Join(root, RelInstallSourceToolFile)
	case types.ReleaseArtifactKindPlugin:
		return Join(root, RelInstallSourcePluginFile)
	case types.ReleaseArtifactKindProviderPlugin:
		return Join(root, RelInstallSourceProviderPluginFile)
	default:
		return ""
	}
}

// StickerNamingFile 返回贴纸命名配置文件。
func StickerNamingFile(root string) string {
	return Join(root, RelStickerNamingFile)
}

// MermaidFixFile 返回 Mermaid 修复配置文件。
func MermaidFixFile(root string) string {
	return Join(root, RelMermaidFixFile)
}

// ChatTitleNamingFile 返回聊天标题命名配置文件。
func ChatTitleNamingFile(root string) string {
	return Join(root, RelChatTitleNamingFile)
}

// ContextCompressionFile 返回上下文压缩配置文件。
func ContextCompressionFile(root string) string {
	return Join(root, RelContextCompressionFile)
}

// ModelRequestFile 返回模型请求配置文件。
func ModelRequestFile(root string) string {
	return Join(root, RelModelRequestFile)
}

// ConversationImageFile 返回会话图片机制配置文件。
func ConversationImageFile(root string) string {
	return Join(root, RelConversationImageFile)
}

// ToolWorkDirectoryFile 返回工具默认工作目录配置文件。
func ToolWorkDirectoryFile(root string) string {
	return Join(root, RelToolWorkDirectoryFile)
}

// ToolAutoAsyncFile 返回同步工具自动转异步配置文件。
func ToolAutoAsyncFile(root string) string {
	return Join(root, RelToolAutoAsyncFile)
}

// ToolParallelLimitFile 返回工具并行调用上限配置文件。
func ToolParallelLimitFile(root string) string {
	return Join(root, RelToolParallelLimitFile)
}

// ModelGroupsFile 返回模型组配置文件。
func ModelGroupsFile(root string) string {
	return Join(root, RelModelGroupsFile)
}

// HookPromptsFile 返回 Hook 提示词库文件。
func HookPromptsFile(root string) string {
	return Join(root, RelHookPromptsFile)
}

// RequestRecordFile 返回模型请求记录配置文件。
func RequestRecordFile(root string) string {
	return Join(root, RelRequestRecordFile)
}

// RequestRecordsDir 返回模型请求记录数据目录。
func RequestRecordsDir(root string) string {
	return Join(root, RelRequestRecordsDir)
}

// SessionRolesDir 返回角色会话存储目录。
func SessionRolesDir(root string) string {
	return Join(root, RelSessionRolesDir)
}

// SessionWorkspacesDir 返回工作区会话存储目录。
func SessionWorkspacesDir(root string) string {
	return Join(root, RelSessionWorkspacesDir)
}
