package agentruntime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func crashedToolSession(now time.Time, status types.RunStatus, parts []types.MessagePart) types.Session {
	return types.Session{
		ID:         "session-crashed",
		RoleID:     "developer",
		Title:      "Crashed Session",
		Status:     string(status),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
		Messages: []types.Message{
			{
				ID:        "u1",
				Type:      "user",
				Content:   "run tool",
				BranchID:  defaultRuntimeBranchID,
				CreatedAt: now,
				UpdatedAt: now,
			},
			{
				ID:              "a1",
				Type:            "assistant",
				Content:         "calling tools",
				BranchID:        defaultRuntimeBranchID,
				ParentMessageID: "u1",
				Parts:           parts,
				CreatedAt:       now,
				UpdatedAt:       now,
			},
		},
	}
}

func TestStartupRecoverySettlesInterruptedRunningToolPartAndStatus(t *testing.T) {
	fakes := newRuntimeFakes()
	before := time.Now().UTC().Add(-5 * time.Minute)
	fakes.storage.sessions["developer/session-crashed"] = crashedToolSession(before, types.RunStatusRunning, []types.MessagePart{
		{
			ID:        "part-completed",
			Type:      "tool",
			CallID:    "call-done",
			ToolName:  "file-reader",
			State:     "completed",
			Result:    &types.ToolPartResult{ID: "res-done", ActionID: "call-done", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "real output", CreatedAt: before},
			CreatedAt: before,
			UpdatedAt: before,
		},
		{
			ID:        "part-async",
			Type:      "tool",
			CallID:    "call-async",
			ToolName:  "shell_command",
			State:     toolPartStateAsyncPending,
			Result:    &types.ToolPartResult{ID: "res-async", ActionID: "call-async", ToolName: "shell_command", Status: types.ToolStatusSuccess, Content: types.ToolExecutionMarker(types.ToolExecutionStateAccepted, types.ToolExecutionNoticeAsyncAccepted), CreatedAt: before},
			CreatedAt: before,
			UpdatedAt: before,
		},
		{
			ID:        "part-running",
			Type:      "tool",
			CallID:    "call-running",
			ToolName:  "shell_command",
			State:     "running",
			CreatedAt: before,
			UpdatedAt: before,
		},
	})

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-crashed"]
	fakes.storage.mu.Unlock()

	if stored.Status != string(types.RunStatusFailed) {
		t.Fatalf("status = %q, want %q", stored.Status, types.RunStatusFailed)
	}
	if !stored.LastActive.Equal(before) {
		t.Fatalf("lastActive changed from %v to %v, recovery should preserve chronological ordering", before, stored.LastActive)
	}
	parts := stored.Messages[1].Parts
	if parts[0].State != "completed" || parts[0].Result == nil || parts[0].Result.Content != "real output" {
		t.Fatalf("completed tool part was altered: %#v", parts[0])
	}
	if parts[1].State != toolPartStateAsyncPending || parts[1].Result == nil || !strings.Contains(parts[1].Result.Content, types.ToolExecutionNoticeAsyncAccepted) {
		t.Fatalf("async_pending tool part was altered: %#v", parts[1])
	}
	wantContent := types.ToolExecutionMarker(string(types.ToolStatusFailed), types.ToolExecutionNoticeHostProcessGone)
	if parts[2].State != "error" || parts[2].Result == nil {
		t.Fatalf("running tool part was not settled: %#v", parts[2])
	}
	if parts[2].Result.Status != types.ToolStatusFailed || parts[2].Result.ActionID != "call-running" || parts[2].Result.ToolName != "shell_command" {
		t.Fatalf("settled result metadata = %#v", parts[2].Result)
	}
	if parts[2].Result.Content != wantContent || parts[2].Result.Error != types.ToolExecutionNoticeHostProcessGone {
		t.Fatalf("settled result content=%q error=%q", parts[2].Result.Content, parts[2].Result.Error)
	}
}

func TestStartupRecoverySettlesConfirmationAndRequestedToolParts(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	decision := &types.ToolDecision{ID: "decision-1", ActionID: "call-confirm", ToolName: "shell_command", Status: types.PermissionStatusNeedsConfirmation, Reason: "needs approval", CreatedAt: now}
	fakes.storage.sessions["developer/session-crashed"] = crashedToolSession(now, types.RunStatusWaitingConfirmation, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-confirm", ToolName: "shell_command", State: "needs_confirmation", Decision: decision, CreatedAt: now, UpdatedAt: now},
		{ID: "part-2", Type: "tool", CallID: "call-req", ToolName: "file-reader", State: "requested", CreatedAt: now, UpdatedAt: now},
	})

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-crashed"]
	fakes.storage.mu.Unlock()

	if stored.Status != string(types.RunStatusFailed) {
		t.Fatalf("status = %q, want %q", stored.Status, types.RunStatusFailed)
	}
	for index, part := range stored.Messages[1].Parts {
		if part.State != "error" || part.Result == nil || part.Result.Status != types.ToolStatusFailed {
			t.Fatalf("part[%d] was not settled: %#v", index, part)
		}
		if part.Result.Error != types.ToolExecutionNoticeHostProcessGone {
			t.Fatalf("part[%d] error = %q", index, part.Result.Error)
		}
	}
	if stored.Messages[1].Parts[0].Decision == nil || stored.Messages[1].Parts[0].Decision.ID != "decision-1" {
		t.Fatalf("historical decision should be preserved: %#v", stored.Messages[1].Parts[0].Decision)
	}
}

func TestStartupRecoveryPreservesCreatedAndHealthySessions(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-empty"] = types.Session{
		ID: "session-empty", RoleID: "developer", Title: "Empty", Status: string(types.RunStatusCreated),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	healthy := crashedToolSession(now, types.RunStatusCompleted, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-1", ToolName: "file-reader", State: "completed", Result: &types.ToolPartResult{ID: "res-1", ActionID: "call-1", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "ok", CreatedAt: now}},
	})
	healthy.ID = "session-healthy"
	fakes.storage.sessions["developer/session-healthy"] = healthy

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	saves := fakes.storage.messageSaveCount
	emptyStatus := fakes.storage.sessions["developer/session-empty"].Status
	healthyStatus := fakes.storage.sessions["developer/session-healthy"].Status
	fakes.storage.mu.Unlock()

	if saves != 0 {
		t.Fatalf("messageSaveCount = %d, want 0 for clean sessions", saves)
	}
	if emptyStatus != string(types.RunStatusCreated) {
		t.Fatalf("empty session status = %q, want created", emptyStatus)
	}
	if healthyStatus != string(types.RunStatusCompleted) {
		t.Fatalf("healthy session status = %q, want completed", healthyStatus)
	}
}

func TestStartupRecoverySettlesStaleActiveStatusWithoutToolParts(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-streaming"] = types.Session{
		ID: "session-streaming", RoleID: "developer", Title: "Streaming", Status: string(types.RunStatusRunning),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
		Messages: []types.Message{{ID: "u1", Type: "user", Content: "hi", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
	}

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-streaming"]
	fakes.storage.mu.Unlock()
	if stored.Status != string(types.RunStatusFailed) {
		t.Fatalf("status = %q, want failed", stored.Status)
	}
}

func TestStartupRecoveryCoversWorkspaceSessions(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	wsSession := crashedToolSession(now, types.RunStatusWaitingConfirmation, []types.MessagePart{
		{ID: "part-w", Type: "tool", CallID: "call-w", ToolName: "shell_command", State: "needs_confirmation", CreatedAt: now, UpdatedAt: now},
	})
	wsSession.ID = "ws-session-1"
	wsSession.WorkspaceID = "ws-1"
	wsSession.RoleID = "developer"
	fakes.storage.workspaces["ws-1"] = types.Workspace{ID: "ws-1", Name: "WS"}
	fakes.storage.sessions["workspaces/ws-1/developer/ws-session-1"] = wsSession

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	storedWS := fakes.storage.sessions["workspaces/ws-1/developer/ws-session-1"]
	fakes.storage.mu.Unlock()

	if storedWS.Status != string(types.RunStatusFailed) || storedWS.Messages[1].Parts[0].Result == nil {
		t.Fatalf("workspace session not recovered: status=%q part=%#v", storedWS.Status, storedWS.Messages[1].Parts[0])
	}
}

func TestStartupRecoveryCombinesToolPartsAndAsyncTasks(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	session := crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "part-sync", Type: "tool", CallID: "call-sync", ToolName: "file-reader", State: "running", CreatedAt: now, UpdatedAt: now},
		{ID: "part-async", Type: "tool", CallID: "call-async", ToolName: "shell_command", State: toolPartStateAsyncPending, Result: &types.ToolPartResult{ID: "res-async", ActionID: "call-async", ToolName: "shell_command", Status: types.ToolStatusSuccess, Content: types.ToolExecutionMarker(types.ToolExecutionStateAccepted, types.ToolExecutionNoticeAsyncAccepted), CreatedAt: now}, CreatedAt: now, UpdatedAt: now},
	})
	session.AsyncToolTasks = []types.AsyncToolTask{{
		ID: "async-lost", RoleID: "developer", SessionID: session.ID, ToolName: "shell_command",
		Status: types.AsyncToolTaskStatusRunning, SubmittedAt: now, StartedAt: now,
		InjectionClaimedAt: now, InjectionClaimRunID: "dead-run",
	}}
	fakes.storage.sessions["developer/session-crashed"] = session

	_ = newTestRuntime(t, fakes, Config{})

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-crashed"]
	fakes.storage.mu.Unlock()

	if stored.Status != string(types.RunStatusFailed) {
		t.Fatalf("status = %q, want failed", stored.Status)
	}
	if stored.Messages[1].Parts[0].State != "error" || stored.Messages[1].Parts[0].Result == nil {
		t.Fatalf("sync tool part not settled: %#v", stored.Messages[1].Parts[0])
	}
	if stored.Messages[1].Parts[1].State != toolPartStateAsyncPending {
		t.Fatalf("async_pending part altered: %#v", stored.Messages[1].Parts[1])
	}
	if len(stored.Messages) != 3 || stored.Messages[2].Type != types.MessageTypeAsyncToolResult {
		t.Fatalf("expected backfilled async result message, got %#v", stored.Messages)
	}
	if stored.AsyncToolTasks[0].Status != types.AsyncToolTaskStatusCompleted || !stored.AsyncToolTasks[0].InjectionClaimedAt.IsZero() {
		t.Fatalf("async task not recovered cleanly: %#v", stored.AsyncToolTasks[0])
	}
}

func TestStartRunAfterStartupRecoverySendsSettledToolResultToModel(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-crashed"] = crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-1", ToolName: "file-reader", State: "running", CreatedAt: now, UpdatedAt: now},
	})
	fakes.provider.responses = []types.ModelResponse{{ID: "m2", Content: "recovered and answered"}}

	runtime := newTestRuntime(t, fakes, Config{})
	state, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:    "developer",
		SessionID: "session-crashed",
		Stream:    types.BoolPtr(false),
		Message:   "continue please",
	})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, runtime, state.ID, types.RunStatusCompleted)

	req := fakes.provider.lastRequest()
	foundSettled := false
	for _, msg := range req.Messages {
		if msg.Role != "assistant" {
			continue
		}
		for _, part := range msg.Parts {
			if part.Type == "tool" && part.CallID == "call-1" {
				if part.Result == nil || part.Result.Status != types.ToolStatusFailed || part.Result.Error != types.ToolExecutionNoticeHostProcessGone {
					t.Fatalf("tool part sent to model = %#v", part)
				}
				foundSettled = true
			}
		}
	}
	if !foundSettled {
		t.Fatalf("expected settled tool part in model request, got %#v", req.Messages)
	}
}

func TestStartRunOnDemandRecoveryHealsImportedOrSkippedCrashedSession(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m2", Content: "healed on demand"}}
	runtime := newTestRuntime(t, fakes, Config{})

	// 模拟启动恢复跳过或运行期从外部拷入的残留崩溃会话（含终态却缺 Result 的坏部件）。
	now := time.Now().UTC()
	fakes.storage.mu.Lock()
	fakes.storage.sessions["developer/session-crashed"] = crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-1", ToolName: "shell_command", State: "running", CreatedAt: now, UpdatedAt: now},
		{ID: "part-2", Type: "tool", CallID: "call-2", ToolName: "file-reader", State: "completed", Result: nil, CreatedAt: now, UpdatedAt: now},
	})
	fakes.storage.mu.Unlock()

	state, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:    "developer",
		SessionID: "session-crashed",
		Stream:    types.BoolPtr(false),
		Message:   "next question",
	})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, runtime, state.ID, types.RunStatusCompleted)

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-crashed"]
	fakes.storage.mu.Unlock()

	for index, part := range stored.Messages[1].Parts {
		if part.State != "error" || part.Result == nil || part.Result.Error != types.ToolExecutionNoticeHostProcessGone {
			t.Fatalf("stored part[%d] not healed on disk: %#v", index, part)
		}
	}
}

func TestStartRunOnDemandRecoveryDoesNotTouchLiveConcurrentRunToolPart(t *testing.T) {
	fakes := newRuntimeFakes()
	toolGate := make(chan struct{})
	fakes.tool.executeBlock = toolGate
	fakes.tool.executeResult = types.ToolResult{ID: "res-live", ActionID: "intent-live", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "live tool result", CreatedAt: time.Now().UTC()}

	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-live"] = types.Session{
		ID: "session-live", RoleID: "developer", Title: "Live", Status: string(types.RunStatusCompleted),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
		Messages: []types.Message{
			{ID: "u-root", Type: "user", Content: "root", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now},
		},
	}

	toolPersisted := make(chan struct{})
	var persistedOnce sync.Once
	fakes.storage.onSaveMessages = func(save types.SessionMessageSave) {
		for _, write := range save.Writes {
			for _, part := range write.Message.Parts {
				if part.Type == "tool" && part.State == "running" && part.Result == nil {
					persistedOnce.Do(func() { close(toolPersisted) })
				}
			}
		}
	}

	fakes.provider.responses = []types.ModelResponse{
		{ID: "m-run1-1", Content: "calling tool", ToolIntents: []types.ToolIntent{{ID: "intent-live", ToolName: "file-reader", Arguments: map[string]any{"path": "a.txt"}}}},
		{ID: "m-run2", Content: "branch reply ok"},
		{ID: "m-run1-2", Content: "after live tool"},
	}

	runtime := newTestRuntime(t, fakes, Config{})

	run1, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:    "developer",
		SessionID: "session-live",
		Stream:    types.BoolPtr(false),
		Message:   "branch A tool",
	})
	if err != nil {
		t.Fatalf("StartRun(run1) error = %v", err)
	}

	select {
	case <-toolPersisted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for run1 running tool part to be persisted")
	}

	// 在 run1 工具仍在执行期间，同会话另起分支 run2：起跑前兜底恢复绝不能误伤 run1 的活动工具部件。
	run2, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:          "developer",
		SessionID:       "session-live",
		ParentMessageID: "u-root",
		Stream:          types.BoolPtr(false),
		Message:         "branch B quick message",
	})
	if err != nil {
		t.Fatalf("StartRun(run2) error = %v", err)
	}
	waitStatus(t, runtime, run2.ID, types.RunStatusCompleted)

	close(toolGate)
	waitStatus(t, runtime, run1.ID, types.RunStatusCompleted)

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-live"]
	fakes.storage.mu.Unlock()

	foundLiveResult := false
	for _, msg := range stored.Messages {
		for _, part := range msg.Parts {
			if part.Type == "tool" && part.CallID == "intent-live" {
				if part.State != "completed" || part.Result == nil || part.Result.Content != "live tool result" {
					t.Fatalf("run1 live tool part was corrupted by concurrent run2: %#v", part)
				}
				foundLiveResult = true
			}
		}
	}
	if !foundLiveResult {
		t.Fatalf("did not find run1 completed tool part in stored session: %#v", stored.Messages)
	}
}

func TestStartRunOnDemandRecoveryHandlesConcurrentConflictCleanly(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "ok after conflict reload"}}
	runtime := newTestRuntime(t, fakes, Config{}).(*system)

	now := time.Now().UTC()
	crashed := crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-1", ToolName: "shell_command", State: "running", CreatedAt: now, UpdatedAt: now},
	})
	fakes.storage.mu.Lock()
	fakes.storage.sessions["developer/session-crashed"] = crashed
	fakes.storage.mu.Unlock()

	// 模拟另一个并发写者在本次条件写提交前抢先完成了恢复落盘，
	// 强制触发 recoverSessionBeforeRun 的冲突重载分支，确认最终仍可平滑继续起跑。
	conflictInjected := false
	fakes.storage.onSaveMessages = func(save types.SessionMessageSave) {
		if conflictInjected || len(save.Writes) == 0 || save.Writes[0].Expected == nil {
			return
		}
		conflictInjected = true
		stored := fakes.storage.sessions["developer/session-crashed"]
		healed := recoverInterruptedToolParts(stored, nil, now.Add(time.Second)).session
		healed.Status = string(types.RunStatusFailed)
		fakes.storage.sessions["developer/session-crashed"] = healed
	}

	state, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:    "developer",
		SessionID: "session-crashed",
		Stream:    types.BoolPtr(false),
		Message:   "continue after race",
	})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if !conflictInjected {
		t.Fatal("expected deterministic CAS conflict to be injected during pre-run recovery")
	}
	waitStatus(t, runtime, state.ID, types.RunStatusCompleted)
}

func TestRecoverSessionBeforeRunConcurrentCallsAreSafe(t *testing.T) {
	fakes := newRuntimeFakes()
	runtime := newTestRuntime(t, fakes, Config{}).(*system)

	now := time.Now().UTC()
	crashed := crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "part-1", Type: "tool", CallID: "call-1", ToolName: "shell_command", State: "running", CreatedAt: now, UpdatedAt: now},
	})
	fakes.storage.mu.Lock()
	fakes.storage.sessions["developer/session-crashed"] = crashed
	fakes.storage.mu.Unlock()

	snapshots := make([]types.Session, 2)
	for i := range snapshots {
		loaded, loadErr := fakes.storage.LoadSession(context.Background(), "developer", "session-crashed")
		if loadErr != nil {
			t.Fatalf("LoadSession[%d] error = %v", i, loadErr)
		}
		snapshots[i] = loaded
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	results := make([]types.Session, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = runtime.recoverSessionBeforeRun(context.Background(), &runRecord{runID: "run-" + string(rune('a'+idx))}, snapshots[idx])
		}(i)
	}
	wg.Wait()

	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("recoverSessionBeforeRun[%d] error = %v", i, errs[i])
		}
		part := results[i].Messages[1].Parts[0]
		if part.State != "error" || part.Result == nil || part.Result.Error != types.ToolExecutionNoticeHostProcessGone {
			t.Fatalf("recoverSessionBeforeRun[%d] part = %#v", i, part)
		}
	}
}

func TestNewSystemDoesNotScanSessionsOnConstruct(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	for i := 0; i < 20; i++ {
		id := "session-clean-" + string(rune('a'+i))
		fakes.storage.sessions["developer/"+id] = types.Session{
			ID: id, RoleID: "developer", Title: id, Status: string(types.RunStatusCompleted),
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}
	}
	if _, err := NewSystem(Config{}, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders); err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	fakes.storage.mu.Lock()
	loads := fakes.storage.loadCount
	fakes.storage.mu.Unlock()
	if loads != 0 {
		t.Fatalf("NewSystem() triggered %d session loads, want 0", loads)
	}
}

func TestRecoverPersistedSessionsSkipsCleanSessionsWithoutLoadingData(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	for i := 0; i < 100; i++ {
		id := "session-clean-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
		fakes.storage.sessions["developer/"+id] = types.Session{
			ID: id, RoleID: "developer", Title: id, Status: string(types.RunStatusCompleted),
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}
	}
	crashedRunning := crashedToolSession(now, types.RunStatusRunning, []types.MessagePart{
		{ID: "p1", Type: "tool", CallID: "c1", ToolName: "shell_command", State: "running", CreatedAt: now, UpdatedAt: now},
	})
	crashedRunning.ID = "session-crashed-running"
	fakes.storage.sessions["developer/session-crashed-running"] = crashedRunning

	crashedAsync := types.Session{
		ID: "session-crashed-async", RoleID: "developer", Title: "Async", Status: string(types.RunStatusCompleted),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
		AsyncToolTasks: []types.AsyncToolTask{{
			ID: "async-1", RoleID: "developer", SessionID: "session-crashed-async", ToolName: "shell_command",
			Status: types.AsyncToolTaskStatusRunning, SubmittedAt: now, StartedAt: now,
		}},
	}
	fakes.storage.sessions["developer/session-crashed-async"] = crashedAsync

	runtime, err := NewSystem(Config{}, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	runtime.RecoverPersistedSessions(context.Background())

	fakes.storage.mu.Lock()
	loads := fakes.storage.loadCount
	runningStored := fakes.storage.sessions["developer/session-crashed-running"]
	asyncStored := fakes.storage.sessions["developer/session-crashed-async"]
	fakes.storage.mu.Unlock()

	if loads != 2 {
		t.Fatalf("RecoverPersistedSessions() loaded %d sessions, want 2 (only sessions needing recovery)", loads)
	}
	if runningStored.Status != string(types.RunStatusFailed) {
		t.Fatalf("crashed running status = %q, want failed", runningStored.Status)
	}
	if asyncStored.AsyncToolTasks[0].Status != types.AsyncToolTaskStatusCompleted {
		t.Fatalf("crashed async task status = %q, want completed", asyncStored.AsyncToolTasks[0].Status)
	}
}

func TestRecoverPersistedSessionsDoesNotOverwriteConcurrentLiveRun(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-race"] = types.Session{
		ID: "session-race", RoleID: "developer", Title: "Race", Status: string(types.RunStatusRunning), Version: 5,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
		Messages: []types.Message{{ID: "u1", Type: "user", Content: "hi", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
	}
	runtime, err := NewSystem(Config{}, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	rt := runtime.(*system)

	// 模拟后台恢复读取完会话后、提交状态修改前，一条新运行抢先启动并推进了会话版本。
	raced := false
	fakes.storage.onSaveMessages = func(save types.SessionMessageSave) {
		if raced {
			return
		}
		raced = true
		stored := fakes.storage.sessions["developer/session-race"]
		stored.Version = 6
		stored.Status = string(types.RunStatusRunning)
		fakes.storage.sessions["developer/session-race"] = stored
		rt.mu.Lock()
		rt.runs["live-run-1"] = &runRecord{
			runID:  "live-run-1",
			roleID: "developer",
			state:  types.RunState{ID: "live-run-1", RoleID: "developer", SessionID: "session-race", Status: types.RunStatusRunning},
		}
		rt.mu.Unlock()
	}

	runtime.RecoverPersistedSessions(context.Background())

	if !raced {
		t.Fatal("expected concurrent live run race hook to fire")
	}
	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-race"]
	fakes.storage.mu.Unlock()
	if stored.Status != string(types.RunStatusRunning) || stored.Version != 6 {
		t.Fatalf("background recovery overwrote live run: status=%q version=%d", stored.Status, stored.Version)
	}
}

func TestStartRunHealsStaleAsyncClaimBeforeBackgroundRecoveryRuns(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "answered after stale claim healed"}}
	runtime, err := NewSystem(Config{}, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}

	now := time.Now().UTC()
	fakes.storage.mu.Lock()
	fakes.storage.sessions["developer/session-stale-claim"] = types.Session{
		ID: "session-stale-claim", RoleID: "developer", Title: "Stale Claim", Status: string(types.RunStatusCompleted), Version: 2,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
		Messages: []types.Message{{ID: "u1", Type: "user", Content: "earlier", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
		AsyncToolTasks: []types.AsyncToolTask{{
			ID: "async-stale", RoleID: "developer", SessionID: "session-stale-claim", ToolName: "shell_command",
			Status: types.AsyncToolTaskStatusSucceeded, SubmittedAt: now, FinishedAt: now,
			InjectionClaimedAt: now, InjectionClaimRunID: "dead-host-run",
			Result: &types.ToolResult{ID: "res-1", ToolName: "shell_command", Status: types.ToolStatusSuccess, Content: "done", CreatedAt: now},
		}},
	}
	fakes.storage.mu.Unlock()

	// 未执行后台 RecoverPersistedSessions，直接发起新运行：起跑前按需恢复必须先清掉已死进程的陈旧认领。
	state, err := runtime.StartRun(context.Background(), types.RunRequest{
		RoleID:    "developer",
		SessionID: "session-stale-claim",
		Stream:    types.BoolPtr(false),
		Message:   "continue",
	})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, runtime, state.ID, types.RunStatusCompleted)

	fakes.storage.mu.Lock()
	stored := fakes.storage.sessions["developer/session-stale-claim"]
	fakes.storage.mu.Unlock()
	if !stored.AsyncToolTasks[0].InjectionClaimedAt.IsZero() && stored.AsyncToolTasks[0].CompletedAt.IsZero() {
		t.Fatalf("stale async claim was not cleared: %#v", stored.AsyncToolTasks[0])
	}
}
