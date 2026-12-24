package types

import "strings"

// ToolPartStateAsyncPending 表示工具调用已转交后台异步执行，结果将通过异步任务回灌送达。
const ToolPartStateAsyncPending = "async_pending"

// SessionScope 描述一个实际存在的会话作用域（普通角色或工作区角色）。
type SessionScope struct {
	RoleID      string `json:"roleId"`
	WorkspaceID string `json:"workspaceId,omitempty"`
}

// IsTerminalToolPartState 判断工具部件是否已进入终态（含已转交后台的 async_pending）。
func IsTerminalToolPartState(state string) bool {
	switch strings.TrimSpace(state) {
	case "completed", "denied", "cancelled", "canceled", "error", "failed", ToolPartStateAsyncPending:
		return true
	default:
		return false
	}
}

// NeedsInterruptedToolPartSettlement 判定一个工具部件是否处于未落定状态：
// 尚未进入终态（如 requested / needs_confirmation / running），或缺失结果载荷，都必须收口。
func NeedsInterruptedToolPartSettlement(part MessagePart) bool {
	if part.Type != "tool" {
		return false
	}
	return !IsTerminalToolPartState(part.State) || part.Result == nil
}

// IsInterruptedSessionStatus 判定会话状态是否停留在依赖宿主存活的活动态。
func IsInterruptedSessionStatus(status RunStatus) bool {
	return status == RunStatusRunning || status == RunStatusWaitingConfirmation
}

// SessionHasInterruptedToolParts 判断会话中是否存在尚未落定的助手工具部件。
func SessionHasInterruptedToolParts(session Session) bool {
	for _, message := range session.Messages {
		if message.Type != "assistant" {
			continue
		}
		for _, part := range message.Parts {
			if NeedsInterruptedToolPartSettlement(part) {
				return true
			}
		}
	}
	return false
}

// SessionHasPendingAsyncToolTasks 判断会话是否存在尚未完成收口或带陈旧认领的异步任务。
func SessionHasPendingAsyncToolTasks(tasks []AsyncToolTask) bool {
	for _, task := range tasks {
		if !task.CompletedAt.IsZero() {
			continue
		}
		switch task.Status {
		case AsyncToolTaskStatusPending, AsyncToolTaskStatusRunning,
			AsyncToolTaskStatusSucceeded, AsyncToolTaskStatusFailed:
			return true
		default:
			if !task.InjectionClaimedAt.IsZero() {
				return true
			}
		}
	}
	return false
}

// SessionNeedsStartupRecovery 是落盘会话是否需要启动崩溃自愈的唯一判定源：
// 只要会话停留在活动态、存在未落定工具部件或存在待收口异步任务，即为 true。
func SessionNeedsStartupRecovery(session Session) bool {
	if IsInterruptedSessionStatus(RunStatus(strings.TrimSpace(session.Status))) {
		return true
	}
	if SessionHasInterruptedToolParts(session) {
		return true
	}
	return SessionHasPendingAsyncToolTasks(session.AsyncToolTasks)
}
