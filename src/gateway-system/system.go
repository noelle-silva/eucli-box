package gateway

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/installsource"
	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

type System interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
	Handler() http.Handler
	// Endpoint 返回已启动监听的实际入口地址（http://127.0.0.1:<port>）；
	// 未启动或地址无法解析时返回空字符串。
	Endpoint() string
	// LongTermHandler 返回长期端口使用的统一鉴权与业务处理入口：
	// 请求先经过长期 Key 核对，再进入正常业务路由。
	LongTermHandler() http.Handler
}

type RuntimeSystem interface {
	StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error)
	SubmitToolConfirmation(ctx context.Context, confirmation types.ToolConfirmation) error
	CancelRun(ctx context.Context, runID string) error
	GetRun(ctx context.Context, runID string) (types.RunState, error)
	ListActiveRuns(ctx context.Context) ([]types.RunState, error)
	ListAsyncToolTasks(ctx context.Context, query types.AsyncToolTaskQuery) ([]types.AsyncToolTask, error)
	Subscribe(ctx context.Context) (<-chan types.RunEvent, func(), error)
	LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error)
	SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error)
	LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error)
	SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error)
	LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error)
	SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error)
}

type RoleSystem interface {
	SaveRole(ctx context.Context, role types.Role) error
	LoadRole(ctx context.Context, roleID string) (types.Role, error)
	ListRoles(ctx context.Context) ([]types.RoleSummary, error)
	ReorderRoles(ctx context.Context, roleIDs []string) error
	DeleteRole(ctx context.Context, roleID string) error
	SaveRoleAvatar(ctx context.Context, roleID string, dataURL string) error
	LoadRoleAvatar(ctx context.Context, roleID string) (string, error)
	DeleteRoleAvatar(ctx context.Context, roleID string) error
}

type WorkspaceSystem interface {
	SaveWorkspace(ctx context.Context, workspace types.Workspace) error
	LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error)
	ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error)
	ReorderWorkspaces(ctx context.Context, workspaceIDs []string) error
	PreviewWorkspacePrompt(ctx context.Context, workspace types.Workspace) (string, error)
	DeleteWorkspace(ctx context.Context, workspaceID string) error
	SaveWorkspaceIcon(ctx context.Context, workspaceID string, content types.WorkspaceIconContent) error
	LoadWorkspaceIcon(ctx context.Context, workspaceID string) (types.WorkspaceIconContent, error)
	DeleteWorkspaceIcon(ctx context.Context, workspaceID string) error
}

type ProviderSystem interface {
	SaveProvider(ctx context.Context, provider types.Provider) error
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	ReorderProviders(ctx context.Context, providerIDs []string) error
	DeleteProvider(ctx context.Context, providerID string) error
	LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error)
	SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error)
	// RotationStrategies 返回模型组可选的策略清单：静态事实，无需 I/O。
	RotationStrategies() []types.RotationStrategyOption
	// Capabilities 返回服务端对外声明的能力清单（协议与思考档位）：静态事实，无需 I/O。
	Capabilities() types.Capabilities
	RefreshModels(ctx context.Context, providerID string) ([]types.ModelInfo, error)
}

type RequestRecordSystem interface {
	LoadRequestRecordConfig(ctx context.Context) (types.RequestRecordConfig, error)
	SaveRequestRecordConfig(ctx context.Context, config types.RequestRecordConfig) (types.RequestRecordConfig, error)
	ListRequestRecords(ctx context.Context) ([]types.RequestRecordSummary, error)
	LoadRequestRecord(ctx context.Context, recordID string) (types.RequestRecord, error)
}

type ToolSystem interface {
	SaveTool(ctx context.Context, tool types.ToolDefinition) error
	LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error)
	ListTools(ctx context.Context) ([]types.ToolSummary, error)
	ReorderTools(ctx context.Context, toolIDs []string) error
	SaveToolUserSettings(ctx context.Context, toolID string, settings types.ToolUserSettings) (types.ToolDefinition, error)
	LoadToolConfigFiles(ctx context.Context, toolID string) ([]types.ToolConfigFile, error)
	LoadToolWorkDirectoryConfig(ctx context.Context) (types.ToolWorkDirectoryConfig, error)
	SaveToolWorkDirectoryConfig(ctx context.Context, config types.ToolWorkDirectoryConfig) (types.ToolWorkDirectoryConfig, error)
	InstallTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error)
	ImportToolPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error)
	UpdateTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error)
	ToolInstallState(ctx context.Context, toolID string) (types.ArtifactInstallState, error)
	CancelToolOperation(ctx context.Context, toolID string) (types.ArtifactInstallState, error)
	ListToolOperations(ctx context.Context) ([]types.ArtifactInstallState, error)
	ToolActivity(ctx context.Context, toolID string) (types.ArtifactActivityState, error)
	StopToolExecution(ctx context.Context, toolID string) (types.ToolStopResult, error)
}

// SessionChangeSource 是存储层会话变更事件的唯一来源：
// 网关只订阅并原样转发，不筛选、不改写、不重组事件事实。
type SessionChangeSource interface {
	SubscribeSessionChanges(ctx context.Context) (<-chan types.SessionChangeEvent, func(), error)
}

type SessionSystem interface {
	CreateSession(ctx context.Context, roleID string, title string) (types.Session, error)
	CreateWorkspaceSession(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error)
	LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error)
	LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error)
	ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error)
	ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error)
	DeleteSession(ctx context.Context, roleID string, sessionID string) error
	DeleteWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) error
	UpdateSessionTitle(ctx context.Context, roleID string, sessionID string, title string) (types.Session, error)
	UpdateWorkspaceSessionTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error)
	UpdateSessionSettings(ctx context.Context, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateWorkspaceSessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateSessionHookPrompt(ctx context.Context, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error)
	UpdateWorkspaceSessionHookPrompt(ctx context.Context, workspaceID string, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error)
	UpdateSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error)
	UpdateWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error)
	DeleteSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteSessionMessageSubtree(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteWorkspaceSessionMessageSubtree(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error)
	LoadSessionAttachmentImage(ctx context.Context, relPath string) (string, error)
	LoadSessionFavorites(ctx context.Context) (types.SessionFavorites, error)
	SaveSessionFavorites(ctx context.Context, favorites types.SessionFavorites) (types.SessionFavorites, error)
	LoadSessionDesks(ctx context.Context) (types.SessionDesks, error)
	SaveSessionDesks(ctx context.Context, desks types.SessionDesks) (types.SessionDesks, error)
}

type StickerSystem interface {
	CreateStickerCategory(ctx context.Context, categoryName string) (types.StickerCategory, error)
	ListStickerCategories(ctx context.Context) ([]types.StickerCategorySummary, error)
	ReorderStickerCategories(ctx context.Context, names []string) error
	LoadStickerCategory(ctx context.Context, categoryName string) (types.StickerCategory, error)
	LoadStickerLibrary(ctx context.Context) (types.StickerLibrary, error)
	AddSticker(ctx context.Context, categoryName string, stickerName string, dataURL string) (types.StickerItem, error)
	ReorderStickers(ctx context.Context, categoryName string, names []string) error
	RenameSticker(ctx context.Context, categoryName string, oldStickerName string, newStickerName string) (types.StickerItem, error)
	DeleteSticker(ctx context.Context, categoryName string, stickerName string) error
	DeleteStickerCategory(ctx context.Context, categoryName string) error
	LoadStickerImage(ctx context.Context, relPath string) (string, error)
	LoadStickerNamingConfig(ctx context.Context) (types.StickerNamingConfig, error)
	SaveStickerNamingConfig(ctx context.Context, config types.StickerNamingConfig) (types.StickerNamingConfig, error)
	LoadMermaidFixConfig(ctx context.Context) (types.MermaidFixConfig, error)
	SaveMermaidFixConfig(ctx context.Context, config types.MermaidFixConfig) (types.MermaidFixConfig, error)
	LoadChatTitleNamingConfig(ctx context.Context) (types.ChatTitleNamingConfig, error)
	SaveChatTitleNamingConfig(ctx context.Context, config types.ChatTitleNamingConfig) (types.ChatTitleNamingConfig, error)
	LoadContextCompressionConfig(ctx context.Context) (types.ContextCompressionConfig, error)
	SaveContextCompressionConfig(ctx context.Context, config types.ContextCompressionConfig) (types.ContextCompressionConfig, error)
}

type HookPromptSystem interface {
	LoadHookPromptLibrary(ctx context.Context) (types.HookPromptLibrary, error)
	SaveHookPromptLibrary(ctx context.Context, library types.HookPromptLibrary) (types.HookPromptLibrary, error)
	ReorderHookPromptPresets(ctx context.Context, presetIDs []string) (types.HookPromptLibrary, error)
}

// PromptLibrarySystem 是提示词仓库的搬运接口：同一组动作吃三个作用域。
type PromptLibrarySystem interface {
	LoadPromptLibrary(ctx context.Context, scope string, ownerID string) (types.PromptLibrary, error)
	SavePromptLibrary(ctx context.Context, scope string, ownerID string, library types.PromptLibrary) (types.PromptLibrary, error)
	DeletePrompt(ctx context.Context, scope string, ownerID string, promptID string) (types.PromptLibrary, error)
}

// PromptFolderSystem 是提示词收藏夹的搬运接口：收藏夹是索引层，三个作用域各一份。
type PromptFolderSystem interface {
	LoadPromptFolders(ctx context.Context, scope string, ownerID string) (types.PromptFolderLibrary, error)
	SavePromptFolders(ctx context.Context, scope string, ownerID string, library types.PromptFolderLibrary) (types.PromptFolderLibrary, error)
	DeletePromptFolder(ctx context.Context, scope string, ownerID string, folderID string) (types.PromptFolderLibrary, error)
	RenamePromptFolder(ctx context.Context, scope string, ownerID string, folderID string, name string) (types.PromptFolderLibrary, error)
	ReorderPromptFolderEntries(ctx context.Context, scope string, ownerID string, parentID string, entryOrder []string) (types.PromptFolderLibrary, error)
	AddPromptToFolder(ctx context.Context, scope string, ownerID string, folderID string, promptID string) (types.PromptFolderLibrary, error)
	RemovePromptFromFolder(ctx context.Context, scope string, ownerID string, folderID string, promptID string) (types.PromptFolderLibrary, error)
	MovePromptFolder(ctx context.Context, scope string, ownerID string, folderID string, fromParentID string, toParentID string) (types.PromptFolderLibrary, error)
	AddFolderToFolder(ctx context.Context, scope string, ownerID string, folderID string, parentID string) (types.PromptFolderLibrary, error)
	RemoveFolderFromParent(ctx context.Context, scope string, ownerID string, folderID string, parentID string) (types.PromptFolderLibrary, error)
	MovePromptToFolder(ctx context.Context, scope string, ownerID string, promptID string, fromFolderID string, toFolderID string) (types.PromptFolderLibrary, error)
}

// TaskTreeSystem 是任务树的搬运接口：只有角色与工作区两个作用域，各自一棵树。
type TaskTreeSystem interface {
	LoadTaskTree(ctx context.Context, scope string, ownerID string) (types.TaskTree, error)
	SaveTaskTree(ctx context.Context, scope string, ownerID string, tree types.TaskTree) (types.TaskTree, error)
	CreateTaskNode(ctx context.Context, scope string, ownerID string, parentID string, node types.TaskNode) (types.TaskTree, error)
	DeleteTaskNode(ctx context.Context, scope string, ownerID string, taskID string) (types.TaskTree, error)
	MoveTaskNode(ctx context.Context, scope string, ownerID string, taskID string, toParentID string) (types.TaskTree, error)
	ReorderTaskChildren(ctx context.Context, scope string, ownerID string, parentID string, taskIDs []string) (types.TaskTree, error)
}

type PlaceholderSystem interface {
	LoadPlaceholderLibrary(ctx context.Context) (types.PlaceholderLibrary, error)
	SavePlaceholderLibrary(ctx context.Context, library types.PlaceholderLibrary) (types.PlaceholderLibrary, error)
	ReorderPlaceholders(ctx context.Context, names []string) (types.PlaceholderLibrary, error)
	ResolveText(ctx context.Context, text string) (types.PlaceholderResolveResult, error)
	Problems(ctx context.Context) ([]types.PlaceholderProblem, error)
	DependencyTree(ctx context.Context, name string) (types.PlaceholderDependencyNode, error)
}

type SystemPluginSystem interface {
	ListPlugins(ctx context.Context) ([]types.SystemPluginSummary, error)
	ReorderPlugins(ctx context.Context, pluginIDs []string) error
	LoadPlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error)
	SavePluginUserConfig(ctx context.Context, pluginID string, config types.SystemPluginUserConfig) (types.SystemPluginView, error)
	EnablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error)
	DisablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error)
	AvailablePlaceholderInterfaces(ctx context.Context, library types.PlaceholderLibrary) ([]types.SystemPluginAvailablePlaceholderInterface, error)
	CreatePlaceholderFromInterface(ctx context.Context, library types.PlaceholderLibrary, pluginID string, interfaceID string) (types.PlaceholderLibrary, error)
	InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error)
	UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error)
	PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error)
}

type ProviderPluginSystem interface {
	ListPlugins(ctx context.Context) ([]types.ProviderPluginSummary, error)
	ReorderPlugins(ctx context.Context, pluginIDs []string) error
	LoadPlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	EnablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	DisablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	StartAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthStartRequest) (types.ProviderPluginAuthResult, error)
	PollAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthPollRequest) (types.ProviderPluginAuthResult, error)
	AuthStatus(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) (types.ProviderPluginAuthStatus, error)
	LogoutAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) error
	InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error)
	UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error)
	PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error)
}

type AIAssistSystem interface {
	GenerateStickerName(ctx context.Context, request types.StickerNameRequest) (types.StickerNameResult, error)
	GenerateChatTitle(ctx context.Context, request types.ChatTitleRequest) (types.ChatTitleResult, error)
	FixMermaidInMessage(ctx context.Context, request types.MermaidFixRequest) (types.MermaidFixResult, error)
}

// ReleaseSourceSystem 是发行来源的网关视图：按需读取已装事实与候选事实。
type ReleaseSourceSystem interface {
	ListInstallations(ctx context.Context) (types.ArtifactInstallationList, error)
	ListCandidates(ctx context.Context, kind string) (types.ArtifactCandidateList, error)
}

// InstallSourceSystem 是某类别安装来源状态的网关视图：来源选择与来源注册表的读写。
// Problem 非空表示该类别来源配置不可用，读取接口照常应答并携带原因，写入接口可完成重建。
type InstallSourceSystem interface {
	CurrentSource() string
	Problem() string
	SetSource(ctx context.Context, source string) (string, error)

	Sources() []installsource.Source
	AddSource(ctx context.Context, source installsource.Source) ([]installsource.Source, error)
	UpdateSource(ctx context.Context, name string, patch installsource.SourcePatch) ([]installsource.Source, error)
	RemoveSource(ctx context.Context, name string) ([]installsource.Source, error)

	Shelves() []installsource.Shelf
	AddShelf(ctx context.Context, name string, path string) ([]installsource.Shelf, error)
	UpdateShelf(ctx context.Context, name string, newName *string, newPath *string) ([]installsource.Shelf, error)
	RemoveShelf(ctx context.Context, name string) ([]installsource.Shelf, error)
}

// installSourceFor 按发布物类别取来源状态视图；未装配或未知类别时返回 false。
func (s *system) installSourceFor(kind string) (InstallSourceSystem, bool) {
	if s.config.InstallSources == nil {
		return nil, false
	}
	source, ok := s.config.InstallSources[strings.TrimSpace(kind)]
	return source, ok && source != nil
}

// RelaySystem 是 API 中转子系统（api-relay-system）的网关视图：
// 网关只负责鉴权隔离与路由接线，协议转换与模型调度全部归中转子系统。
type RelaySystem interface {
	HandleListModels(w http.ResponseWriter, r *http.Request)
	HandleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request)
	HandleAnthropicMessages(w http.ResponseWriter, r *http.Request)
}

// ACPSystem 是 ACP 兼容子系统（acp-system）的网关视图：
// 网关只负责业务身份鉴权、长期连接托管与 WebSocket 升级，协议处理全部归 ACP 子系统。
type ACPSystem interface {
	ServeWebSocket(ctx context.Context, conn *websocket.Conn) error
}

// AccessSystem 是业务端长期访问能力的网关视图：
// 长期端口与长期 Key 的 CRUD 以及长期 Key 核对；API 中转密钥的 CRUD 与核对。
type AccessSystem interface {
	ListPorts(ctx context.Context) ([]types.PersistentPort, error)
	AddPort(ctx context.Context, name string, port int) (types.PersistentPort, error)
	EnablePort(ctx context.Context, id string) (types.PersistentPort, error)
	DisablePort(ctx context.Context, id string) (types.PersistentPort, error)
	DeletePort(ctx context.Context, id string) error

	ListKeys(ctx context.Context) ([]types.PersistentKeyView, error)
	CreateKey(ctx context.Context, name string, expiresAt *string) (types.PersistentKeyCreated, error)
	RevealKey(ctx context.Context, id string) (string, error)
	SetKeyEnabled(ctx context.Context, id string, enabled bool) error
	SetKeyExpiration(ctx context.Context, id string, expiresAt *string) error
	DeleteKey(ctx context.Context, id string) error

	VerifyKey(ctx context.Context, providedKey string) types.PersistentKeyVerifyResult
	RegisterConnection(keyID string, closer interface{ Close() error })
	UnregisterConnection(keyID string, closer interface{ Close() error })

	ListRelayKeys(ctx context.Context) ([]types.RelayKeyView, error)
	CreateRelayKey(ctx context.Context, name string, expiresAt *string) (types.RelayKeyCreated, error)
	RevealRelayKey(ctx context.Context, id string) (string, error)
	SetRelayKeyEnabled(ctx context.Context, id string, enabled bool) error
	SetRelayKeyExpiration(ctx context.Context, id string, expiresAt *string) error
	DeleteRelayKey(ctx context.Context, id string) error
	VerifyRelayKey(ctx context.Context, providedKey string) types.RelayKeyVerifyResult
	RegisterRelayConnection(keyID string, closer interface{ Close() error })
	UnregisterRelayConnection(keyID string, closer interface{ Close() error })
}

type Config struct {
	Addr            string
	Key             string
	BoxVersion      string
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	Access          AccessSystem
	Relay           RelaySystem
	ACP             ACPSystem
	ProviderPlugins ProviderPluginSystem
	InstallSources  map[string]InstallSourceSystem
	SessionChanges  SessionChangeSource
}

type system struct {
	config          Config
	boxRelease      types.EucliBoxRelease
	runtime         RuntimeSystem
	roles           RoleSystem
	workspaces      WorkspaceSystem
	providers       ProviderSystem
	tools           ToolSystem
	sessions        SessionSystem
	stickers        StickerSystem
	hooks           HookPromptSystem
	placeholders    PlaceholderSystem
	systemPlugins   SystemPluginSystem
	providerPlugins ProviderPluginSystem
	assist          AIAssistSystem
	releaseSource  ReleaseSourceSystem
	requestRecords RequestRecordSystem
	sessionChanges SessionChangeSource
	access         AccessSystem
	relay          RelaySystem
	acp            ACPSystem
	mux            *http.ServeMux
	server         *http.Server
	upgrader       websocket.Upgrader
	endpoint       string

	wsMu        sync.Mutex
	connections map[*websocket.Conn]struct{}

	promptLibraries PromptLibrarySystem
	promptFolders   PromptFolderSystem
	taskTrees       TaskTreeSystem
}

func NewSystem(config Config, runtime RuntimeSystem, roles RoleSystem, workspaces WorkspaceSystem, providers ProviderSystem, tools ToolSystem, sessions SessionSystem, stickers StickerSystem, hooks HookPromptSystem, placeholders PlaceholderSystem, systemPlugins SystemPluginSystem, assist AIAssistSystem, releaseSource ReleaseSourceSystem, requestRecords RequestRecordSystem, promptLibraries PromptLibrarySystem, promptFolders PromptFolderSystem, taskTrees TaskTreeSystem) (System, error) {
	if runtime == nil {
		return nil, gatewayInvalid("runtime system dependency is required", nil)
	}
	if roles == nil {
		return nil, gatewayInvalid("role system dependency is required", nil)
	}
	if workspaces == nil {
		return nil, gatewayInvalid("workspace system dependency is required", nil)
	}
	if providers == nil {
		return nil, gatewayInvalid("provider system dependency is required", nil)
	}
	if tools == nil {
		return nil, gatewayInvalid("tool system dependency is required", nil)
	}
	if sessions == nil {
		return nil, gatewayInvalid("session system dependency is required", nil)
	}
	if stickers == nil {
		return nil, gatewayInvalid("sticker system dependency is required", nil)
	}
	if hooks == nil {
		return nil, gatewayInvalid("hook prompt system dependency is required", nil)
	}
	if placeholders == nil {
		return nil, gatewayInvalid("placeholder system dependency is required", nil)
	}
	if systemPlugins == nil {
		return nil, gatewayInvalid("system plugin system dependency is required", nil)
	}
	if assist == nil {
		return nil, gatewayInvalid("ai assist system dependency is required", nil)
	}
	if releaseSource == nil {
		return nil, gatewayInvalid("release source system dependency is required", nil)
	}
	if requestRecords == nil {
		return nil, gatewayInvalid("request record system dependency is required", nil)
	}
	if promptLibraries == nil {
		return nil, gatewayInvalid("prompt library system dependency is required", nil)
	}
	if promptFolders == nil {
		return nil, gatewayInvalid("prompt folder system dependency is required", nil)
	}
	if taskTrees == nil {
		return nil, gatewayInvalid("task tree system dependency is required", nil)
	}
	if config.SessionChanges == nil {
		return nil, gatewayInvalid("session change source dependency is required", nil)
	}
	if strings.TrimSpace(config.Addr) == "" {
		return nil, gatewayInvalid("gateway listen address is required", nil)
	}
	if config.ReadTimeout == 0 {
		config.ReadTimeout = 15 * time.Second
	}
	if config.WriteTimeout == 0 {
		config.WriteTimeout = 60 * time.Second
	}
	if config.ReadTimeout < 0 || config.WriteTimeout < 0 {
		return nil, gatewayInvalid("server timeouts cannot be negative", nil)
	}
	boxVersion := strings.TrimSpace(config.BoxVersion)
	if boxVersion == "" {
		release, err := boxrelease.Load()
		if err != nil {
			return nil, gatewayDependencyFailed("eucli-box 发布资料无效", err)
		}
		boxVersion = release.Version
	}
	if err := release.ValidateVersion(boxVersion); err != nil {
		return nil, gatewayInvalid("eucli-box 版本无效", err)
	}
	boxRelease, err := boxrelease.Load()
	if err != nil {
		return nil, gatewayDependencyFailed("eucli-box 发布资料无效", err)
	}
	boxRelease.Version = boxVersion
	s := &system{
		config:         config,
		boxRelease:     boxRelease,
		runtime:        runtime,
		roles:          roles,
		workspaces:     workspaces,
		providers:      providers,
		tools:          tools,
		sessions:       sessions,
		stickers:       stickers,
		hooks:          hooks,
		assist:         assist,
		releaseSource:  releaseSource,
		requestRecords: requestRecords,
		sessionChanges: config.SessionChanges,
		placeholders:    placeholders,
		systemPlugins:   systemPlugins,
		providerPlugins: config.ProviderPlugins,
		access:          config.Access,
		relay:          config.Relay,
		acp:            config.ACP,
		mux:            http.NewServeMux(),
		upgrader:       websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }},
		connections:    map[*websocket.Conn]struct{}{},

		promptLibraries: promptLibraries,
		promptFolders:   promptFolders,
		taskTrees:       taskTrees,
	}
	s.registerRoutes()
	s.server = &http.Server{Addr: config.Addr, Handler: s.mux, ReadTimeout: config.ReadTimeout, WriteTimeout: config.WriteTimeout}
	return s, nil
}

func (s *system) Handler() http.Handler {
	return s.mux
}

// LongTermHandler 供长期端口连接转发使用。
// 业务路径使用长期 Key 鉴权包装；中转路径由路由自身的 relayAuthWrap 仅使用中转专用 Key 鉴权，
// 实现业务 Key 与中转 Key 的双向严格隔离。
func (s *system) LongTermHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isRelayPath(r.URL.Path) {
			// 中转路径由路由自身的 relayAuthWrap 仅使用中转专用 Key 鉴权，
			// 不走业务长期 Key 鉴权，实现业务 Key 与中转 Key 的双向严格隔离。
			s.mux.ServeHTTP(w, r)
			return
		}
		s.longTermAuthWrap(s.mux.ServeHTTP)(w, r)
	})
}
