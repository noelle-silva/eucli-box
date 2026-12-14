package datastorage

import (
	"time"

	"eucli-box/pkg/types"
)

type sessionStorageDocument struct {
	ID             string                 `json:"id"`
	RoleID         string                 `json:"roleId"`
	GroupID        string                 `json:"groupId,omitempty"`
	WorkspaceID    string                 `json:"workspaceId,omitempty"`
	Title          string                 `json:"title"`
	Status         string                 `json:"status"`
	Version        uint64                 `json:"version"`
	Messages       []messageStorageRecord `json:"messages"`
	AsyncToolTasks []types.AsyncToolTask  `json:"asyncToolTasks,omitempty"`
	Metadata       map[string]string      `json:"metadata,omitempty"`
	CreatedAt      time.Time              `json:"createdAt"`
	UpdatedAt      time.Time              `json:"updatedAt"`
	LastActive     time.Time              `json:"lastActive"`
}

type messageStorageRecord struct {
	ID              string                    `json:"id"`
	Type            string                    `json:"type"`
	SpeakerRoleID   string                    `json:"speakerRoleId,omitempty"`
	Content         string                    `json:"content,omitempty"`
	Control         *types.MessageControl     `json:"control,omitempty"`
	Error           *types.ErrorPayload       `json:"error,omitempty"`
	Parts           []types.MessagePart       `json:"parts,omitempty"`
	Attachments     []types.MessageAttachment `json:"attachments,omitempty"`
	ParentMessageID string                    `json:"parentMessageId,omitempty"`
	BranchID        string                    `json:"branchId,omitempty"`
	ToolID          string                    `json:"toolId,omitempty"`
	ToolName        string                    `json:"toolName,omitempty"`
	AsyncToolTaskID string                    `json:"asyncToolTaskId,omitempty"`
	Reason          string                    `json:"reason,omitempty"`
	TokenEstimate   int                       `json:"tokenEstimate,omitempty"`
	ModelDurationMs int64                     `json:"modelDurationMs,omitempty"`
	ToolDurationMs  int64                     `json:"toolDurationMs,omitempty"`
	FirstTokenMs    int64                     `json:"firstTokenMs,omitempty"`
	CacheRate       *float64                  `json:"cacheRate,omitempty"`
	ContextTokens   *int                      `json:"contextTokens,omitempty"`
	RequestModel    *types.RequestModel       `json:"requestModel,omitempty"`
	CreatedAt       time.Time                 `json:"createdAt"`
	UpdatedAt       time.Time                 `json:"updatedAt"`
}

func toSessionStorageDocument(session types.Session) sessionStorageDocument {
	messages := make([]messageStorageRecord, 0, len(session.Messages))
	for _, message := range session.Messages {
		messages = append(messages, toMessageStorageRecord(message))
	}
	return sessionStorageDocument{
		ID:             session.ID,
		RoleID:         session.RoleID,
		GroupID:        session.GroupID,
		WorkspaceID:    session.WorkspaceID,
		Title:          session.Title,
		Status:         session.Status,
		Version:        session.Version,
		Messages:       messages,
		AsyncToolTasks: session.AsyncToolTasks,
		Metadata:       session.Metadata,
		CreatedAt:      session.CreatedAt,
		UpdatedAt:      session.UpdatedAt,
		LastActive:     session.LastActive,
	}
}

func toMessageStorageRecord(message types.Message) messageStorageRecord {
	content := message.Content
	if messageTextStoredInParts(message) {
		content = ""
	}
	return messageStorageRecord{
		ID:              message.ID,
		Type:            message.Type,
		SpeakerRoleID:   message.SpeakerRoleID,
		Content:         content,
		Control:         message.Control,
		Error:           message.Error,
		Parts:           message.Parts,
		Attachments:     message.Attachments,
		ParentMessageID: message.ParentMessageID,
		BranchID:        message.BranchID,
		ToolID:          message.ToolID,
		ToolName:        message.ToolName,
		AsyncToolTaskID: message.AsyncToolTaskID,
		Reason:          message.Reason,
		TokenEstimate:   message.TokenEstimate,
		ModelDurationMs: message.ModelDurationMs,
		ToolDurationMs:  message.ToolDurationMs,
		FirstTokenMs:    message.FirstTokenMs,
		CacheRate:       message.CacheRate,
		ContextTokens:   message.ContextTokens,
		RequestModel:    message.RequestModel,
		CreatedAt:       message.CreatedAt,
		UpdatedAt:       message.UpdatedAt,
	}
}

func messageTextStoredInParts(message types.Message) bool {
	if message.Type != "user" && message.Type != "assistant" {
		return false
	}
	return message.Content != "" && textProjectionFromParts(message.Parts) == message.Content
}
