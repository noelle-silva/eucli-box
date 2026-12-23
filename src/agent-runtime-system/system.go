package agentruntime

import (
	"context"
	"sync"
	"time"

	"eucli-box/pkg/types"
)

type System interface {
	StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error)
	DeliverToolMessage(ctx context.Context, request types.ToolMessageRequest) (types.ToolMessageResult, error)
	RelayToolConfirmation(ctx context.Context, plan types.ToolRunPlan, fact types.ToolConfirmationFact) (types.ToolConfirmationOutcome, error)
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

type StorageSystem interface {
	SaveSession(ctx context.Context, session types.Session) error
	SaveSessionMessages(ctx context.Context, save types.SessionMessageSave) error
	ClaimAsyncToolResult(ctx context.Context, session types.Session, taskID string, runID string) (bool, error)
	ReleaseAsyncToolResultClaim(ctx context.Context, session types.Session, taskID string, runID string) error
	LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error)
	LoadGroupSession(ctx context.Context, groupID string, sessionID string) (types.Session, error)
	LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error)
	ListRoles(ctx context.Context) ([]types.RoleSummary, error)
	ListChatGroups(ctx context.Context) ([]types.ChatGroupSummary, error)
	ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error)
	ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error)
	ListGroupSessions(ctx context.Context, groupID string) ([]types.SessionSummary, error)
	ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error)
	SaveSessionMessageAttachment(ctx context.Context, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	SaveGroupSessionMessageAttachment(ctx context.Context, groupID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	SaveWorkspaceSessionMessageAttachment(ctx context.Context, workspaceID string, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error)
	LoadSessionAttachmentImage(ctx context.Context, relPath string) (string, error)
	LoadSessionAttachmentPreviewImage(ctx context.Context, relPath string) (string, error)
	LoadHookPromptLibrary(ctx context.Context) (types.HookPromptLibrary, error)
	LoadContextCompressionConfig(ctx context.Context) (types.ContextCompressionConfig, error)
	LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error)
	SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error)
	LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error)
	SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error)
	LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error)
	SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error)
	LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error)
}

type PlaceholderSystem interface {
	ResolvePromptMessages(ctx context.Context, messages []types.PromptMessage) ([]types.PromptMessage, error)
}

type RoleSystem interface {
	BuildContext(ctx context.Context, roleID string, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error)
	GetToolPolicy(ctx context.Context, roleID string) (types.ToolPolicy, error)
}

type ProviderSystem interface {
	Complete(ctx context.Context, request types.ModelRequest) (types.ModelResponse, error)
	CompleteStream(ctx context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error)
}

type ToolSystem interface {
	NormalizeIntent(ctx context.Context, intent types.ToolIntent) (types.ToolAction, error)
	Prepare(ctx context.Context, scope types.ToolRunScope, action types.ToolAction) (types.ToolRunPlan, error)
	ApplyConfirmation(ctx context.Context, plan types.ToolRunPlan, confirmation types.ToolConfirmation) (types.ToolRunPlan, error)
	Execute(ctx context.Context, plan types.ToolRunPlan) (types.ToolResult, error)
	ExecuteWithOutputUpdate(ctx context.Context, plan types.ToolRunPlan, onUpdate func(update types.ToolOutputUpdate)) (types.ToolResult, error)
	LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error)
	ListTools(ctx context.Context) ([]types.ToolSummary, error)
}

type Config struct{}

type system struct {
	storage      StorageSystem
	roles        RoleSystem
	providers    ProviderSystem
	tools        ToolSystem
	placeholders PlaceholderSystem

	mu                 sync.Mutex
	runs               map[string]*runRecord
	subscribers        map[*eventSubscriber]struct{}
	asyncTasks         map[string]types.AsyncToolTask
	asyncContinuations map[asyncContinuationKey]struct{}
	// confirmationOutcomes 记录刚刚落定的外部确认结论：转呈确认的工具需要把
	// 「同意还是拒绝」带回自己的进程，而台账在落定那一刻已经注销。
	// 只在内存里短暂存在，随宿主进程结束而消失，不参与任何事实判定。
	confirmationOutcomes map[string]types.ToolConfirmationOutcome
	publishedMu          sync.Mutex
	// publishedMessages 是各助手消息上一次已发布内容的基线，按产生它的运行归属：
	// 运行收口即整体释放，不与运行记录的有界保留挂钩。
	publishedMessages map[string]map[string]publishedMessageState
}

type runRecord struct {
	runID       string
	roleID      string
	groupID     string
	workspaceID string
	state       types.RunState
	session     types.Session
	terminalAt  time.Time
	origin      types.RunOrigin
	// sessionMu 保护会话与消息部件的写入：工具执行协程在运行期会并发地
	// 把别处的待确认投影到本运行的部件上，与主干的工具结果写入互斥。
	sessionMu                   sync.Mutex
	persistedAssistantOutput    bool
	messageParent               types.Message
	inputMessageID              string
	lastMessageID               string
	anchorMessageID             string
	activeAssistantID           string
	ownedMessageIDs             map[string]struct{}
	deletedMessageIDs           map[string]struct{}
	dependencyIDs               map[string]struct{}
	messageSnapshots            map[string]types.Message
	forceBranchReply            bool
	forceNewAssistantReply      bool
	stream                      bool
	streamInput                 *bool
	isCompactRun                bool
	streamContent               string
	streamReasoning             string
	streamReasoningSignature    string
	streamReasoningData         string
	modelTiming                 modelCallTiming
	pendingModelFacts           *modelCallFacts
	commandName                 string
	modelOverride               types.ModelCoordinate
	modelOverridePersistPending bool
	reasoningEffort             types.ReasoningEffort
	reasoningPersistPending     bool
	hookPromptSelection         types.HookPromptSelection
	hookPromptSelectionInput    bool
	hookPromptPersistPending    bool
	cancel                      context.CancelFunc

	// confirmationLedger 是本运行的「工具确认决策台账」：一个决策在它对外可见之前登记，
	// 在被应用/拒绝时注销，运行终态时统一清账。它既是提交侧的路由索引，也是主脑受理
	// 确认意图的唯一判据；带生命周期，不再只在某段等待窗口内存在。
	confirmationLedger map[string]types.ToolRunPlan
	// liveOwnedMessageIDs 由 s.mu 保护，登记本运行已准备落盘的自有消息标识，
	// 直到 finalizeRun 才释放；供崩溃恢复的起跑前兜底避开并发活跃运行正在推进的消息。
	liveOwnedMessageIDs map[string]struct{}
	inbox               chan runEvent
}

func NewSystem(_ Config, storage StorageSystem, roles RoleSystem, providers ProviderSystem, tools ToolSystem, placeholders PlaceholderSystem) (System, error) {
	if storage == nil {
		return nil, runtimeInvalid("storage system dependency is required", nil)
	}
	if roles == nil {
		return nil, runtimeInvalid("role system dependency is required", nil)
	}
	if providers == nil {
		return nil, runtimeInvalid("provider system dependency is required", nil)
	}
	if tools == nil {
		return nil, runtimeInvalid("tool system dependency is required", nil)
	}
	if placeholders == nil {
		return nil, runtimeInvalid("placeholder system dependency is required", nil)
	}
	runtime := &system{storage: storage, roles: roles, providers: providers, tools: tools, placeholders: placeholders, runs: map[string]*runRecord{}, subscribers: map[*eventSubscriber]struct{}{}, asyncTasks: map[string]types.AsyncToolTask{}, asyncContinuations: map[asyncContinuationKey]struct{}{}, confirmationOutcomes: map[string]types.ToolConfirmationOutcome{}}
	// 会话崩溃恢复是启动维护动作，不是启动关键：坏数据只记录日志并跳过，不阻断启动。
	runtime.recoverPersistedSessions(context.Background())
	return runtime, nil
}

func (s *system) getRunState(runID string) (types.RunState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.runs[runID]
	if !ok {
		return types.RunState{}, false
	}
	return runStateSnapshot(record), true
}

func runStateSnapshot(record *runRecord) types.RunState {
	if record == nil {
		return types.RunState{}
	}
	state := record.state
	state.Error = cloneErrorPayload(state.Error)
	state.Retry = cloneRunRetryInfo(state.Retry)
	state.DependencyMessageIDs = sortedRecordIDs(record.dependencyIDs)
	return state
}

func (s *system) removeSubscriber(sub *eventSubscriber) {
	s.mu.Lock()
	_, ok := s.subscribers[sub]
	if ok {
		delete(s.subscribers, sub)
	}
	s.mu.Unlock()
	if ok {
		sub.close()
	}
}
