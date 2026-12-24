package toolcalling

import (
	"context"
	"strings"

	"eucli-box/pkg/types"
)

// loadSessionForScope 是会话读取的唯一入口：按执行身份定位会话档案。
// 能力服务与放行判断共用同一实现，保证二者对会话的理解一致。
func loadSessionForScope(ctx context.Context, storage StorageSystem, scope types.ToolRunScope) (types.Session, error) {
	sessionID := strings.TrimSpace(scope.SessionID)
	if sessionID == "" {
		return types.Session{}, toolInvalid("tool run scope is missing session id", nil)
	}
	if workspaceID := strings.TrimSpace(scope.WorkspaceID); workspaceID != "" {
		return storage.LoadWorkspaceSession(ctx, workspaceID, strings.TrimSpace(scope.RoleID), sessionID)
	}
	return storage.LoadSession(ctx, strings.TrimSpace(scope.RoleID), sessionID)
}

// sessionPermissionState 承载单次工具准备阶段从会话档案读取到的权限事实：
// 会话权限档位与该工具是否已在会话放行清单中。
type sessionPermissionState struct {
	mode           types.SessionPermissionMode
	toolAuthorized bool
}

// loadSessionPermissionState 从会话档案读取当前权限档位与单工具放行标记。
// 读取失败一律回落标准档且未放行，避免因读不到会话而误放或异常中断。
func (s *system) loadSessionPermissionState(ctx context.Context, scope types.ToolRunScope, toolID string) sessionPermissionState {
	session, err := loadSessionForScope(ctx, s.storage, scope)
	if err != nil {
		return sessionPermissionState{mode: types.DefaultSessionPermissionMode}
	}
	return sessionPermissionState{
		mode:           types.SessionPermissionModeFromSessionMetadata(session.Metadata),
		toolAuthorized: types.SessionToolAuthorized(session.Metadata, toolID),
	}
}

// skipWorkspaceFence 判断本次准备是否跳过工作区路径围栏：
// 全自动档跳过，严格档一律不跳过，标准档沿用单工具会话放行清单。
func (p sessionPermissionState) skipWorkspaceFence() bool {
	switch p.mode {
	case types.SessionPermissionModeAuto:
		return true
	case types.SessionPermissionModeStrict:
		return false
	default:
		return p.toolAuthorized
	}
}

// applySessionPermissionState 将会话权限档位与单工具放行叠加到角色策略裁决上。
// 任何档位都绝不复活角色白名单之外的硬性拒绝。
func applySessionPermissionState(decision types.PermissionDecision, state sessionPermissionState) types.PermissionDecision {
	if decision.Status == types.PermissionStatusDenied {
		return decision
	}
	switch state.mode {
	case types.SessionPermissionModeAuto:
		if decision.Status == types.PermissionStatusNeedsConfirmation {
			decision.Status = types.PermissionStatusAllowed
			decision.Reason = "tool allowed by session permission mode"
		}
		return decision
	case types.SessionPermissionModeStrict:
		if decision.Status == types.PermissionStatusAllowed {
			decision.Status = types.PermissionStatusNeedsConfirmation
			decision.Reason = "session permission mode requires user confirmation"
		}
		return decision
	default:
		return resolveSessionAuthorization(decision, state.toolAuthorized)
	}
}

// resolveSessionAuthorization 把命中放行的“需询问”提升为“直接允许”。
// 只提升询问，不改变硬性拒绝：未获角色许可的工具不会被会话放行复活。
func resolveSessionAuthorization(decision types.PermissionDecision, authorized bool) types.PermissionDecision {
	if authorized && decision.Status == types.PermissionStatusNeedsConfirmation {
		decision.Status = types.PermissionStatusAllowed
		decision.Reason = "tool authorized for this session"
	}
	return decision
}

// rememberToolAuthorization 把“本会话内始终同意”落进会话放行清单。
// 会话身份缺失时无事可记；写入失败向上抛，不静默吞掉用户的放行意图。
func (s *system) rememberToolAuthorization(ctx context.Context, scope types.ToolRunScope, toolID string) error {
	if strings.TrimSpace(toolID) == "" || strings.TrimSpace(scope.SessionID) == "" {
		return nil
	}
	var err error
	if strings.TrimSpace(scope.WorkspaceID) != "" {
		_, err = s.storage.UpdateWorkspaceSessionToolAuthorization(ctx, strings.TrimSpace(scope.WorkspaceID), strings.TrimSpace(scope.RoleID), strings.TrimSpace(scope.SessionID), toolID, true)
	} else {
		_, err = s.storage.UpdateSessionToolAuthorization(ctx, strings.TrimSpace(scope.RoleID), strings.TrimSpace(scope.SessionID), toolID, true)
	}
	if err != nil {
		return toolStorageFailed("failed to remember session tool authorization", err)
	}
	return nil
}
