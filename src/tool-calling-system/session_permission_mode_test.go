package toolcalling

import (
	"context"
	"path/filepath"
	"testing"

	"eucli-box/pkg/types"
)

func newPermissionModeStorage(t *testing.T, tool types.ToolDefinition, workspaceDir string, session types.Session) *fakeToolStorage {
	t.Helper()
	storage := newFakeToolStorage()
	storage.workDirectory = t.TempDir()
	storage.tools[tool.ID] = tool
	if workspaceDir != "" {
		storage.workspaces["workspace-1"] = types.Workspace{
			ID:          "workspace-1",
			Name:        "Workspace",
			Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
		}
	}
	storage.sessions[session.ID] = session
	return storage
}

// TestSessionPermissionModeStrictRequiresConfirmationEvenForDirectAndAllowedPaths 验证严格档：
// 无论在工作区注册目录内、全局临时目录内，还是普通会话，也不论工具此前是否加入会话放行清单，
// 只要工具在角色白名单内，一律先进入确认；同意后正常就绪，拒绝则拒绝；不在白名单仍硬拒绝。
func TestSessionPermissionModeStrictRequiresConfirmationEvenForDirectAndAllowedPaths(t *testing.T) {
	workspaceDir := t.TempDir()
	tool := testFenceTool(t, nil)
	meta := types.PutSessionPermissionMode(
		types.PutSessionToolAuthorization(nil, tool.ID, true),
		types.SessionPermissionModeStrict,
	)
	session := types.Session{ID: "session-strict", Metadata: meta}
	storage := newPermissionModeStorage(t, tool, workspaceDir, session)
	globalTempDir := storage.workDirectory

	t.Run("inside workspace direct tool requires confirmation", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(workspaceDir, "inside.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || plan.Decision.Status != types.PermissionStatusNeedsConfirmation {
			t.Fatalf("strict mode must require confirmation inside workspace, got %#v", plan)
		}
		if isWorkspaceFenceDecision(plan.Decision) {
			t.Fatalf("inside workspace path should not be marked as workspace fence violation: %#v", plan.Decision)
		}
		approved, err := system.ApplyConfirmation(context.Background(), plan, types.ToolConfirmation{DecisionID: plan.Decision.ID, Approved: true})
		if err != nil {
			t.Fatalf("ApplyConfirmation() error = %v", err)
		}
		if approved.PlanStatus != types.ToolPlanStatusReady || approved.Decision.Status != types.PermissionStatusAllowed {
			t.Fatalf("approved strict plan should be ready, got %#v", approved)
		}
	})

	t.Run("global temp directory requires confirmation in strict mode", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-allow", ActionID: "a2", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(globalTempDir, "temp.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation {
			t.Fatalf("strict mode must require confirmation in global temp dir, got %#v", plan)
		}
	})

	t.Run("non-workspace session direct tool requires confirmation", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-allow", ActionID: "a3", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", SessionID: session.ID},
			types.ToolAction{ID: "a3", ToolName: tool.Name, Arguments: map[string]any{"path": "note.txt"}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation {
			t.Fatalf("strict mode must require confirmation in normal session, got %#v", plan)
		}
	})

	t.Run("outside workspace path reports workspace fence confirmation first", func(t *testing.T) {
		outsideDir := t.TempDir()
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-allow", ActionID: "a4", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a4", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "outside.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || !isWorkspaceFenceDecision(plan.Decision) {
			t.Fatalf("expected workspace fence confirmation for outside path in strict mode, got %#v", plan)
		}
		approved, err := system.ApplyConfirmation(context.Background(), plan, types.ToolConfirmation{DecisionID: plan.Decision.ID, Approved: true})
		if err != nil {
			t.Fatalf("ApplyConfirmation() error = %v", err)
		}
		if approved.PlanStatus != types.ToolPlanStatusReady {
			t.Fatalf("approving fence confirmation with direct role should execute without double-prompting, got %#v", approved)
		}
	})

	t.Run("role whitelist denial stays denied in strict mode", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-deny", ActionID: "a5", ToolName: tool.Name, Status: types.PermissionStatusDenied, Reason: "tool is not in role whitelist"},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a5", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(workspaceDir, "inside.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusDenied {
			t.Fatalf("disallowed tool must stay denied in strict mode, got %#v", plan)
		}
	})
}

// TestSessionPermissionModeAutoSkipsFenceAndRoleAskButPreservesWhitelistDenial 验证全自动档：
// 跳过工作区路径围栏与角色询问直接执行，但绝不复活角色白名单之外的禁用工具。
func TestSessionPermissionModeAutoSkipsFenceAndRoleAskButPreservesWhitelistDenial(t *testing.T) {
	workspaceDir := t.TempDir()
	outsideDir := t.TempDir()
	tool := testFenceTool(t, nil)
	session := types.Session{
		ID:       "session-auto",
		Metadata: types.PutSessionPermissionMode(nil, types.SessionPermissionModeAuto),
	}
	storage := newPermissionModeStorage(t, tool, workspaceDir, session)

	t.Run("outside workspace path and role ask mode run directly", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-ask", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusNeedsConfirmation, Reason: "tool requires user confirmation"},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "outside.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusReady || plan.Decision.Status != types.PermissionStatusAllowed {
			t.Fatalf("auto mode must allow outside path and role ask without confirmation, got %#v", plan)
		}
		if plan.WorkspaceFence != nil {
			t.Fatalf("auto mode should skip workspace fence evaluation, got %#v", plan.WorkspaceFence)
		}
	})

	t.Run("non-workspace session role ask mode runs directly", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-ask", ActionID: "a2", ToolName: tool.Name, Status: types.PermissionStatusNeedsConfirmation},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", SessionID: session.ID},
			types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": "note.txt"}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusReady || plan.Decision.Status != types.PermissionStatusAllowed {
			t.Fatalf("auto mode must allow normal session ask tool directly, got %#v", plan)
		}
	})

	t.Run("role whitelist denial stays denied in auto mode", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "d-deny", ActionID: "a3", ToolName: tool.Name, Status: types.PermissionStatusDenied, Reason: "tool is not in role whitelist"},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID},
			types.ToolAction{ID: "a3", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "outside.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusDenied || plan.Decision.Status != types.PermissionStatusDenied {
			t.Fatalf("auto mode must never revive tool outside role whitelist, got %#v", plan)
		}
	})
}

// TestSessionPermissionModeSwitchTakesEffectImmediately 验证同一会话切换档位后立即生效。
func TestSessionPermissionModeSwitchTakesEffectImmediately(t *testing.T) {
	workspaceDir := t.TempDir()
	outsideDir := t.TempDir()
	tool := testFenceTool(t, nil)
	session := types.Session{ID: "session-switch"}
	storage := newPermissionModeStorage(t, tool, workspaceDir, session)
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})
	scope := types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1", SessionID: session.ID}

	// 1. 默认标准档：工作区内直通，工作区外需确认。
	inStandard, err := system.Prepare(context.Background(), scope, types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(workspaceDir, "a.txt")}})
	if err != nil || inStandard.PlanStatus != types.ToolPlanStatusReady {
		t.Fatalf("standard inside = %#v err=%v", inStandard, err)
	}
	outStandard, err := system.Prepare(context.Background(), scope, types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "b.txt")}})
	if err != nil || outStandard.PlanStatus != types.ToolPlanStatusNeedsConfirmation {
		t.Fatalf("standard outside = %#v err=%v", outStandard, err)
	}

	// 2. 切到全自动：工作区外立刻直通。
	updated := storage.sessions[session.ID]
	updated.Metadata = types.PutSessionPermissionMode(updated.Metadata, types.SessionPermissionModeAuto)
	storage.sessions[session.ID] = updated
	outAuto, err := system.Prepare(context.Background(), scope, types.ToolAction{ID: "a3", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "b.txt")}})
	if err != nil || outAuto.PlanStatus != types.ToolPlanStatusReady {
		t.Fatalf("auto outside = %#v err=%v", outAuto, err)
	}

	// 3. 切到严格：工作区内也立刻需要确认。
	updated.Metadata = types.PutSessionPermissionMode(updated.Metadata, types.SessionPermissionModeStrict)
	storage.sessions[session.ID] = updated
	inStrict, err := system.Prepare(context.Background(), scope, types.ToolAction{ID: "a4", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(workspaceDir, "a.txt")}})
	if err != nil || inStrict.PlanStatus != types.ToolPlanStatusNeedsConfirmation {
		t.Fatalf("strict inside = %#v err=%v", inStrict, err)
	}
}
