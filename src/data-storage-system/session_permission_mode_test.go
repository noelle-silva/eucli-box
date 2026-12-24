package datastorage

import (
	"context"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func TestUpdateSessionSettingsPersistsAndValidatesPermissionMode(t *testing.T) {
	system := newTestSystem(t)
	now := time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC)
	session := types.Session{
		ID:         "session-perm-mode",
		RoleID:     "developer",
		Title:      "Permission Mode",
		Status:     string(types.RunStatusCreated),
		Metadata:   map[string]string{"keep": "ok"},
		Messages:   []types.Message{},
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}
	if err := system.SaveSession(context.Background(), session); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	strict := string(types.SessionPermissionModeStrict)
	updated, err := system.UpdateSessionSettings(context.Background(), "developer", session.ID, types.SessionSettingsPatch{PermissionMode: &strict})
	if err != nil {
		t.Fatalf("UpdateSessionSettings(strict) error = %v", err)
	}
	if updated.Metadata[types.SessionMetadataPermissionMode] != strict || updated.Metadata["keep"] != "ok" {
		t.Fatalf("strict metadata = %#v", updated.Metadata)
	}

	auto := string(types.SessionPermissionModeAuto)
	updated, err = system.UpdateSessionSettings(context.Background(), "developer", session.ID, types.SessionSettingsPatch{PermissionMode: &auto})
	if err != nil {
		t.Fatalf("UpdateSessionSettings(auto) error = %v", err)
	}
	if updated.Metadata[types.SessionMetadataPermissionMode] != auto {
		t.Fatalf("auto metadata = %#v", updated.Metadata)
	}

	standard := string(types.SessionPermissionModeStandard)
	updated, err = system.UpdateSessionSettings(context.Background(), "developer", session.ID, types.SessionSettingsPatch{PermissionMode: &standard})
	if err != nil {
		t.Fatalf("UpdateSessionSettings(standard) error = %v", err)
	}
	if _, exists := updated.Metadata[types.SessionMetadataPermissionMode]; exists {
		t.Fatalf("standard mode should clear metadata key, got %#v", updated.Metadata)
	}
	if updated.Metadata["keep"] != "ok" {
		t.Fatalf("existing metadata was lost: %#v", updated.Metadata)
	}

	invalid := "invalid-tier"
	if _, err := system.UpdateSessionSettings(context.Background(), "developer", session.ID, types.SessionSettingsPatch{PermissionMode: &invalid}); err == nil {
		t.Fatal("expected error for invalid permission mode")
	}
}

func TestUpdateWorkspaceSessionSettingsPersistsPermissionMode(t *testing.T) {
	system := newTestSystem(t)
	now := time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC)
	session := types.Session{
		ID:          "ws-session-perm-mode",
		WorkspaceID: "ws-1",
		RoleID:      "developer",
		Title:       "Workspace Permission Mode",
		Status:      string(types.RunStatusCreated),
		Messages:    []types.Message{},
		CreatedAt:   now,
		UpdatedAt:   now,
		LastActive:  now,
	}
	if err := system.SaveSession(context.Background(), session); err != nil {
		t.Fatalf("SaveSession(workspace) error = %v", err)
	}

	auto := string(types.SessionPermissionModeAuto)
	updated, err := system.UpdateWorkspaceSessionSettings(context.Background(), "ws-1", "developer", session.ID, types.SessionSettingsPatch{PermissionMode: &auto})
	if err != nil {
		t.Fatalf("UpdateWorkspaceSessionSettings() error = %v", err)
	}
	if updated.Metadata[types.SessionMetadataPermissionMode] != auto {
		t.Fatalf("workspace session metadata = %#v", updated.Metadata)
	}
}
