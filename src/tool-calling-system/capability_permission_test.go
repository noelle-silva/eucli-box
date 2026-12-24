package toolcalling

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

// TestCapabilityPermissionLayerGovernsInjectionAndRequestUniformly 钉住核心设计：
// 注入型能力与主动索取型能力彻底同构，均经过同一道权限中间层；
// 默认全部开启，显式关闭后注入不再注入、运行时请求直接拒绝。
func TestCapabilityPermissionLayerGovernsInjectionAndRequestUniformly(t *testing.T) {
	storage := newFakeToolStorage()
	storage.workspaces["workspace-1"] = types.Workspace{
		ID:          "workspace-1",
		Name:        "工作区",
		Directories: []types.WorkspaceDirectory{{Path: t.TempDir(), Alias: "work"}},
	}

	wsExec := workspaceEchoTool(t)
	wsTool := testTool(t, wsExec)
	wsKey := types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspace, types.ToolCapabilityAccessRead)

	// 1. 默认开启：启动注入工作区上下文 + 运行时允许读取工作区。
	sys := newTestToolSystem(t, &fakePermission{}, storage, Config{})
	plan := allowedPlan(wsTool, wsExec)
	plan.Scope = types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"}
	result, err := sys.Execute(context.Background(), plan)
	if err != nil {
		t.Fatalf("Execute(default-enabled workspace) error = %v", err)
	}
	if result.Content != "workspace-1" {
		t.Fatalf("default-enabled workspace must be injected, got %q", result.Content)
	}
	capSession := newCapabilitySession(plan, storage, nil, nil)
	capRes := capSession.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilityWorkspace,
		Access:     types.ToolCapabilityAccessRead,
	})
	if capRes.Status != toolcontrol.CapabilityStatusSuccess {
		t.Fatalf("default-enabled runtime workspace:read must succeed, got %#v", capRes)
	}

	// 2. 显式关闭注入类能力：启动不再注入 + 运行时请求返回统一拒绝。
	disabledWS := wsTool
	disabledWS.CapabilityGrants = map[string]bool{wsKey: false}
	disabledPlan := allowedPlan(disabledWS, wsExec)
	disabledPlan.Scope = types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"}
	result, err = sys.Execute(context.Background(), disabledPlan)
	if err != nil {
		t.Fatalf("Execute(disabled workspace) error = %v", err)
	}
	if result.Content != "" {
		t.Fatalf("disabled workspace capability must not inject workspace, got %q", result.Content)
	}
	disabledSession := newCapabilitySession(disabledPlan, storage, nil, nil)
	capRes = disabledSession.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilityWorkspace,
		Access:     types.ToolCapabilityAccessRead,
	})
	if capRes.Status != toolcontrol.CapabilityStatusDenied || capRes.Error != toolcontrol.CapabilityDeniedMessage {
		t.Fatalf("disabled runtime workspace:read must be denied, got %#v", capRes)
	}

	// 3. 纯注入能力 workspace-identity 同样受同一权限层控制。
	idExec := workspaceIdentityEchoTool(t)
	idTool := testTool(t, idExec)
	idTool.Capabilities = []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspaceIdentity, Access: types.ToolCapabilityAccessRead, Name: "工作区标识"},
	}
	idKey := types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspaceIdentity, types.ToolCapabilityAccessRead)
	idTool.CapabilityGrants = map[string]bool{idKey: false}
	idPlan := allowedPlan(idTool, idExec)
	idPlan.Scope = types.ToolRunScope{RoleID: "developer", WorkspaceID: "workspace-1"}
	result, err = sys.Execute(context.Background(), idPlan)
	if err != nil {
		t.Fatalf("Execute(disabled workspace-identity) error = %v", err)
	}
	if result.Content != "" {
		t.Fatalf("disabled workspace-identity must not inject workspaceId, got %q", result.Content)
	}
}

// TestSaveToolUserSettingsAllowsTogglingInjectedCapabilities 验证设置接口对注入类与索取类能力
// 一视同仁：所有工具声明的能力均可独立开关，加载时返回完整的已解析开关映射。
func TestSaveToolUserSettingsAllowsTogglingInjectedCapabilities(t *testing.T) {
	storage := newFakeToolStorage()
	tool := testTool(t, buildTool(t, `package main
func main() {}
`))
	tool.Capabilities = []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspace, Access: types.ToolCapabilityAccessRead, Name: "工作区路径"},
		{ID: types.ToolCapabilitySessionMessages, Access: types.ToolCapabilityAccessRead, Name: "读取会话消息"},
	}
	storage.tools[tool.ID] = tool
	sys := newTestToolSystem(t, &fakePermission{}, storage, Config{})

	wsKey := types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspace, types.ToolCapabilityAccessRead)
	msgKey := types.ToolCapabilityGrantKey(types.ToolCapabilitySessionMessages, types.ToolCapabilityAccessRead)

	// 初始加载：所有声明能力默认全开，且全部标记为 grantRequired=true。
	loaded, err := sys.LoadTool(context.Background(), tool.ID)
	if err != nil {
		t.Fatalf("LoadTool() error = %v", err)
	}
	if !loaded.CapabilityGrants[wsKey] || !loaded.CapabilityGrants[msgKey] {
		t.Fatalf("initial capabilityGrants must default to all true, got %#v", loaded.CapabilityGrants)
	}
	for _, capability := range loaded.Capabilities {
		if !capability.GrantRequired {
			t.Fatalf("every declared capability must have GrantRequired=true: %#v", capability)
		}
	}

	// 关闭注入类能力 workspace:read，同时保持 session-messages:read 开启。
	updated, err := sys.SaveToolUserSettings(context.Background(), tool.ID, types.ToolUserSettings{
		UserConfig: map[string]any{},
		CapabilityGrants: map[string]bool{
			wsKey:  false,
			msgKey: true,
		},
	})
	if err != nil {
		t.Fatalf("SaveToolUserSettings(disable workspace) error = %v", err)
	}
	if updated.CapabilityGrants[wsKey] != false || updated.CapabilityGrants[msgKey] != true {
		t.Fatalf("updated capabilityGrants = %#v", updated.CapabilityGrants)
	}
}

// TestCapabilityPermissionDecisionDistinguishesUndeclaredDeniedAndAllowed 验证中间层三态裁决。
func TestCapabilityPermissionDecisionDistinguishesUndeclaredDeniedAndAllowed(t *testing.T) {
	msgKey := types.ToolCapabilityGrantKey(types.ToolCapabilitySessionMessages, types.ToolCapabilityAccessRead)
	tool := types.ToolDefinition{
		ID: "demo",
		Capabilities: []types.ToolCapability{
			{ID: types.ToolCapabilitySessionMessages, Access: types.ToolCapabilityAccessRead, Name: "读取会话消息"},
		},
	}

	if d := evaluateToolCapabilityPermission(tool, types.ToolCapabilityRoleProfile, types.ToolCapabilityAccessRead); d.Allowed || d.Status != capabilityPermissionUndeclared || !strings.Contains(d.Message, "未声明") {
		t.Fatalf("undeclared decision = %#v", d)
	}
	if d := evaluateToolCapabilityPermission(tool, types.ToolCapabilitySessionMessages, types.ToolCapabilityAccessRead); !d.Allowed || d.Status != capabilityPermissionAllowed {
		t.Fatalf("default allowed decision = %#v", d)
	}

	tool.CapabilityGrants = map[string]bool{msgKey: false}
	if d := evaluateToolCapabilityPermission(tool, types.ToolCapabilitySessionMessages, types.ToolCapabilityAccessRead); d.Allowed || d.Status != capabilityPermissionDenied {
		t.Fatalf("disabled decision = %#v", d)
	}

	// 通过 runtime handle 验证拒绝原因一致。
	storage := newFakeToolStorage()
	session := newCapabilitySession(capabilityTestPlan(storage, tool), storage, nil, nil)
	res := session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilitySessionMessages,
		Access:     types.ToolCapabilityAccessRead,
		Payload:    json.RawMessage(`{}`),
	})
	if res.Status != toolcontrol.CapabilityStatusDenied || res.Error != toolcontrol.CapabilityDeniedMessage {
		t.Fatalf("handle denied result = %#v", res)
	}
}
