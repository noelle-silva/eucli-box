package datastorage

import (
	"context"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

// TestSessionStoragePreservesAsyncToolResultToolDurationMs 锁定异步工具返回消息的耗时落盘：
// toolDurationMs 与 modelDurationMs 严格分离，重启重新加载后完整保留且互不串扰。
func TestSessionStoragePreservesAsyncToolResultToolDurationMs(t *testing.T) {
	storage := newTestSystem(t)
	now := time.Now().UTC()
	session := types.Session{
		ID:     "session-async-duration",
		RoleID: "developer",
		Title:  "异步耗时持久化",
		Status: "completed",
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "跑慢命令", CreatedAt: now, UpdatedAt: now},
			{
				ID:              "async-1",
				Type:            types.MessageTypeAsyncToolResult,
				ParentMessageID: "u1",
				ToolID:          "result-1",
				ToolName:        "shell_command",
				AsyncToolTaskID: "task-1",
				Content:         "done",
				ToolDurationMs:  42300,
				CreatedAt:       now,
				UpdatedAt:       now,
			},
		},
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}
	if err := storage.SaveSession(context.Background(), session); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}
	loaded, err := storage.LoadSession(context.Background(), "developer", session.ID)
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("loaded messages = %d, want 2", len(loaded.Messages))
	}
	got := loaded.Messages[1]
	if got.ToolDurationMs != 42300 {
		t.Fatalf("loaded ToolDurationMs = %d, want 42300", got.ToolDurationMs)
	}
	if got.ModelDurationMs != 0 {
		t.Fatalf("loaded ModelDurationMs = %d, want 0", got.ModelDurationMs)
	}
}
