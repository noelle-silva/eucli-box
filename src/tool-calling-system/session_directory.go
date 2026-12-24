package toolcalling

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

// readSessionDirectory 返回指定角色（或当前作用域）的会话摘要清单。
func (c *capabilitySession) readSessionDirectory(ctx context.Context, payload json.RawMessage) toolcontrol.CapabilityResult {
	var request types.ToolSessionDirectoryRequest
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &request); err != nil {
			return capabilityFailed("会话列表请求格式无效")
		}
	}
	roleID := strings.TrimSpace(request.RoleID)
	if roleID == "" {
		roleID = strings.TrimSpace(c.plan.Scope.RoleID)
	}
	if roleID == "" {
		return capabilityFailed("会话列表请求缺少角色标识")
	}
	workspaceID := strings.TrimSpace(request.WorkspaceID)
	if workspaceID == "" && strings.TrimSpace(request.RoleID) == "" {
		workspaceID = strings.TrimSpace(c.plan.Scope.WorkspaceID)
	}
	var (
		summaries []types.SessionSummary
		err       error
	)
	if workspaceID != "" {
		summaries, err = c.storage.ListWorkspaceSessions(ctx, workspaceID, roleID)
	} else {
		summaries, err = c.storage.ListSessions(ctx, roleID)
	}
	if err != nil {
		return capabilityFailed("读取会话列表失败：" + err.Error())
	}
	sessions := make([]types.ToolSessionSummaryInfo, 0, len(summaries))
	for _, summary := range summaries {
		updatedAt := ""
		if !summary.UpdatedAt.IsZero() {
			updatedAt = summary.UpdatedAt.UTC().Format(time.RFC3339)
		}
		sessions = append(sessions, types.ToolSessionSummaryInfo{
			ID:           summary.ID,
			RoleID:       summary.RoleID,
			WorkspaceID:  summary.WorkspaceID,
			Title:        summary.Title,
			MessageCount: summary.MessageCount,
			UpdatedAt:    updatedAt,
		})
	}
	return capabilitySuccess(types.ToolSessionDirectoryResult{
		WorkspaceID: workspaceID,
		RoleID:      roleID,
		Sessions:    sessions,
	})
}
