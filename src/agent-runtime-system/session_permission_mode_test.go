package agentruntime

import (
	"context"
	"testing"

	"eucli-box/pkg/types"
)

func TestStartRunPersistsPermissionModeOnNewSession(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{
		RoleID:         "developer",
		Message:        "hello",
		PermissionMode: types.SessionPermissionModeStrict,
	})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	if session.Metadata[types.SessionMetadataPermissionMode] != string(types.SessionPermissionModeStrict) {
		t.Fatalf("new session permission mode metadata = %#v", session.Metadata)
	}
}

func TestStartRunRejectsInvalidPermissionMode(t *testing.T) {
	fakes := newRuntimeFakes()
	system := newTestRuntime(t, fakes, Config{})

	if _, err := system.StartRun(context.Background(), types.RunRequest{
		RoleID:         "developer",
		Message:        "hello",
		PermissionMode: types.SessionPermissionMode("unknown"),
	}); err == nil {
		t.Fatal("expected StartRun to reject invalid permissionMode")
	}
}
