package toolcalling

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"eucli-box/pkg/types"
)

func testFenceTool(t *testing.T, schemaProperties map[string]any) types.ToolDefinition {
	t.Helper()
	dir := t.TempDir()
	name := "tool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	executable := filepath.Join(dir, name)
	if err := os.WriteFile(executable, []byte("stub"), 0o755); err != nil {
		t.Fatalf("WriteFile(stub executable) error = %v", err)
	}
	tool := testTool(t, executable)
	if schemaProperties != nil {
		tool.InputSchema = map[string]any{"type": "object", "properties": schemaProperties}
	}
	return tool
}

// TestWorkspaceFenceAllowsDefaultGlobalTempDirectoryAcrossWorkspacesAndRoles 验证：
// 默认全局临时目录（eucli-box-temp）在任意注册工作区、任意角色下都由路径围栏直接放行，
// 无论访问目录根还是其下嵌套文件，且不污染工作区自身的注册目录事实。
func TestWorkspaceFenceAllowsDefaultGlobalTempDirectoryAcrossWorkspacesAndRoles(t *testing.T) {
	workspaceADir := t.TempDir()
	workspaceBDir := t.TempDir()
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workspaces["workspace-a"] = types.Workspace{
		ID:          "workspace-a",
		Name:        "Workspace A",
		Directories: []types.WorkspaceDirectory{{Path: workspaceADir, Alias: "alpha"}},
	}
	storage.workspaces["workspace-b"] = types.Workspace{
		ID:          "workspace-b",
		Name:        "Workspace B",
		Directories: []types.WorkspaceDirectory{{Path: workspaceBDir, Alias: "beta"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	defaultTempDir := types.DefaultToolWorkDirectory()
	cases := []struct {
		name        string
		workspaceID string
		roleID      string
		targetPath  string
	}{
		{
			name:        "workspace-a developer accesses nested file in default temp dir",
			workspaceID: "workspace-a",
			roleID:      "developer",
			targetPath:  filepath.Join(defaultTempDir, "nested", "scratch.txt"),
		},
		{
			name:        "workspace-b reviewer accesses default temp dir root",
			workspaceID: "workspace-b",
			roleID:      "reviewer",
			targetPath:  defaultTempDir,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := system.Prepare(
				context.Background(),
				types.ToolRunScope{RoleID: tc.roleID, WorkspaceID: tc.workspaceID},
				types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"action": "write", "path": tc.targetPath}},
			)
			if err != nil {
				t.Fatalf("Prepare() error = %v", err)
			}
			if plan.PlanStatus != types.ToolPlanStatusReady || plan.Decision.Status != types.PermissionStatusAllowed {
				t.Fatalf("expected ready/allowed plan, got status=%s decision=%#v", plan.PlanStatus, plan.Decision)
			}
			if plan.WorkspaceFence == nil || plan.WorkspaceFence.RequiresConfirmation {
				t.Fatalf("expected fence without confirmation, got %#v", plan.WorkspaceFence)
			}
			if len(plan.WorkspaceFence.Paths) != 1 || !plan.WorkspaceFence.Paths[0].WithinWorkspace {
				t.Fatalf("expected path within fence, got %#v", plan.WorkspaceFence.Paths)
			}
			if plan.WorkspaceFence.Paths[0].MatchedDirectoryAlias != globalToolWorkDirectoryAlias {
				t.Fatalf("matched alias = %q, want %q", plan.WorkspaceFence.Paths[0].MatchedDirectoryAlias, globalToolWorkDirectoryAlias)
			}
			if len(plan.WorkspaceFence.RegisteredDirectories) != 1 {
				t.Fatalf("registered directories should stay workspace-only, got %#v", plan.WorkspaceFence.RegisteredDirectories)
			}
		})
	}
}

// TestWorkspaceFenceFollowsConfiguredToolWorkDirectory 验证：
// 用户修改全局工具默认工作目录配置后，路径围栏自动跟随新配置目录（即便尚未在磁盘创建），
// 且旧默认目录不再被自动放行。
func TestWorkspaceFenceFollowsConfiguredToolWorkDirectory(t *testing.T) {
	workspaceDir := t.TempDir()
	customGlobalDir := filepath.Join(t.TempDir(), "custom-global-temp")
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = customGlobalDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	allowedPlan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(customGlobalDir, "sub", "note.md")}},
	)
	if err != nil {
		t.Fatalf("Prepare(custom global dir) error = %v", err)
	}
	if allowedPlan.PlanStatus != types.ToolPlanStatusReady || allowedPlan.WorkspaceFence == nil || allowedPlan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected custom global dir to pass fence, got %#v", allowedPlan)
	}

	blockedPlan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(types.DefaultToolWorkDirectory(), "old-default.txt")}},
	)
	if err != nil {
		t.Fatalf("Prepare(old default dir) error = %v", err)
	}
	if blockedPlan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || blockedPlan.WorkspaceFence == nil || !blockedPlan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected unconfigured default dir to require confirmation, got %#v", blockedPlan)
	}
}

// TestWorkspaceFenceAllowsGlobalTempDirectoryInWorkspaceWithoutRegisteredDirectories 验证：
// 工作区尚未登记任何目录时，相对路径与工具执行侧一致以全局工具默认工作目录为基准，
// 落在该目录内直接放行，逃逸出去仍按无注册目录原因拦截。
func TestWorkspaceFenceAllowsGlobalTempDirectoryInWorkspaceWithoutRegisteredDirectories(t *testing.T) {
	globalTempDir := t.TempDir()
	outsideDir := t.TempDir()
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["empty-ws"] = types.Workspace{ID: "empty-ws", Name: "Empty Workspace"}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	relPlan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "empty-ws"},
		types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": "scratch.txt"}},
	)
	if err != nil {
		t.Fatalf("Prepare(relative in empty ws) error = %v", err)
	}
	if relPlan.PlanStatus != types.ToolPlanStatusReady || relPlan.WorkspaceFence == nil || relPlan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected relative path inside global temp dir to pass, got %#v", relPlan)
	}

	absPlan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "empty-ws"},
		types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(globalTempDir, "out.txt")}},
	)
	if err != nil {
		t.Fatalf("Prepare(absolute global temp in empty ws) error = %v", err)
	}
	if absPlan.PlanStatus != types.ToolPlanStatusReady || absPlan.WorkspaceFence == nil || absPlan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected absolute global temp path to pass, got %#v", absPlan)
	}

	outsidePlan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "empty-ws"},
		types.ToolAction{ID: "a3", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(outsideDir, "secret.txt")}},
	)
	if err != nil {
		t.Fatalf("Prepare(outside in empty ws) error = %v", err)
	}
	if outsidePlan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || outsidePlan.WorkspaceFence == nil || !outsidePlan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected outside path to require confirmation, got %#v", outsidePlan)
	}
	if len(outsidePlan.WorkspaceFence.Paths) != 1 || outsidePlan.WorkspaceFence.Paths[0].Reason != "workspace has no registered directories" {
		t.Fatalf("unexpected outside fence path reason = %#v", outsidePlan.WorkspaceFence.Paths)
	}
}

// TestWorkspaceFenceStillBlocksEscapeAndSiblingPrefixOfGlobalTempDirectory 验证：
// 逃逸到全局临时目录之外（.. 穿越、同前缀兄弟目录、其他任意目录）仍必须触发确认。
func TestWorkspaceFenceStillBlocksEscapeAndSiblingPrefixOfGlobalTempDirectory(t *testing.T) {
	parentDir := t.TempDir()
	workspaceDir := t.TempDir()
	globalTempDir := filepath.Join(parentDir, "eucli-box-temp")
	siblingPrefixDir := filepath.Join(parentDir, "eucli-box-temp-evil")
	if err := os.MkdirAll(globalTempDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(globalTempDir) error = %v", err)
	}
	if err := os.MkdirAll(siblingPrefixDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(siblingPrefixDir) error = %v", err)
	}
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	cases := []struct {
		name string
		path string
	}{
		{name: "parent traversal from global temp dir", path: filepath.Join(globalTempDir, "..", "escape.txt")},
		{name: "sibling directory with shared prefix", path: filepath.Join(siblingPrefixDir, "secret.txt")},
		{name: "unrelated outside directory", path: filepath.Join(t.TempDir(), "other.txt")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := system.Prepare(
				context.Background(),
				types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
				types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": tc.path}},
			)
			if err != nil {
				t.Fatalf("Prepare() error = %v", err)
			}
			if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || plan.WorkspaceFence == nil || !plan.WorkspaceFence.RequiresConfirmation {
				t.Fatalf("expected confirmation for %q, got %#v", tc.path, plan)
			}
		})
	}
}

// TestWorkspaceFenceBlocksSymlinkEscapeInsideGlobalTempDirectory 验证：
// 全局临时目录内的符号链接若指向围栏之外，真实路径解析后仍必须被围栏拦截。
func TestWorkspaceFenceBlocksSymlinkEscapeInsideGlobalTempDirectory(t *testing.T) {
	workspaceDir := t.TempDir()
	globalTempDir := t.TempDir()
	outsideDir := t.TempDir()
	linkPath := filepath.Join(globalTempDir, "escape-link")
	if err := os.Symlink(outsideDir, linkPath); err != nil {
		t.Skipf("symlink creation unavailable in current environment: %v", err)
	}
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	plan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(linkPath, "secret.txt")}},
	)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || plan.WorkspaceFence == nil || !plan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected symlink escape to require confirmation, got %#v", plan)
	}
}

// TestWorkspaceFenceRequiresConfirmationWhenAnyMultiPathArgumentIsOutside 验证：
// 多个 filepath 参数同时传入时，即使一个落在全局临时目录内，只要另一路径越界仍需确认。
func TestWorkspaceFenceRequiresConfirmationWhenAnyMultiPathArgumentIsOutside(t *testing.T) {
	workspaceDir := t.TempDir()
	globalTempDir := t.TempDir()
	outsideDir := t.TempDir()
	tool := testFenceTool(t, map[string]any{
		"source": map[string]any{"type": "string", "format": "filepath"},
		"target": map[string]any{"type": "string", "format": "filepath"},
	})

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	plan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{
			ID:       "a1",
			ToolName: tool.Name,
			Arguments: map[string]any{
				"source": filepath.Join(globalTempDir, "in.txt"),
				"target": filepath.Join(outsideDir, "out.txt"),
			},
		},
	)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || plan.WorkspaceFence == nil || !plan.WorkspaceFence.RequiresConfirmation {
		t.Fatalf("expected confirmation when one path is outside, got %#v", plan)
	}
	if len(plan.WorkspaceFence.Paths) != 2 {
		t.Fatalf("expected 2 evaluated paths, got %#v", plan.WorkspaceFence.Paths)
	}
	if !plan.WorkspaceFence.Paths[0].WithinWorkspace || plan.WorkspaceFence.Paths[1].WithinWorkspace {
		t.Fatalf("expected source within fence and target outside, got %#v", plan.WorkspaceFence.Paths)
	}
}

// TestWorkspaceFenceGlobalTempDirectoryPreservesRolePolicyOrthogonality 验证：
// 路径围栏放行全局临时目录后，角色工具策略层保持正交：
// 角色设为询问时继续走角色确认（非围栏拦截），角色白名单拒绝时照常拒绝。
func TestWorkspaceFenceGlobalTempDirectoryPreservesRolePolicyOrthogonality(t *testing.T) {
	workspaceDir := t.TempDir()
	globalTempDir := t.TempDir()
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}

	t.Run("role ask mode proceeds without workspace fence block", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "role-ask", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusNeedsConfirmation, Reason: "tool requires user confirmation"},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "cautious-role", WorkspaceID: "workspace-1"},
			types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(globalTempDir, "temp.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusNeedsConfirmation || plan.Decision.ID != "role-ask" {
			t.Fatalf("expected role-ask decision, got %#v", plan)
		}
		if isWorkspaceFenceDecision(plan.Decision) {
			t.Fatalf("decision should come from role policy, not workspace fence: %#v", plan.Decision)
		}
		if plan.WorkspaceFence == nil || plan.WorkspaceFence.RequiresConfirmation {
			t.Fatalf("expected workspace fence to pass, got %#v", plan.WorkspaceFence)
		}
	})

	t.Run("role whitelist denial stays denied", func(t *testing.T) {
		system := newTestToolSystem(t, &fakePermission{
			decision: types.PermissionDecision{ID: "role-deny", ActionID: "a2", ToolName: tool.Name, Status: types.PermissionStatusDenied, Reason: "tool is not in role whitelist"},
		}, storage, Config{})

		plan, err := system.Prepare(
			context.Background(),
			types.ToolRunScope{RoleID: "restricted-role", WorkspaceID: "workspace-1"},
			types.ToolAction{ID: "a2", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(globalTempDir, "temp.txt")}},
		)
		if err != nil {
			t.Fatalf("Prepare() error = %v", err)
		}
		if plan.PlanStatus != types.ToolPlanStatusDenied || plan.Decision.ID != "role-deny" {
			t.Fatalf("expected role-deny plan, got %#v", plan)
		}
	})
}

// TestWorkspaceFencePrefersWorkspaceAliasWhenRegisteredDirectoryOverlapsGlobalTemp 验证：
// 当工作区自身注册的目录与全局临时目录重合或为其子目录时，优先匹配工作区自定义别名。
func TestWorkspaceFencePrefersWorkspaceAliasWhenRegisteredDirectoryOverlapsGlobalTemp(t *testing.T) {
	globalTempDir := t.TempDir()
	subDir := filepath.Join(globalTempDir, "project")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectory = globalTempDir
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: subDir, Alias: "custom-ws-alias"}},
	}
	system := newTestToolSystem(t, &fakePermission{
		decision: types.PermissionDecision{ID: "d-allow", ActionID: "a1", ToolName: tool.Name, Status: types.PermissionStatusAllowed},
	}, storage, Config{})

	plan, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": filepath.Join(subDir, "inside.txt")}},
	)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.PlanStatus != types.ToolPlanStatusReady || plan.WorkspaceFence == nil || len(plan.WorkspaceFence.Paths) != 1 {
		t.Fatalf("unexpected plan = %#v", plan)
	}
	if plan.WorkspaceFence.Paths[0].MatchedDirectoryAlias != "custom-ws-alias" {
		t.Fatalf("matched alias = %q, want %q", plan.WorkspaceFence.Paths[0].MatchedDirectoryAlias, "custom-ws-alias")
	}
}

// TestWorkspaceFenceFailsFastWhenToolWorkDirectoryConfigLoadFails 验证：
// 读取全局工具默认工作目录配置失败时快速失败，不静默吞错。
func TestWorkspaceFenceFailsFastWhenToolWorkDirectoryConfigLoadFails(t *testing.T) {
	workspaceDir := t.TempDir()
	tool := testFenceTool(t, nil)

	storage := newFakeToolStorage()
	storage.tools[tool.ID] = tool
	storage.workDirectoryErr = errors.New("disk read failed")
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "Workspace",
		Directories: []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "work"}},
	}
	system := newTestToolSystem(t, &fakePermission{}, storage, Config{})

	_, err := system.Prepare(
		context.Background(),
		types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"},
		types.ToolAction{ID: "a1", ToolName: tool.Name, Arguments: map[string]any{"path": "inside.txt"}},
	)
	assertAppErrorCode(t, err, "tool.storage_failed")
}
