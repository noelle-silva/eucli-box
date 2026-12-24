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

const (
	defaultSessionMessagesLimit = 50
	maxSessionMessagesLimit     = 200
)

// readSessionMessages 按作用域与分页范围读取会话历史消息的只读投影。
func (c *capabilitySession) readSessionMessages(ctx context.Context, payload json.RawMessage) toolcontrol.CapabilityResult {
	var request types.ToolSessionMessagesRequest
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &request); err != nil {
			return capabilityFailed("会话消息读取请求格式无效")
		}
	}
	if request.Offset < 0 {
		return capabilityFailed("会话消息读取偏移量不能为负数")
	}
	limit := request.Limit
	if limit < 0 {
		return capabilityFailed("会话消息读取条数上限不能为负数")
	}
	if limit == 0 {
		limit = defaultSessionMessagesLimit
	}
	if limit > maxSessionMessagesLimit {
		limit = maxSessionMessagesLimit
	}
	scope := c.resolveSessionMessagesScope(request)
	session, err := loadSessionForScope(ctx, c.storage, scope)
	if err != nil {
		return capabilityFailed("读取会话失败：" + err.Error())
	}
	total := len(session.Messages)
	start := request.Offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	items := make([]types.ToolSessionMessageItem, 0, end-start)
	for _, message := range session.Messages[start:end] {
		createdAt := ""
		if !message.CreatedAt.IsZero() {
			createdAt = message.CreatedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, types.ToolSessionMessageItem{
			ID:              message.ID,
			Type:            message.Type,
			Content:         message.Content,
			AttachmentCount: len(message.Attachments),
			CreatedAt:       createdAt,
		})
	}
	return capabilitySuccess(types.ToolSessionMessagesResult{
		WorkspaceID: scope.WorkspaceID,
		RoleID:      scope.RoleID,
		SessionID:   session.ID,
		Title:       session.Title,
		Total:       total,
		Offset:      start,
		HasMore:     end < total,
		Messages:    items,
	})
}

func (c *capabilitySession) resolveSessionMessagesScope(request types.ToolSessionMessagesRequest) types.ToolRunScope {
	scope := types.ToolRunScope{
		WorkspaceID: strings.TrimSpace(request.WorkspaceID),
		RoleID:      strings.TrimSpace(request.RoleID),
		SessionID:   strings.TrimSpace(request.SessionID),
	}
	if scope.RoleID == "" {
		scope.RoleID = strings.TrimSpace(c.plan.Scope.RoleID)
	}
	if scope.SessionID == "" {
		scope.SessionID = strings.TrimSpace(c.plan.Scope.SessionID)
	}
	if scope.WorkspaceID == "" && strings.TrimSpace(request.RoleID) == "" && strings.TrimSpace(request.SessionID) == "" {
		scope.WorkspaceID = strings.TrimSpace(c.plan.Scope.WorkspaceID)
	}
	return scope
}
