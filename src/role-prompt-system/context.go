package roleprompt

import (
	"context"
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/workspaceprompt"
)

func (s *system) BuildContext(ctx context.Context, roleID string, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error) {
	role, err := s.LoadRole(ctx, roleID)
	if err != nil {
		return types.RoleContext{}, err
	}
	// 运行期只守角色自身的结构约束：模型坐标可用性属于保存时的职责，
	// 在这里重复校验会白白吃掉模型组的轮询顺序。
	if err := validateRoleShape(role); err != nil {
		return types.RoleContext{}, err
	}
	if strings.TrimSpace(session.WorkspaceID) != "" {
		return s.buildWorkspaceContext(ctx, role, session, tools)
	}
	if session.RoleID == "" || session.RoleID != roleID {
		return types.RoleContext{}, roleInvalid("session role does not match requested role", nil)
	}
	return types.RoleContext{
		RoleID:             role.ID,
		RoleName:           role.Name,
		Prompts:            sortedPrompts(role.Prompts),
		ModelConfig:        role.ModelConfig,
		Messages:           cloneMessages(session.Messages),
		ToolPolicy:         cloneToolPolicy(role.ToolPolicy),
		HookPromptPresetID: strings.TrimSpace(role.HookPromptPresetID),
		Tools:              cloneTools(tools),
		NativeTools:        filterToolsByNames(tools, role.ToolPolicy.NativeTools),
	}, nil
}

func (s *system) buildWorkspaceContext(ctx context.Context, role types.Role, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error) {
	if session.RoleID == "" || session.RoleID != role.ID {
		return types.RoleContext{}, roleInvalid("workspace session role does not match requested role", nil)
	}
	workspace, err := s.storage.LoadWorkspace(ctx, session.WorkspaceID)
	if err != nil {
		return types.RoleContext{}, roleStorageFailed("failed to load workspace", err)
	}
	return types.RoleContext{
		RoleID:             role.ID,
		RoleName:           role.Name,
		Prompts:            workspaceContextPrompts(workspace, role),
		ModelConfig:        role.ModelConfig,
		Messages:           cloneMessages(session.Messages),
		ToolPolicy:         cloneToolPolicy(role.ToolPolicy),
		HookPromptPresetID: strings.TrimSpace(role.HookPromptPresetID),
		Tools:              cloneTools(tools),
		NativeTools:        filterToolsByNames(tools, role.ToolPolicy.NativeTools),
	}, nil
}

func workspaceContextPrompts(workspace types.Workspace, role types.Role) []types.PromptMessage {
	rolePrompts := sortedPrompts(role.Prompts)
	workspacePrompt := workspaceprompt.Content(workspace)
	if workspacePrompt == "" {
		return rolePrompts
	}
	now := time.Now().UTC()
	prompts := make([]types.PromptMessage, 0, len(rolePrompts)+1)
	prompts = append(prompts, rolePrompts...)
	order := 0
	if len(rolePrompts) > 0 {
		order = rolePrompts[len(rolePrompts)-1].Order + 1
	}
	prompts = append(prompts, types.PromptMessage{ID: "workspace-" + workspace.ID + "-prompt", Role: "system", Content: workspacePrompt, Order: order, CreatedAt: now, UpdatedAt: now})
	return prompts
}

func cloneMessages(messages []types.Message) []types.Message {
	result := make([]types.Message, len(messages))
	copy(result, messages)
	return result
}

func cloneTools(tools []types.ToolDefinition) []types.ToolDefinition {
	result := make([]types.ToolDefinition, len(tools))
	copy(result, tools)
	return result
}

func filterToolsByNames(tools []types.ToolDefinition, names []string) []types.ToolDefinition {
	if len(tools) == 0 || len(names) == 0 {
		return nil
	}
	byName := map[string]types.ToolDefinition{}
	for _, tool := range tools {
		if id := cleanName(tool.ID); id != "" {
			byName[id] = tool
		}
		if name := cleanName(tool.Name); name != "" {
			byName[name] = tool
		}
	}
	result := make([]types.ToolDefinition, 0, len(names))
	seen := map[string]struct{}{}
	for _, name := range names {
		name = cleanName(name)
		tool, ok := byName[name]
		if !ok {
			continue
		}
		key := cleanName(tool.Name)
		if key == "" {
			key = cleanName(tool.ID)
		}
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, tool)
	}
	return result
}

func cleanName(value string) string {
	return strings.TrimSpace(value)
}
