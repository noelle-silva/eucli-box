package agentruntime

import (
	"context"
	"log"
	"reflect"
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// sessionLocator 唯一定位一条持久化会话（普通角色、群组或工作区会话）。
type sessionLocator struct {
	roleID      string
	groupID     string
	workspaceID string
	sessionID   string
}

func sessionLocatorFromSession(session types.Session) sessionLocator {
	return sessionLocator{
		roleID:      strings.TrimSpace(session.RoleID),
		groupID:     strings.TrimSpace(session.GroupID),
		workspaceID: strings.TrimSpace(session.WorkspaceID),
		sessionID:   strings.TrimSpace(session.ID),
	}
}

func sessionLocatorFromTask(task types.AsyncToolTask) sessionLocator {
	return sessionLocator{
		roleID:      strings.TrimSpace(task.RoleID),
		groupID:     strings.TrimSpace(task.GroupID),
		workspaceID: strings.TrimSpace(task.WorkspaceID),
		sessionID:   strings.TrimSpace(task.SessionID),
	}
}

// sessionRecoveryOutcome 描述一次会话崩溃恢复的结果：
// 只有当存在实际状态收口或消息落定（changed == true）时，调用方才需要回写存储。
type sessionRecoveryOutcome struct {
	session types.Session
	writes  []types.SessionMessageWrite
	status  types.RunStatus
	changed bool
}

// recoverPersistedSessions 是「重启崩溃自愈机制」的启动入口：
// 进程重启后不存在任何上一代活动运行，因此遍历全部角色、群组与工作区会话，
// 统一收口三类依赖宿主进程存活的遗留运行态（未决工具部件、遗留异步任务、
// 停留在活动态的僵尸会话状态）并落盘，让存储事实重新自洽。
// 这是启动维护动作，不是启动关键：单条坏数据只记录日志并跳过，不阻断本体启动。
func (s *system) recoverPersistedSessions(ctx context.Context) {
	roles, err := s.storage.ListRoles(ctx)
	if err != nil {
		log.Printf("agent-runtime-system: 会话崩溃恢复跳过角色清单：%v", err)
	}
	s.recoverRoleSessions(ctx, roles)

	groups, err := s.storage.ListChatGroups(ctx)
	if err != nil {
		log.Printf("agent-runtime-system: 会话崩溃恢复跳过群组清单：%v", err)
	}
	s.recoverGroupSessions(ctx, groups)

	workspaces, err := s.storage.ListWorkspaces(ctx)
	if err != nil {
		log.Printf("agent-runtime-system: 会话崩溃恢复跳过工作区清单：%v", err)
	}
	s.recoverWorkspaceSessions(ctx, workspaces, roles)
}

func (s *system) recoverRoleSessions(ctx context.Context, roles []types.RoleSummary) {
	for _, role := range roles {
		roleID := strings.TrimSpace(role.ID)
		if roleID == "" {
			continue
		}
		sessions, err := s.storage.ListSessions(ctx, roleID)
		if err != nil {
			log.Printf("agent-runtime-system: 会话崩溃恢复跳过角色 %s 的会话清单：%v", roleID, err)
			continue
		}
		for _, summary := range sessions {
			if err := s.recoverPersistedSession(ctx, sessionLocator{roleID: roleID, sessionID: summary.ID}); err != nil {
				log.Printf("agent-runtime-system: 会话崩溃恢复跳过会话 %s/%s：%v", roleID, summary.ID, err)
			}
		}
	}
}

func (s *system) recoverGroupSessions(ctx context.Context, groups []types.ChatGroupSummary) {
	for _, group := range groups {
		groupID := strings.TrimSpace(group.ID)
		if groupID == "" {
			continue
		}
		sessions, err := s.storage.ListGroupSessions(ctx, groupID)
		if err != nil {
			log.Printf("agent-runtime-system: 会话崩溃恢复跳过群组 %s 的会话清单：%v", groupID, err)
			continue
		}
		for _, summary := range sessions {
			if err := s.recoverPersistedSession(ctx, sessionLocator{groupID: groupID, sessionID: summary.ID}); err != nil {
				log.Printf("agent-runtime-system: 会话崩溃恢复跳过群组会话 %s/%s：%v", groupID, summary.ID, err)
			}
		}
	}
}

func (s *system) recoverWorkspaceSessions(ctx context.Context, workspaces []types.WorkspaceSummary, roles []types.RoleSummary) {
	for _, workspace := range workspaces {
		workspaceID := strings.TrimSpace(workspace.ID)
		if workspaceID == "" {
			continue
		}
		for _, role := range roles {
			roleID := strings.TrimSpace(role.ID)
			if roleID == "" {
				continue
			}
			s.recoverWorkspaceRoleSessions(ctx, workspaceID, roleID)
		}
	}
}

func (s *system) recoverWorkspaceRoleSessions(ctx context.Context, workspaceID string, roleID string) {
	sessions, err := s.storage.ListWorkspaceSessions(ctx, workspaceID, roleID)
	if err != nil {
		log.Printf("agent-runtime-system: 会话崩溃恢复跳过工作区 %s/角色 %s 的会话清单：%v", workspaceID, roleID, err)
		return
	}
	for _, summary := range sessions {
		if err := s.recoverPersistedSession(ctx, sessionLocator{roleID: roleID, workspaceID: workspaceID, sessionID: summary.ID}); err != nil {
			log.Printf("agent-runtime-system: 会话崩溃恢复跳过工作区会话 %s/%s/%s：%v", workspaceID, roleID, summary.ID, err)
		}
	}
}

func (s *system) loadSessionByLocator(ctx context.Context, locator sessionLocator) (types.Session, error) {
	if locator.groupID != "" {
		return s.storage.LoadGroupSession(ctx, locator.groupID, locator.sessionID)
	}
	if locator.workspaceID != "" {
		return s.storage.LoadWorkspaceSession(ctx, locator.workspaceID, locator.roleID, locator.sessionID)
	}
	return s.storage.LoadSession(ctx, locator.roleID, locator.sessionID)
}

func (s *system) recoverPersistedSession(ctx context.Context, locator sessionLocator) error {
	if strings.TrimSpace(locator.sessionID) == "" {
		return nil
	}
	session, err := s.loadSessionByLocator(ctx, locator)
	if err != nil {
		return runtimeStorageFailed("failed to load session for crash recovery", err)
	}
	outcome := s.recoverSessionOnStartup(session)
	if !outcome.changed {
		return nil
	}
	if err := s.storage.SaveSessionMessages(ctx, types.SessionMessageSave{
		Session: outcome.session,
		Writes:  outcome.writes,
		Status:  outcome.status,
	}); err != nil {
		return runtimeStorageFailed("failed to save crash-recovered session", err)
	}
	return nil
}

// recoverSessionOnStartup 是单条会话的启动恢复核：
// 依次收口未决工具部件、遗留异步任务与僵尸运行状态，汇总为一次原子落盘。
func (s *system) recoverSessionOnStartup(session types.Session) sessionRecoveryOutcome {
	now := nowUTC()
	toolOutcome := recoverInterruptedToolParts(session, nil, now)
	recovered, asyncMessages, asyncChanged := s.recoverSessionAsyncToolTasks(toolOutcome.session)
	status, statusChanged := settleInterruptedSessionStatus(recovered.Status, false)
	if statusChanged {
		recovered.Status = string(status)
	}
	changed := toolOutcome.changed || asyncChanged || statusChanged
	if !changed {
		return sessionRecoveryOutcome{session: session}
	}
	if strings.TrimSpace(string(status)) == "" {
		status = types.RunStatusFailed
		recovered.Status = string(status)
	}
	writes := make([]types.SessionMessageWrite, 0, len(toolOutcome.writes)+len(asyncMessages))
	writes = append(writes, toolOutcome.writes...)
	writes = append(writes, newMessageWrites(asyncMessages)...)
	return sessionRecoveryOutcome{
		session: recovered,
		writes:  writes,
		status:  status,
		changed: true,
	}
}

// recoverSessionBeforeRun 是「重启崩溃自愈机制」的起跑前兜底入口：
// 若某会话在启动扫描时跳过，或在运行期从外部恢复/导入而仍残留未决工具部件，
// 在构建模型上下文前按同一套规则当场收口并落盘。
// 通过校验本进程其它未终结运行持有的消息集合，保证绝不误伤并发分支上正在执行的工具。
func (s *system) recoverSessionBeforeRun(ctx context.Context, record *runRecord, session types.Session) (types.Session, error) {
	if strings.TrimSpace(session.ID) == "" || !sessionHasInterruptedToolParts(session) {
		return session, nil
	}
	const maxConflictRetries = 2
	locator := sessionLocatorFromSession(session)
	excludeRunID := ""
	if record != nil {
		excludeRunID = record.runID
	}
	for attempt := 0; attempt < maxConflictRetries; attempt++ {
		protected, hasOtherActive := s.sessionActiveRunProtection(excludeRunID, session)
		outcome := recoverInterruptedToolParts(session, protected, nowUTC())
		if !outcome.changed {
			return session, nil
		}
		status, statusChanged := settleInterruptedSessionStatus(outcome.session.Status, hasOtherActive)
		if strings.TrimSpace(string(status)) == "" {
			status = types.RunStatusFailed
		}
		if statusChanged || strings.TrimSpace(outcome.session.Status) == "" {
			outcome.session.Status = string(status)
		}
		err := s.storage.SaveSessionMessages(ctx, types.SessionMessageSave{
			Session: outcome.session,
			Writes:  outcome.writes,
			Status:  status,
		})
		if err == nil {
			return outcome.session, nil
		}
		if !isStorageConflict(err) || attempt+1 >= maxConflictRetries {
			return types.Session{}, runtimeStorageFailed("failed to save recovered session", err)
		}
		reloaded, loadErr := s.loadSessionByLocator(ctx, locator)
		if loadErr != nil {
			return types.Session{}, runtimeStorageFailed("failed to reload session after recovery conflict", loadErr)
		}
		session = s.recoverAsyncToolTasks(reloaded)
		if !sessionHasInterruptedToolParts(session) {
			return session, nil
		}
	}
	return session, nil
}

// sessionActiveRunProtection 汇总同会话上其它尚未完成终结收尾的运行所持有的消息标识：
// 只要这些运行还活着（包含正在终态收尾落盘的窗口），它们正在推进的工具消息绝不被恢复逻辑触碰。
func (s *system) sessionActiveRunProtection(excludeRunID string, session types.Session) (map[string]struct{}, bool) {
	sessionID := strings.TrimSpace(session.ID)
	if sessionID == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var protected map[string]struct{}
	hasOtherActive := false
	for _, other := range s.runs {
		if other == nil || other.runID == excludeRunID {
			continue
		}
		if !other.terminalAt.IsZero() {
			continue
		}
		if !runMatchesSession(other, session) {
			continue
		}
		hasOtherActive = true
		for messageID := range other.liveOwnedMessageIDs {
			if protected == nil {
				protected = map[string]struct{}{}
			}
			protected[messageID] = struct{}{}
		}
	}
	return protected, hasOtherActive
}

func runMatchesSession(record *runRecord, session types.Session) bool {
	if record == nil {
		return false
	}
	if strings.TrimSpace(record.state.SessionID) != strings.TrimSpace(session.ID) {
		return false
	}
	if groupID := strings.TrimSpace(session.GroupID); groupID != "" || strings.TrimSpace(record.groupID) != "" {
		return groupID != "" && groupID == strings.TrimSpace(record.groupID)
	}
	if workspaceID := strings.TrimSpace(session.WorkspaceID); workspaceID != "" || strings.TrimSpace(record.workspaceID) != "" {
		return workspaceID != "" && workspaceID == strings.TrimSpace(record.workspaceID) && strings.TrimSpace(record.roleID) == strings.TrimSpace(session.RoleID)
	}
	return strings.TrimSpace(record.roleID) == strings.TrimSpace(session.RoleID)
}

func sessionHasInterruptedToolParts(session types.Session) bool {
	for _, message := range session.Messages {
		if message.Type != "assistant" {
			continue
		}
		for _, part := range message.Parts {
			if needsInterruptedToolPartSettlement(part) {
				return true
			}
		}
	}
	return false
}

// recoverInterruptedToolParts 扫描会话中全部助手消息，将未落定的工具部件统一收口为失败终态。
// 每次修改都携带改前快照作为条件写 Expected，避免覆盖并发写入。
func recoverInterruptedToolParts(session types.Session, protectedMessageIDs map[string]struct{}, now time.Time) sessionRecoveryOutcome {
	var writes []types.SessionMessageWrite
	var updatedMessages []types.Message
	for index, message := range session.Messages {
		if message.Type != "assistant" {
			continue
		}
		if _, protected := protectedMessageIDs[strings.TrimSpace(message.ID)]; protected {
			continue
		}
		updated, changed := settleInterruptedAssistantMessage(message, now)
		if !changed {
			continue
		}
		if updatedMessages == nil {
			updatedMessages = append([]types.Message(nil), session.Messages...)
		}
		expected := cloneRunMessageSnapshot(message)
		updatedMessages[index] = updated
		writes = append(writes, types.SessionMessageWrite{
			Message:  cloneRunMessageSnapshot(updated),
			Expected: &expected,
		})
	}
	if len(writes) == 0 {
		return sessionRecoveryOutcome{session: session}
	}
	session.Messages = updatedMessages
	if now.After(session.UpdatedAt) {
		session.UpdatedAt = now
	}
	return sessionRecoveryOutcome{
		session: session,
		writes:  writes,
		changed: true,
	}
}

func settleInterruptedAssistantMessage(message types.Message, now time.Time) (types.Message, bool) {
	needsSettlement := false
	for _, part := range message.Parts {
		if needsInterruptedToolPartSettlement(part) {
			needsSettlement = true
			break
		}
	}
	if !needsSettlement {
		return message, false
	}
	updated := cloneRunMessageSnapshot(message)
	for index := range updated.Parts {
		part := &updated.Parts[index]
		if !needsInterruptedToolPartSettlement(*part) {
			continue
		}
		part.State = "error"
		part.UpdatedAt = now
		if part.Result == nil {
			part.Result = interruptedToolPartResult(*part, now)
		}
	}
	updated.UpdatedAt = now
	return updated, true
}

// needsInterruptedToolPartSettlement 判定一个工具部件是否处于未落定状态：
// 尚未进入终态（如 requested / needs_confirmation / running），或缺失结果载荷，都必须收口。
// 已转交后台的 async_pending（带受理结果）与已落定终态的部件保持原样。
func needsInterruptedToolPartSettlement(part types.MessagePart) bool {
	if part.Type != "tool" {
		return false
	}
	return !isTerminalToolPartState(part.State) || part.Result == nil
}

func interruptedToolPartResult(part types.MessagePart, now time.Time) *types.ToolPartResult {
	notice := types.ToolExecutionNoticeHostProcessGone
	return &types.ToolPartResult{
		ID:        utils.NewID("tool-result"),
		ActionID:  strings.TrimSpace(part.CallID),
		ToolName:  part.ToolName,
		Status:    types.ToolStatusFailed,
		Content:   types.ToolExecutionMarker(string(types.ToolStatusFailed), notice),
		Error:     notice,
		CreatedAt: now,
	}
}

// settleInterruptedSessionStatus 将因进程死亡滞留在活动态的会话状态收口为 failed。
// 刚创建的空会话（created）和已进入终态的会话原样保留；本进程存在其它活动运行时不改写状态。
func settleInterruptedSessionStatus(raw string, hasOtherActiveRun bool) (types.RunStatus, bool) {
	status := types.RunStatus(strings.TrimSpace(raw))
	if hasOtherActiveRun {
		return status, false
	}
	if isInterruptedSessionStatus(status) {
		return types.RunStatusFailed, true
	}
	return status, false
}

func isInterruptedSessionStatus(status types.RunStatus) bool {
	return status == types.RunStatusRunning || status == types.RunStatusWaitingConfirmation
}

func (s *system) recoverSessionAsyncToolTasks(session types.Session) (types.Session, []types.Message, bool) {
	before := append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	session = s.recoverAsyncToolTasks(session)
	// 启动时不存在活动运行，落盘的认领标记都是上次进程遗留的陈旧认领，先清除以便重试。
	session = clearStaleAsyncToolClaims(session)
	ready := readyAsyncToolTasks(session.AsyncToolTasks)
	if len(ready) == 0 {
		return session, nil, !reflect.DeepEqual(before, session.AsyncToolTasks)
	}
	writes := make([]types.Message, 0, len(ready))
	for _, task := range ready {
		// 第二道防线：结果消息已按任务 ID 落盘则视为已回灌，只补完成标记，不再重复生成。
		if !sessionHasAsyncToolResult(session, task.ID) {
			session = appendMessage(session, asyncToolResultMessage(task))
			writes = append(writes, lastSessionMessage(session))
		}
		task.Status = types.AsyncToolTaskStatusCompleted
		task.CompletedAt = time.Now().UTC()
		session.AsyncToolTasks = upsertAsyncToolTask(session.AsyncToolTasks, task)
	}
	return session, writes, true
}

func (s *system) recoverAsyncToolTasks(session types.Session) types.Session {
	if len(session.AsyncToolTasks) == 0 {
		return session
	}
	// 存储实现可能复用返回值中的切片；恢复动作会更新任务状态，
	// 先隔离底层数组，避免与异步任务落盘线程共享可变内存。
	session.AsyncToolTasks = append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	now := time.Now().UTC()
	for index := range session.AsyncToolTasks {
		if runtimeTask, ok := s.asyncToolTaskSnapshot(session.AsyncToolTasks[index]); ok {
			// 运行期副本更新鲜，但不得覆盖落盘副本上的完成/认领终态标记。
			session.AsyncToolTasks[index] = types.MergeAsyncToolTask(session.AsyncToolTasks[index], runtimeTask)
			continue
		}
		status := session.AsyncToolTasks[index].Status
		if status != types.AsyncToolTaskStatusPending && status != types.AsyncToolTaskStatusRunning {
			continue
		}
		session.AsyncToolTasks[index].Status = types.AsyncToolTaskStatusFailed
		session.AsyncToolTasks[index].FinishedAt = now
		session.AsyncToolTasks[index].Error = types.ToolExecutionNoticeAsyncProcessGone
		result := failedToolResult(session.AsyncToolTasks[index].Action, session.AsyncToolTasks[index].Error)
		session.AsyncToolTasks[index].Result = &result
	}
	return session
}

func (s *system) asyncToolTaskSnapshot(task types.AsyncToolTask) (types.AsyncToolTask, bool) {
	id := strings.TrimSpace(task.ID)
	if id == "" {
		return types.AsyncToolTask{}, false
	}
	s.mu.Lock()
	runtimeTask, ok := s.asyncTasks[id]
	s.mu.Unlock()
	if !ok || strings.TrimSpace(runtimeTask.SessionID) != strings.TrimSpace(task.SessionID) {
		return types.AsyncToolTask{}, false
	}
	return runtimeTask, true
}

// clearStaleAsyncToolClaims 清除未完成任务的陈旧认领标记。
func clearStaleAsyncToolClaims(session types.Session) types.Session {
	for index := range session.AsyncToolTasks {
		task := &session.AsyncToolTasks[index]
		if task.CompletedAt.IsZero() && !task.InjectionClaimedAt.IsZero() {
			task.InjectionClaimedAt = time.Time{}
			task.InjectionClaimRunID = ""
		}
	}
	return session
}

// sessionHasAsyncToolResult 判断会话中是否已存在绑定该任务 ID 的结果消息。
func sessionHasAsyncToolResult(session types.Session, taskID string) bool {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return false
	}
	for _, message := range session.Messages {
		if message.Type == types.MessageTypeAsyncToolResult && strings.TrimSpace(message.AsyncToolTaskID) == taskID {
			return true
		}
	}
	return false
}

func newMessageWrites(messages []types.Message) []types.SessionMessageWrite {
	writes := make([]types.SessionMessageWrite, 0, len(messages))
	for _, message := range messages {
		writes = append(writes, types.SessionMessageWrite{Message: message})
	}
	return writes
}
