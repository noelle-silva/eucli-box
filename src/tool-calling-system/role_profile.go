package toolcalling

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

// readRoleProfile 返回单个角色的只读详情概况（不含敏感信息或原始提示词正文）。
func (c *capabilitySession) readRoleProfile(ctx context.Context, payload json.RawMessage) toolcontrol.CapabilityResult {
	var request types.ToolRoleProfileRequest
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &request); err != nil {
			return capabilityFailed("角色详情请求格式无效")
		}
	}
	roleID := strings.TrimSpace(request.RoleID)
	if roleID == "" {
		roleID = strings.TrimSpace(c.plan.Scope.RoleID)
	}
	if roleID == "" {
		return capabilityFailed("角色详情请求缺少角色标识")
	}
	role, err := c.storage.LoadRole(ctx, roleID)
	if err != nil {
		return capabilityFailed("读取角色详情失败：" + err.Error())
	}
	tools := append([]string(nil), role.ToolPolicy.Tools...)
	return capabilitySuccess(types.ToolRoleProfileResult{
		ID:          role.ID,
		Name:        role.Name,
		Description: role.Description,
		Tools:       tools,
		PromptCount: len(role.Prompts),
	})
}
