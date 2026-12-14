package datastorage

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"

	"eucli-box/pkg/installsource"
	"eucli-box/pkg/types"
)

type System interface {
	Initialize(ctx context.Context) error

	CreateSession(ctx context.Context, roleID string, title string) (types.Session, error)
	CreateGroupSession(ctx context.Context, groupID string, title string) (types.Session, error)
	CreateWorkspaceSession(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error)
	SubscribeSessionChanges(ctx context.Context) (<-chan types.SessionChangeEvent, func(), error)
	SaveSession(ctx context.Context, session types.Session) error
	SaveSessionMessages(ctx context.Context, save types.SessionMessageSave) error
	ClaimAsyncToolResult(ctx context.Context, session types.Session, taskID string, runID string) (bool, error)
	ReleaseAsyncToolResultClaim(ctx context.Context, session types.Session, taskID string, runID string) error
	LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error)
	LoadGroupSession(ctx context.Context, groupID string, sessionID string) (types.Session, error)
	LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error)
	ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error)
	ListGroupSessions(ctx context.Context, groupID string) ([]types.SessionSummary, error)
	ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error)
	DeleteSession(ctx context.Context, roleID string, sessionID string) error
	DeleteGroupSession(ctx context.Context, groupID string, sessionID string) error
	DeleteWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) error
	UpdateSessionTitle(ctx context.Context, roleID string, sessionID string, title string) (types.Session, error)
	UpdateGroupSessionTitle(ctx context.Context, groupID string, sessionID string, title string) (types.Session, error)
	UpdateWorkspaceSessionTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error)
	UpdateSessionSettings(ctx context.Context, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateGroupSessionSettings(ctx context.Context, groupID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateWorkspaceSessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error)
	UpdateSessionHookPrompt(ctx context.Context, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error)
	UpdateGroupSessionHookPrompt(ctx context.Context, groupID string, sessionID string, selection types.HookPromptSelection) (types.Session, error)
	UpdateWorkspaceSessionHookPrompt(ctx context.Context, workspaceID string, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error)
	UpdateSessionToolAuthorization(ctx context.Context, roleID string, sessionID string, toolID string, authorized bool) (types.Session, error)
	UpdateGroupSessionToolAuthorization(ctx context.Context, groupID string, sessionID string, toolID string, authorized bool) (types.Session, error)
	UpdateWorkspaceSessionToolAuthorization(ctx context.Context, workspaceID string, roleID string, sessionID string, toolID string, authorized bool) (types.Session, error)
	UpdateSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error)
	UpdateGroupSessionMessage(ctx context.Context, groupID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error)
	UpdateWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error)
	DeleteSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteGroupSessionMessage(ctx context.Context, groupID string, sessionID string, messageID string) (types.Session, error)
	DeleteWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteSessionMessageSubtree(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error)
	DeleteGroupSessionMessageSubtree(ctx context.Context, groupID string, sessionID string, messageID string) (types.Session, error)
	DeleteWorkspaceSessionMessageSubtree(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error)
	SaveSessionMessageAttachment(ctx context.Context, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	SaveGroupSessionMessageAttachment(ctx context.Context, groupID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	SaveWorkspaceSessionMessageAttachment(ctx context.Context, workspaceID string, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	LoadSessionAttachmentImage(ctx context.Context, relPath string) (string, error)
	LoadSessionAttachmentPreviewImage(ctx context.Context, relPath string) (string, error)
	LoadSessionFavorites(ctx context.Context) (types.SessionFavorites, error)
	SaveSessionFavorites(ctx context.Context, favorites types.SessionFavorites) (types.SessionFavorites, error)
	LoadSessionDesks(ctx context.Context) (types.SessionDesks, error)
	SaveSessionDesks(ctx context.Context, desks types.SessionDesks) (types.SessionDesks, error)
	LoadHookPromptLibrary(ctx context.Context) (types.HookPromptLibrary, error)
	SaveHookPromptLibrary(ctx context.Context, library types.HookPromptLibrary) (types.HookPromptLibrary, error)
	ReorderHookPromptPresets(ctx context.Context, presetIDs []string) (types.HookPromptLibrary, error)

	LoadPromptLibrary(ctx context.Context, scope string, ownerID string) (types.PromptLibrary, error)
	SavePromptLibrary(ctx context.Context, scope string, ownerID string, library types.PromptLibrary) (types.PromptLibrary, error)
	DeletePrompt(ctx context.Context, scope string, ownerID string, promptID string) (types.PromptLibrary, error)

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

	LoadTaskTree(ctx context.Context, scope string, ownerID string) (types.TaskTree, error)
	SaveTaskTree(ctx context.Context, scope string, ownerID string, tree types.TaskTree) (types.TaskTree, error)
	CreateTaskNode(ctx context.Context, scope string, ownerID string, parentID string, node types.TaskNode) (types.TaskTree, error)
	DeleteTaskNode(ctx context.Context, scope string, ownerID string, taskID string) (types.TaskTree, error)
	MoveTaskNode(ctx context.Context, scope string, ownerID string, taskID string, toParentID string) (types.TaskTree, error)
	ReorderTaskChildren(ctx context.Context, scope string, ownerID string, parentID string, taskIDs []string) (types.TaskTree, error)

	LoadRequestRecordConfig(ctx context.Context) (types.RequestRecordConfig, error)
	SaveRequestRecordConfig(ctx context.Context, config types.RequestRecordConfig) (types.RequestRecordConfig, error)
	AppendRequestRecord(ctx context.Context, record types.RequestRecord) (types.RequestRecord, error)
	ListRequestRecords(ctx context.Context) ([]types.RequestRecordSummary, error)
	LoadRequestRecord(ctx context.Context, recordID string) (types.RequestRecord, error)

	SaveRole(ctx context.Context, role types.Role) error
	LoadRole(ctx context.Context, roleID string) (types.Role, error)
	ListRoles(ctx context.Context) ([]types.RoleSummary, error)
	ReorderRoles(ctx context.Context, roleIDs []string) error
	DeleteRole(ctx context.Context, roleID string) error
	SaveRoleAvatar(ctx context.Context, roleID string, dataURL string) error
	LoadRoleAvatar(ctx context.Context, roleID string) (string, error)
	DeleteRoleAvatar(ctx context.Context, roleID string) error

	SaveChatGroup(ctx context.Context, group types.ChatGroup) error
	LoadChatGroup(ctx context.Context, groupID string) (types.ChatGroup, error)
	ListChatGroups(ctx context.Context) ([]types.ChatGroupSummary, error)
	DeleteChatGroup(ctx context.Context, groupID string) error
	SaveChatGroupAvatar(ctx context.Context, groupID string, dataURL string) error
	LoadChatGroupAvatar(ctx context.Context, groupID string) (string, error)
	DeleteChatGroupAvatar(ctx context.Context, groupID string) error

	SaveWorkspace(ctx context.Context, workspace types.Workspace) error
	LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error)
	ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error)
	ReorderWorkspaces(ctx context.Context, workspaceIDs []string) error
	PreviewWorkspacePrompt(ctx context.Context, workspace types.Workspace) (string, error)
	DeleteWorkspace(ctx context.Context, workspaceID string) error
	SaveWorkspaceIcon(ctx context.Context, workspaceID string, content types.WorkspaceIconContent) error
	LoadWorkspaceIcon(ctx context.Context, workspaceID string) (types.WorkspaceIconContent, error)
	DeleteWorkspaceIcon(ctx context.Context, workspaceID string) error

	SaveProvider(ctx context.Context, provider types.Provider) error
	LoadProvider(ctx context.Context, providerID string) (types.Provider, error)
	ListProviders(ctx context.Context) ([]types.ProviderSummary, error)
	ReorderProviders(ctx context.Context, providerIDs []string) error
	DeleteProvider(ctx context.Context, providerID string) error

	SaveTool(ctx context.Context, tool types.ToolDefinition) error
	LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error)
	ListTools(ctx context.Context) ([]types.ToolSummary, error)
	ReorderTools(ctx context.Context, toolIDs []string) error
	SaveToolUserSettings(ctx context.Context, toolID string, settings types.ToolUserSettings) (types.ToolDefinition, error)
	LoadToolConfigFiles(ctx context.Context, toolID string) ([]types.ToolConfigFile, error)
	DeleteTool(ctx context.Context, toolID string) error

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
	InstallSourceStore(kind string) (installsource.Store, error)
	LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error)
	SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error)
	LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error)
	SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error)
	LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error)
	SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error)
	LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error)
	SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error)
	LoadToolWorkDirectoryConfig(ctx context.Context) (types.ToolWorkDirectoryConfig, error)
	SaveToolWorkDirectoryConfig(ctx context.Context, config types.ToolWorkDirectoryConfig) (types.ToolWorkDirectoryConfig, error)
	LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error)
	SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error)

	RebuildIndexes(ctx context.Context) error
}

type Config struct {
	RootDir        string
	ToolBodiesRoot string
}

type system struct {
	paths           paths
	entityMu        sync.Mutex
	catalogMu       sync.RWMutex
	scopeLocks      scopeLockRegistry
	recycleMu       sync.Mutex
	requestRecordMu sync.Mutex
	sessionMetrics  sessionStorageMetrics

	sessionChangesMu sync.Mutex
	sessionChanges   map[*sessionChangeSubscriber]struct{}
}

func NewSystem(config Config) (System, error) {
	root := strings.TrimSpace(config.RootDir)
	if root == "" {
		root = "data"
	}
	paths, err := newPaths(root, config.ToolBodiesRoot)
	if err != nil {
		return nil, err
	}
	return &system{paths: paths}, nil
}

func (s *system) Initialize(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return storageInitFailed("initialization cancelled", err)
	}
	if err := ensureDirs(s.paths.baseDirs()...); err != nil {
		return storageInitFailed("failed to create data directories", err)
	}
	if _, exists, err := ReadStorageVersion(ctx, s.paths.root); err != nil {
		return storageInitFailed("data version fact is missing or invalid", err)
	} else if !exists {
		return storageInitFailed("data version fact is missing or invalid", errors.New("meta/version.json does not exist"))
	}
	if err := s.ensureSessionFavoritesFile(ctx); err != nil {
		return err
	}
	if err := s.ensureSessionDesksFile(ctx); err != nil {
		return err
	}
	// 索引重建是启动维护动作，不是启动关键：任一领域的数据损坏不应阻断本体启动，
	// 读取相关领域时会如实报错；重建未完成的原因记入业务端日志。
	if err := s.RebuildIndexes(ctx); err != nil {
		log.Printf("data-storage-system: 索引重建未完成（不阻断启动，相关读取会如实报错）：%v", err)
	}
	return nil
}
