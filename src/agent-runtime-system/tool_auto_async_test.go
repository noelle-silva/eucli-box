package agentruntime

import (
	"context"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

// autoAsyncToolBlockedRun 起一轮「同步工具到点转后台」的运行，停在工具仍在跑的时刻。
//
// 它把上游成本压到最小：模型只吐一次工具意图，工具进了执行就卡住不放行，
// 返回的 release 用来让那次执行继续跑完。configure 在运行起跑前改写测试替身。
func autoAsyncToolBlockedRun(t *testing.T, timeoutMs int64, configure func(*runtimeFakes)) (*runtimeFakes, System, string, chan struct{}) {
	t.Helper()
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run the slow tool", ToolIntents: []types.ToolIntent{{ID: "intent-slow", ToolName: "file-reader", Arguments: map[string]any{"path": "slow.md"}}}},
		{ID: "m2", Content: "first final"},
		{ID: "m3", Content: "final after async result"},
	}
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: true, TimeoutMs: timeoutMs}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	if configure != nil {
		configure(fakes)
	}
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use the slow tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	return fakes, runtime, state.ID, release
}

// 到点时交回本轮的是「到点前已产出的输出 + 宿主标记」，
// 且模型不必等工具跑完就能继续。
func TestSyncToolAutoAsyncReturnsProducedOutputWithMarker(t *testing.T) {
	fakes, runtime, runID, release := autoAsyncToolBlockedRun(t, types.ToolAutoAsyncTimeoutMsMin, func(fakes *runtimeFakes) {
		fakes.tool.outputUpdates = []types.ToolOutputUpdate{{Preview: "line-1\nline-2"}}
	})

	final := waitRun(t, runtime, runID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallIDInSession(session, "intent-slow")
	if part == nil {
		t.Fatalf("tool part was not written: %#v", session.Messages)
	}
	if part.State != toolPartStateAsyncPending {
		t.Fatalf("part state = %q, want %s", part.State, toolPartStateAsyncPending)
	}
	wantMarker := `<eucli-box-tool-execution state="accepted">Still running after 1s, moved to background. The output above was produced so far; the full result will be delivered when it finishes.</eucli-box-tool-execution>`
	wantContent := "line-1\nline-2\n\n" + wantMarker
	if part.Result == nil || part.Result.Content != wantContent {
		t.Fatalf("part result = %#v, want content %q", part.Result, wantContent)
	}
	if taskID, _ := part.Result.Metadata["asyncTaskId"].(string); strings.TrimSpace(taskID) == "" {
		t.Fatalf("part result metadata = %#v, want asyncTaskId", part.Result.Metadata)
	}

	// 后台任务此刻仍在跑：登记为一条普通的异步任务，状态是运行中。
	tasks, err := runtime.ListAsyncToolTasks(context.Background(), types.AsyncToolTaskQuery{RoleID: "developer", SessionID: session.ID})
	if err != nil {
		t.Fatalf("ListAsyncToolTasks() error = %v", err)
	}
	if len(tasks) != 1 || tasks[0].Status != types.AsyncToolTaskStatusRunning {
		t.Fatalf("async tasks = %#v", tasks)
	}

	close(release)
	fakes.tool.waitExecuteIdle(t)
}

// 工具一个字都没输出时，正文就是标记本身。
func TestSyncToolAutoAsyncWithoutOutputKeepsMarkerOnly(t *testing.T) {
	fakes, runtime, runID, release := autoAsyncToolBlockedRun(t, types.ToolAutoAsyncTimeoutMsMin, nil)
	final := waitRun(t, runtime, runID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallIDInSession(session, "intent-slow")
	want := `<eucli-box-tool-execution state="accepted">Still running after 1s, moved to background. The output above was produced so far; the full result will be delivered when it finishes.</eucli-box-tool-execution>`
	if part == nil || part.Result == nil || part.Result.Content != want {
		t.Fatalf("part = %#v, want content %q", part, want)
	}

	close(release)
	fakes.tool.waitExecuteIdle(t)
}

// 后台跑完以后沿用现有回灌：模型读到的是完整输出，不是到点之后的增量。
func TestSyncToolAutoAsyncDeliversFullOutputAfterFinish(t *testing.T) {
	fakes, runtime, runID, release := autoAsyncToolBlockedRun(t, types.ToolAutoAsyncTimeoutMsMin, func(fakes *runtimeFakes) {
		fakes.tool.outputUpdates = []types.ToolOutputUpdate{{Preview: "partial at takeover"}}
		fakes.tool.executeResult = types.ToolResult{ID: "result-slow", Status: types.ToolStatusSuccess, Content: "the full tool output"}
	})

	waitRun(t, runtime, runID)
	close(release)
	session := waitStoredSessionLastContent(t, fakes.storage, "final after async result")

	result := asyncResultMessage(session)
	if result.ID == "" {
		t.Fatalf("async result message was not flushed: %#v", session.Messages)
	}
	if !strings.Contains(result.Content, "the full tool output") {
		t.Fatalf("async result content = %q, want full output", result.Content)
	}
	if strings.Contains(result.Content, "partial at takeover") {
		t.Fatalf("async result content = %q, want no takeover snapshot", result.Content)
	}
	if !strings.Contains(result.Content, `status="success"`) {
		t.Fatalf("async result content = %q, want success status", result.Content)
	}
	fakes.tool.waitExecuteIdle(t)
}

// 开关关闭时，同步工具的表现与没有这项机制时完全一致：本轮等工具跑完。
func TestSyncToolAutoAsyncDisabledKeepsBlockingBehaviour(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run the slow tool", ToolIntents: []types.ToolIntent{{ID: "intent-slow", ToolName: "file-reader", Arguments: map[string]any{"path": "slow.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: false, TimeoutMs: types.ToolAutoAsyncTimeoutMsMin}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use the slow tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	// 上限的两倍时间过去后，本轮仍然停在那里等工具——它没有转后台。
	time.Sleep(2 * time.Duration(types.ToolAutoAsyncTimeoutMsMin) * time.Millisecond)
	if current, err := runtime.GetRun(context.Background(), state.ID); err != nil || current.Status != types.RunStatusRunning {
		t.Fatalf("run status = %v err=%v, want running while tool is blocked", current.Status, err)
	}

	close(release)
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallIDInSession(session, "intent-slow")
	if part == nil || part.State != "completed" {
		t.Fatalf("part = %#v, want completed", part)
	}
	if asyncResultMessage(session).ID != "" {
		t.Fatalf("async result must not exist when the mechanism is disabled: %#v", session.Messages)
	}
}

// 转后台之后本轮停止，不杀这条已经在跑的执行：它继续跑完并回灌。
// 停止发生在本轮仍活着的时候——这正是「取消归属已转移」的关键场景。
func TestSyncToolAutoAsyncDetachedToolSurvivesRunStop(t *testing.T) {
	modelBlock := make(chan struct{})
	fakes, runtime, runID, release := autoAsyncToolBlockedRun(t, types.ToolAutoAsyncTimeoutMsMin, func(fakes *runtimeFakes) {
		// 第二次模型调用被卡住：本轮在工具转后台之后仍然活着，等我们去停止它。
		fakes.provider.callBlocks = []chan struct{}{nil, modelBlock}
	})
	waitProviderCallCount(t, fakes.provider, 2, 2*time.Second)
	if err := runtime.CancelRun(context.Background(), runID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	// 本轮先彻底停下来，再看这条后台执行是否还在跑：这正是「取消归属已转移」。
	if final := waitRun(t, runtime, runID); final.Status != types.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
	if fakes.tool.activeExecutionCount() == 0 {
		t.Fatalf("detached tool execution was killed by the run stop")
	}
	close(modelBlock)

	close(release)
	// 后台跑完以后结果照样回灌进会话：解绑之后它与本轮无关，自己把结果送到。
	// 续跑运行是新起的一条，等待窗口按运行实际开销给足。
	if task := waitAsyncResultMessage(t, fakes.storage); task == "" {
		t.Fatal("async result was never delivered")
	}
	fakes.tool.waitExecuteIdle(t)
}

// 转后台之前本轮停止，这次执行照旧被取消（与现状一致）。
func TestStoppingRunBeforeTimeoutCancelsTool(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run the slow tool", ToolIntents: []types.ToolIntent{{ID: "intent-slow", ToolName: "file-reader", Arguments: map[string]any{"path": "slow.md"}}}},
	}
	// 上限放到最大，确保这次运行在工具跑完之前先被停止。
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: true, TimeoutMs: types.ToolAutoAsyncTimeoutMsMax}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	defer close(release)
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use the slow tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	if err := runtime.CancelRun(context.Background(), state.ID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
	fakes.tool.waitExecuteIdle(t)
	session := fakes.storage.lastSession()
	if tasks := session.AsyncToolTasks; len(tasks) != 0 {
		t.Fatalf("cancelled tool must not leave a background task: %#v", tasks)
	}
	part := toolPartByCallIDInSession(session, "intent-slow")
	if part == nil || part.State != "cancelled" {
		t.Fatalf("part = %#v, want cancelled", part)
	}
}

// 同一批里一个工具转后台、另一个正常完成：两者各按自己的节奏落定。
func TestSyncToolAutoAsyncMixedBatch(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run both tools", ToolIntents: []types.ToolIntent{
			{ID: "intent-slow", ToolName: "file-reader", Arguments: map[string]any{"path": "slow.md"}},
			{ID: "intent-fast", ToolName: "file-reader", Arguments: map[string]any{"path": "fast.md"}},
		}},
		{ID: "m2", Content: "first final"},
		{ID: "m3", Content: "final after async result"},
	}
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: true, TimeoutMs: types.ToolAutoAsyncTimeoutMsMin}
	releaseSlow := make(chan struct{})
	fakes.tool.executeBlocks = map[string]<-chan struct{}{"intent-slow": releaseSlow}
	fakes.tool.executeResult = types.ToolResult{ID: "result-fast", Status: types.ToolStatusSuccess, Content: "fast body"}
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use both tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, runtime, state.ID)
	session := fakes.storage.lastSession()

	slowPart := toolPartByCallIDInSession(session, "intent-slow")
	if slowPart == nil || slowPart.State != toolPartStateAsyncPending {
		t.Fatalf("slow part = %#v, want %s", slowPart, toolPartStateAsyncPending)
	}
	fastPart := toolPartByCallIDInSession(session, "intent-fast")
	if fastPart == nil || fastPart.State != "completed" || fastPart.Result == nil || fastPart.Result.Content != "fast body" {
		t.Fatalf("fast part = %#v, want completed with its own content", fastPart)
	}

	close(releaseSlow)
	waitAsyncToolTaskStatus(t, runtime, types.AsyncToolTaskQuery{RoleID: "developer", SessionID: session.ID}, types.AsyncToolTaskStatusCompleted)
	fakes.tool.waitExecuteIdle(t)
	if taskID := waitAsyncResultMessage(t, fakes.storage); taskID == "" {
		t.Fatal("async result was never delivered")
	}
}

// waitAsyncResultMessage 等到会话里出现异步结果消息，返回它绑定的任务编号。
func waitAsyncResultMessage(t *testing.T, storage *fakeRuntimeStorage) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if message := asyncResultMessage(storage.lastSession()); message.ID != "" {
			return message.AsyncToolTaskID
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

// 「自动转异步」的配置读取与校验：默认开、15 秒；越界即拒绝。
func TestToolAutoAsyncConfigDefaultsAndRejectsInvalidTimeout(t *testing.T) {
	fakes := newRuntimeFakes()
	runtime := newTestRuntime(t, fakes, Config{}).(*system)

	config, err := runtime.LoadToolAutoAsyncConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolAutoAsyncConfig() error = %v", err)
	}
	if !config.Enabled || config.TimeoutMs != types.ToolAutoAsyncTimeoutMsDefault {
		t.Fatalf("default config = %#v", config)
	}

	saved, err := runtime.SaveToolAutoAsyncConfig(context.Background(), types.ToolAutoAsyncConfig{Enabled: false, TimeoutMs: 30 * 1000})
	if err != nil {
		t.Fatalf("SaveToolAutoAsyncConfig() error = %v", err)
	}
	if saved.Enabled || saved.TimeoutMs != 30*1000 {
		t.Fatalf("saved config = %#v", saved)
	}
	reloaded, err := runtime.LoadToolAutoAsyncConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolAutoAsyncConfig() error = %v", err)
	}
	if reloaded.Enabled || reloaded.TimeoutMs != 30*1000 {
		t.Fatalf("reloaded config = %#v", reloaded)
	}

	for _, invalid := range []int64{types.ToolAutoAsyncTimeoutMsMin - 1, types.ToolAutoAsyncTimeoutMsMax + 1} {
		if _, err := runtime.SaveToolAutoAsyncConfig(context.Background(), types.ToolAutoAsyncConfig{Enabled: true, TimeoutMs: invalid}); err == nil {
			t.Fatalf("SaveToolAutoAsyncConfig(%d) error = nil, want rejection", invalid)
		}
	}
	// 缺省时长的保存走默认值。
	saved, err = runtime.SaveToolAutoAsyncConfig(context.Background(), types.ToolAutoAsyncConfig{Enabled: true})
	if err != nil {
		t.Fatalf("SaveToolAutoAsyncConfig(default) error = %v", err)
	}
	if saved.TimeoutMs != types.ToolAutoAsyncTimeoutMsDefault {
		t.Fatalf("saved default timeout = %d", saved.TimeoutMs)
	}
}
