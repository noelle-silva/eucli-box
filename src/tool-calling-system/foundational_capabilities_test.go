package toolcalling

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

func foundationalCapabilitiesTool() types.ToolDefinition {
	return types.ToolDefinition{
		ID:   "foundational-worker",
		Name: "foundational-worker",
		Capabilities: []types.ToolCapability{
			{ID: types.ToolCapabilityWorkspaceDirectory, Access: types.ToolCapabilityAccessRead, Name: "读取工作区名册"},
			{ID: types.ToolCapabilitySessionDirectory, Access: types.ToolCapabilityAccessRead, Name: "读取会话列表"},
			{ID: types.ToolCapabilitySessionMessages, Access: types.ToolCapabilityAccessRead, Name: "读取会话消息"},
			{ID: types.ToolCapabilityRoleProfile, Access: types.ToolCapabilityAccessRead, Name: "读取角色详情"},
		},
	}
}

func decodeCapabilityPayload[T any](t *testing.T, result toolcontrol.CapabilityResult) T {
	t.Helper()
	if result.Status != toolcontrol.CapabilityStatusSuccess {
		t.Fatalf("capability result = %#v", result)
	}
	raw, err := json.Marshal(result.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return out
}

func TestWorkspaceDirectoryCapabilityListsWorkspaces(t *testing.T) {
	storage := newFakeToolStorage()
	storage.workspaces["ws-b"] = types.Workspace{ID: "ws-b", Name: "Beta", Description: "第二工作区", Directories: []types.WorkspaceDirectory{{Path: "/b", Alias: "b"}}}
	storage.workspaces["ws-a"] = types.Workspace{ID: "ws-a", Name: "Alpha", Description: "第一工作区", Directories: []types.WorkspaceDirectory{{Path: "/a1", Alias: "a1"}, {Path: "/a2", Alias: "a2"}}}
	session := newCapabilitySession(capabilityTestPlan(storage, foundationalCapabilitiesTool()), storage, nil, nil)

	res := session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilityWorkspaceDirectory,
		Access:     types.ToolCapabilityAccessRead,
	})
	directory := decodeCapabilityPayload[types.ToolWorkspaceDirectoryResult](t, res)
	if len(directory.Workspaces) != 2 {
		t.Fatalf("workspaces = %#v", directory.Workspaces)
	}
	if directory.Workspaces[0].ID != "ws-a" || directory.Workspaces[0].DirectoryCount != 2 || directory.Workspaces[0].Description != "第一工作区" {
		t.Fatalf("first workspace = %#v", directory.Workspaces[0])
	}
	if directory.Workspaces[1].ID != "ws-b" || directory.Workspaces[1].DirectoryCount != 1 {
		t.Fatalf("second workspace = %#v", directory.Workspaces[1])
	}
}

func TestSessionDirectoryCapabilityListsRoleAndWorkspaceSessions(t *testing.T) {
	storage := newFakeToolStorage()
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	storage.sessions["s-role-1"] = types.Session{ID: "s-role-1", RoleID: "developer", Title: "全局会话1", Messages: []types.Message{{ID: "m1"}}, UpdatedAt: now}
	storage.sessions["s-ws-1"] = types.Session{ID: "s-ws-1", WorkspaceID: "ws-1", RoleID: "developer", Title: "工作区会话1", Messages: []types.Message{{ID: "m1"}, {ID: "m2"}}, UpdatedAt: now}

	plan := capabilityTestPlan(storage, foundationalCapabilitiesTool())
	plan.Scope = types.ToolRunScope{RoleID: "developer", SessionID: "s-role-1"}
	session := newCapabilitySession(plan, storage, nil, nil)

	// 留空参数默认取当前执行作用域（developer 非工作区）。
	roleList := decodeCapabilityPayload[types.ToolSessionDirectoryResult](t, session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilitySessionDirectory,
		Access:     types.ToolCapabilityAccessRead,
	}))
	if roleList.RoleID != "developer" || roleList.WorkspaceID != "" || len(roleList.Sessions) != 1 || roleList.Sessions[0].ID != "s-role-1" {
		t.Fatalf("role session directory = %#v", roleList)
	}

	// 显式指定工作区与角色。
	wsPayload, _ := json.Marshal(types.ToolSessionDirectoryRequest{WorkspaceID: "ws-1", RoleID: "developer"})
	wsList := decodeCapabilityPayload[types.ToolSessionDirectoryResult](t, session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilitySessionDirectory,
		Access:     types.ToolCapabilityAccessRead,
		Payload:    wsPayload,
	}))
	if wsList.WorkspaceID != "ws-1" || len(wsList.Sessions) != 1 || wsList.Sessions[0].ID != "s-ws-1" || wsList.Sessions[0].MessageCount != 2 {
		t.Fatalf("workspace session directory = %#v", wsList)
	}
}

func TestSessionMessagesCapabilityReadsAndPaginatesMessages(t *testing.T) {
	storage := newFakeToolStorage()
	t1 := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	storage.sessions["session-1"] = types.Session{
		ID:     "session-1",
		RoleID: "developer",
		Title:  "需求讨论",
		Messages: []types.Message{
			{ID: "m1", Type: "user", Content: "第一句", CreatedAt: t1},
			{ID: "m2", Type: "assistant", Content: "第二句", Attachments: []types.MessageAttachment{{ID: "att-1", Kind: "image"}}, CreatedAt: t1.Add(time.Minute)},
			{ID: "m3", Type: "user", Content: "第三句", CreatedAt: t1.Add(2 * time.Minute)},
		},
	}
	session := newCapabilitySession(capabilityTestPlan(storage, foundationalCapabilitiesTool()), storage, nil, nil)

	// 分页读取：offset=1, limit=1。
	payload, _ := json.Marshal(types.ToolSessionMessagesRequest{Offset: 1, Limit: 1})
	page := decodeCapabilityPayload[types.ToolSessionMessagesResult](t, session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilitySessionMessages,
		Access:     types.ToolCapabilityAccessRead,
		Payload:    payload,
	}))
	if page.SessionID != "session-1" || page.Total != 3 || !page.HasMore || len(page.Messages) != 1 {
		t.Fatalf("page = %#v", page)
	}
	if page.Messages[0].ID != "m2" || page.Messages[0].Content != "第二句" || page.Messages[0].AttachmentCount != 1 {
		t.Fatalf("message[0] = %#v", page.Messages[0])
	}

	// 负偏移必须快速失败。
	badPayload, _ := json.Marshal(types.ToolSessionMessagesRequest{Offset: -1})
	badRes := session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilitySessionMessages,
		Access:     types.ToolCapabilityAccessRead,
		Payload:    badPayload,
	})
	if badRes.Status != toolcontrol.CapabilityStatusFailed {
		t.Fatalf("negative offset must fail, got %#v", badRes)
	}
}

func TestRoleProfileCapabilityReadsRoleDetails(t *testing.T) {
	storage := newFakeToolStorage()
	storage.roles["developer"] = types.Role{
		ID:          "developer",
		Name:        "研发助手",
		Description: "负责写代码与测试",
		ToolPolicy:  types.ToolPolicy{Tools: []string{"file_reader", "shell_command"}},
		Prompts:     []types.PromptMessage{{ID: "p1", Role: "system", Content: "hi"}},
	}
	session := newCapabilitySession(capabilityTestPlan(storage, foundationalCapabilitiesTool()), storage, nil, nil)

	// 留空 roleId 默认读取当前执行角色详情。
	profile := decodeCapabilityPayload[types.ToolRoleProfileResult](t, session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilityRoleProfile,
		Access:     types.ToolCapabilityAccessRead,
	}))
	if profile.ID != "developer" || profile.Name != "研发助手" || profile.Description != "负责写代码与测试" || len(profile.Tools) != 2 || profile.PromptCount != 1 {
		t.Fatalf("role profile = %#v", profile)
	}

	// 不存在的角色应明确失败。
	missingPayload, _ := json.Marshal(types.ToolRoleProfileRequest{RoleID: "missing-role"})
	res := session.handle(context.Background(), toolcontrol.CapabilityRequest{
		Capability: types.ToolCapabilityRoleProfile,
		Access:     types.ToolCapabilityAccessRead,
		Payload:    missingPayload,
	})
	if res.Status != toolcontrol.CapabilityStatusFailed {
		t.Fatalf("missing role must fail, got %#v", res)
	}
}

func TestFoundationalCapabilitiesRespectExplicitDisable(t *testing.T) {
	storage := newFakeToolStorage()
	tool := foundationalCapabilitiesTool()
	tool.CapabilityGrants = map[string]bool{
		types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspaceDirectory, types.ToolCapabilityAccessRead): false,
		types.ToolCapabilityGrantKey(types.ToolCapabilitySessionDirectory, types.ToolCapabilityAccessRead):   false,
		types.ToolCapabilityGrantKey(types.ToolCapabilitySessionMessages, types.ToolCapabilityAccessRead):    false,
		types.ToolCapabilityGrantKey(types.ToolCapabilityRoleProfile, types.ToolCapabilityAccessRead):        false,
	}
	session := newCapabilitySession(capabilityTestPlan(storage, tool), storage, nil, nil)

	for _, id := range []string{
		types.ToolCapabilityWorkspaceDirectory,
		types.ToolCapabilitySessionDirectory,
		types.ToolCapabilitySessionMessages,
		types.ToolCapabilityRoleProfile,
	} {
		res := session.handle(context.Background(), toolcontrol.CapabilityRequest{
			Capability: id,
			Access:     types.ToolCapabilityAccessRead,
		})
		if res.Status != toolcontrol.CapabilityStatusDenied || res.Error != toolcontrol.CapabilityDeniedMessage {
			t.Fatalf("disabled capability %s must be denied, got %#v", id, res)
		}
	}
}
