package agentruntime

import (
	"context"
	"errors"
	"log"
	"reflect"
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// sessionLocator 唯一定位一条持久化会话（普通角色或工作区会话）。
type sessionLocator struct {
	roleID      string
	workspaceID string
	sessionID   string
}

func sessionLocatorFromSession(session types.Session) sessionLocator {
	return sessionLocator{
		roleID:      strings.TrimSpace(session.RoleID),
		workspaceID: strings.TrimSpace(session.WorkspaceID),
		sessionID:   strings.TrimSpace(session.ID),
	}
}

func sessionLocatorFromTask(task types.AsyncToolTask) sessionLocator {
	return sessionLocator{
		roleID:      strings.TrimSpace(task.RoleID),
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

// RecoverPersistedSessions 是「重启崩溃自愈机制」的维护入口：
// 仅遍历磁盘上实际存在的会话作用域，并依据索引中的 NeedsRecovery 精准定位待收口会话，
// 跳过全部健康历史会话（零 data.json 读取）；落盘时校验活跃运行与会话版本号 CAS，
// 可安全运行于服务就绪后的后台阶段。
func (s *system) RecoverPersistedSessions(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	scopes, err := s.storage.ListSessionScopes(ctx)
	if err != nil {
		log.Printf("agent-runtime-system: 会话崩溃恢复跳过作用域清单：%v", err)
		return
	}
	for _, scope := range scopes {
		if ctx.Err() != nil {
			return
		}
		s.recoverScopeSessions(ctx, scope)
	}
}

func (s *system) recoverScopeSessions(ctx context.Context, scope types.SessionScope) {
	roleID := strings.TrimSpace(scope.RoleID)
	workspaceID := strings.TrimSpace(scope.WorkspaceID)
	if roleID == "" {
		return
	}
	var (
		sessions []types.SessionSummary
		err      error
	)
	if workspaceID != "" {
		sessions, err = s.storage.ListWorkspaceSessions(ctx, workspaceID, roleID)
	} else {
		sessions, err = s.storage.ListSessions(ctx, roleID)
	}
	if err != nil {
		if workspaceID != "" {
			log.Printf("agent-runtime-system: 会话崩溃恢复跳过工作区 %s/角色 %s 的会话清单：%v", workspaceID, roleID, err)
		} else {
			log.Printf("agent-runtime-system: 会话崩溃恢复跳过角色 %s 的会话清单：%v", roleID, err)
		}
		return
	}
	for _, summary := range sessions {
		if ctx.Err() != nil {
			return
		}
		if !summary.NeedsRecovery {
			continue
		}
		locator := sessionLocator{roleID: roleID, workspaceID: workspaceID, sessionID: summary.ID}
		if err := s.recoverPersistedSession(ctx, locator); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			if workspaceID != "" {
				log.Printf("agent-runtime-system: 会话崩溃恢复跳过工作区会话 %s/%s/%s：%v", workspaceID, roleID, summary.ID, err)
			} else {
				log.Printf("agent-runtime-system: 会话崩溃恢复跳过会话 %s/%s：%v", roleID, summary.ID, err)
			}
		}
	}
}

func (s *system) loadSessionByLocator(ctx context.Context, locator sessionLocator) (types.Session, error) {
	if locator.workspaceID != "" {
		return s.storage.LoadWorkspaceSession(ctx, locator.workspaceID, locator.roleID, locator.sessionID)
	}
	return s.storage.LoadSession(ctx, locator.roleID, locator.sessionID)
}

func (s *system) recoverPersistedSession(ctx context.Context, locator sessionLocator) error {
	if strings.TrimSpace(locator.sessionID) == "" {
		return nil
	}
	const maxConflictRetries = 2
	for attempt := 0; attempt < maxConflictRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		session, err := s.loadSessionByLocator(ctx, locator)
		if err != nil {
			return runtimeStorageFailed("failed to load session for crash recovery", err)
		}
		if _, hasActive := s.sessionActiveRunProtection("", session); hasActive {
			return nil
		}
		outcome := s.recoverSessionOnStartup(session)
		if !outcome.changed {
			return nil
		}
		err = s.storage.SaveSessionMessages(ctx, types.SessionMessageSave{
			Session:         outcome.session,
			Writes:          outcome.writes,
			Status:          outcome.status,
			ExpectedVersion: session.Version,
		})
		if err == nil {
			return nil
		}
		if isStorageConflict(err) && attempt+1 < maxConflictRetries {
			continue
		}
		if isStorageConflict(err) {
			return nil
		}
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
	if strings.TrimSpace(session.ID) == "" {
		return session, nil
	}
	if s.sessionHasStaleAsyncToolClaims(session) {
		var err error
		session, err = s.releaseStaleAsyncToolClaims(ctx, session)
		if err != nil {
			return types.Session{}, runtimeStorageFailed("failed to release stale async tool claims", err)
		}
	}
	if !sessionHasInterruptedToolParts(session) {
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

// releaseStaleAsyncToolClaims 通过存储层的显式释放原语清除已死进程遗留的异步回灌认领，
// 避免被普通保存路径中的单调合并规则保留。
func (s *system) releaseStaleAsyncToolClaims(ctx context.Context, session types.Session) (types.Session, error) {
	tasks := append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	changed := false
	for index := range tasks {
		task := &tasks[index]
		if !task.CompletedAt.IsZero() || task.InjectionClaimedAt.IsZero() || s.isActiveRunID(task.InjectionClaimRunID) {
			continue
		}
		if err := s.storage.ReleaseAsyncToolResultClaim(ctx, session, task.ID, task.InjectionClaimRunID); err != nil {
			return types.Session{}, err
		}
		task.InjectionClaimedAt = time.Time{}
		task.InjectionClaimRunID = ""
		changed = true
	}
	if changed {
		session.AsyncToolTasks = tasks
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
	if workspaceID := strings.TrimSpace(session.WorkspaceID); workspaceID != "" || strings.TrimSpace(record.workspaceID) != "" {
		return workspaceID != "" && workspaceID == strings.TrimSpace(record.workspaceID) && strings.TrimSpace(record.roleID) == strings.TrimSpace(session.RoleID)
	}
	return strings.TrimSpace(record.roleID) == strings.TrimSpace(session.RoleID)
}

func sessionHasInterruptedToolParts(session types.Session) bool {
	return types.SessionHasInterruptedToolParts(session)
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
	return types.NeedsInterruptedToolPartSettlement(part)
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
	return types.IsInterruptedSessionStatus(status)
}

func (s *system) recoverSessionAsyncToolTasks(session types.Session) (types.Session, []types.Message, bool) {
	before := append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	session = s.recoverAsyncToolTasks(session)
	// 只清除不属于本进程活跃运行的陈旧认领标记，避免误伤并发运行中的认领。
	session, _ = s.clearStaleAsyncToolClaims(session)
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

func (s *system) isActiveRunID(runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.runs[runID]
	return ok && record != nil && record.terminalAt.IsZero()
}

func (s *system) sessionHasStaleAsyncToolClaims(session types.Session) bool {
	for _, task := range session.AsyncToolTasks {
		if task.CompletedAt.IsZero() && !task.InjectionClaimedAt.IsZero() && !s.isActiveRunID(task.InjectionClaimRunID) {
			return true
		}
	}
	return false
}

// clearStaleAsyncToolClaims 清除未完成任务上不属于本进程活跃运行的陈旧认领标记。
func (s *system) clearStaleAsyncToolClaims(session types.Session) (types.Session, bool) {
	if !s.sessionHasStaleAsyncToolClaims(session) {
		return session, false
	}
	tasks := append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	changed := false
	for index := range tasks {
		task := &tasks[index]
		if task.CompletedAt.IsZero() && !task.InjectionClaimedAt.IsZero() && !s.isActiveRunID(task.InjectionClaimRunID) {
			task.InjectionClaimedAt = time.Time{}
			task.InjectionClaimRunID = ""
			changed = true
		}
	}
	if changed {
		session.AsyncToolTasks = tasks
	}
	return session, changed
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
