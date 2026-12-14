package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func makeParallelToolIntents(count int) []types.ToolIntent {
	intents := make([]types.ToolIntent, 0, count)
	for i := 1; i <= count; i++ {
		intents = append(intents, types.ToolIntent{
			ID:        fmt.Sprintf("intent-%02d", i),
			ToolName:  "file-reader",
			Arguments: map[string]any{"path": fmt.Sprintf("f-%02d.md", i)},
		})
	}
	return intents
}

func waitActiveExecutionsAtLeast(t *testing.T, tools *fakeRuntimeTools, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tools.activeExecutionCount() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("active executions did not reach %d, got %d", want, tools.activeExecutionCount())
}

func resetToolExecutionStats(tools *fakeRuntimeTools) {
	tools.mu.Lock()
	tools.executeCount = 0
	tools.activeExecutions = 0
	tools.maxActiveExecutions = 0
	tools.mu.Unlock()
}

// TestToolParallelLimitConfigDefaultsValidationAndPersistence 钉住运行时配置接口：
// 默认 14；允许 1、20、1000000 等任意正整数；0 和负数快速拒绝且不破坏旧值；
// 存储返回非法值或错误时读取快速失败。
func TestToolParallelLimitConfigDefaultsValidationAndPersistence(t *testing.T) {
	fakes := newRuntimeFakes()
	runtime := newTestRuntime(t, fakes, Config{})

	config, err := runtime.LoadToolParallelLimitConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolParallelLimitConfig(default) error = %v", err)
	}
	if config.MaxParallelTools != types.ToolParallelLimitDefault {
		t.Fatalf("default config = %#v, want 14", config)
	}

	for _, valid := range []int{1, 14, 20, 1000000} {
		saved, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: valid})
		if err != nil {
			t.Fatalf("SaveToolParallelLimitConfig(%d) error = %v", valid, err)
		}
		if saved.MaxParallelTools != valid {
			t.Fatalf("saved = %#v, want %d", saved, valid)
		}
		reloaded, err := runtime.LoadToolParallelLimitConfig(context.Background())
		if err != nil {
			t.Fatalf("LoadToolParallelLimitConfig(%d) error = %v", valid, err)
		}
		if reloaded.MaxParallelTools != valid {
			t.Fatalf("reloaded = %#v, want %d", reloaded, valid)
		}
	}

	// 保存一个已知合法值后，所有 <= 0 的非法写入都必须被拒绝，且不得改写旧值。
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 18}); err != nil {
		t.Fatalf("SaveToolParallelLimitConfig(18) error = %v", err)
	}
	for _, invalid := range []int{0, -1, -999} {
		if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: invalid}); err == nil {
			t.Fatalf("SaveToolParallelLimitConfig(%d) error = nil, want rejection", invalid)
		}
	}
	afterInvalid, err := runtime.LoadToolParallelLimitConfig(context.Background())
	if err != nil || afterInvalid.MaxParallelTools != 18 {
		t.Fatalf("config after rejected saves = %#v err=%v, want 18", afterInvalid, err)
	}

	// 存储层返回非法落盘值时，Load 必须快速失败，不得静默改写成默认值。
	fakes.storage.toolParallelLimitSet = true
	fakes.storage.toolParallelLimit = types.ToolParallelLimitConfig{MaxParallelTools: -3}
	if _, err := runtime.LoadToolParallelLimitConfig(context.Background()); err == nil {
		t.Fatal("LoadToolParallelLimitConfig(invalid stored value) error = nil, want error")
	}

	// 存储层报错时如实返回失败。
	fakes.storage.toolParallelLimitErr = errors.New("disk read error")
	if _, err := runtime.LoadToolParallelLimitConfig(context.Background()); err == nil {
		t.Fatal("LoadToolParallelLimitConfig(storage error) error = nil, want error")
	}
}

// TestRunUsesDefaultParallelLimitOf14 钉住缺省上限 14：
// 未写过配置时，单批 20 个并发工具最多同时运行 14 个，其余排队并全部跑完。
func TestRunUsesDefaultParallelLimitOf14(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run 20 tools", ToolIntents: makeParallelToolIntents(20)},
		{ID: "m2", Content: "final"},
	}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "batch 20"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitActiveExecutionsAtLeast(t, fakes.tool, 14)
	// 给调度器一个观察窗口，确保第 15 个不会越界进入执行。
	time.Sleep(60 * time.Millisecond)
	if active := fakes.tool.activeExecutionCount(); active != 14 {
		close(release)
		t.Fatalf("active executions under default limit = %d, want 14", active)
	}

	close(release)
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCountSnapshot() != 20 || fakes.tool.maxActiveExecutions != 14 {
		t.Fatalf("executeCount=%d maxActive=%d, want 20 and 14", fakes.tool.executeCountSnapshot(), fakes.tool.maxActiveExecutions)
	}
}

// TestRunRespectsSerialAndUnboundedHighParallelLimits 钉住串行 1、高并发 20（突破旧 4 与默认 14）
// 以及超大配置 1000000（无人工封顶且不因信号量分配产生内存暴涨）。
func TestRunRespectsSerialAndUnboundedHighParallelLimits(t *testing.T) {
	t.Run("serial limit 1", func(t *testing.T) {
		fakes := newRuntimeFakes()
		fakes.provider.responses = []types.ModelResponse{
			{ID: "m1", Content: "run 4 tools", ToolIntents: makeParallelToolIntents(4)},
			{ID: "m2", Content: "final"},
		}
		fakes.tool.executeDelay = 30 * time.Millisecond
		runtime := newTestRuntime(t, fakes, Config{})
		if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 1}); err != nil {
			t.Fatalf("SaveToolParallelLimitConfig(1) error = %v", err)
		}

		state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "serial"})
		if err != nil {
			t.Fatalf("StartRun() error = %v", err)
		}
		final := waitRun(t, runtime, state.ID)
		if final.Status != types.RunStatusCompleted {
			t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
		}
		if fakes.tool.executeCountSnapshot() != 4 || fakes.tool.maxActiveExecutions != 1 {
			t.Fatalf("executeCount=%d maxActive=%d, want 4 and 1", fakes.tool.executeCountSnapshot(), fakes.tool.maxActiveExecutions)
		}
	})

	t.Run("high limit 20 allows 18 concurrent tools", func(t *testing.T) {
		fakes := newRuntimeFakes()
		fakes.provider.responses = []types.ModelResponse{
			{ID: "m1", Content: "run 18 tools", ToolIntents: makeParallelToolIntents(18)},
			{ID: "m2", Content: "final"},
		}
		release := make(chan struct{})
		fakes.tool.executeBlock = release
		runtime := newTestRuntime(t, fakes, Config{})
		if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 20}); err != nil {
			t.Fatalf("SaveToolParallelLimitConfig(20) error = %v", err)
		}

		state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "high"})
		if err != nil {
			t.Fatalf("StartRun() error = %v", err)
		}
		waitActiveExecutionsAtLeast(t, fakes.tool, 18)
		close(release)
		final := waitRun(t, runtime, state.ID)
		if final.Status != types.RunStatusCompleted {
			t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
		}
		if fakes.tool.executeCountSnapshot() != 18 || fakes.tool.maxActiveExecutions != 18 {
			t.Fatalf("executeCount=%d maxActive=%d, want 18 and 18", fakes.tool.executeCountSnapshot(), fakes.tool.maxActiveExecutions)
		}
	})

	t.Run("huge limit 1000000 stays safe for small batch", func(t *testing.T) {
		fakes := newRuntimeFakes()
		fakes.provider.responses = []types.ModelResponse{
			{ID: "m1", Content: "run 3 tools", ToolIntents: makeParallelToolIntents(3)},
			{ID: "m2", Content: "final"},
		}
		release := make(chan struct{})
		fakes.tool.executeBlock = release
		runtime := newTestRuntime(t, fakes, Config{})
		if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 1000000}); err != nil {
			t.Fatalf("SaveToolParallelLimitConfig(1000000) error = %v", err)
		}

		state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "huge"})
		if err != nil {
			t.Fatalf("StartRun() error = %v", err)
		}
		waitActiveExecutionsAtLeast(t, fakes.tool, 3)
		close(release)
		final := waitRun(t, runtime, state.ID)
		if final.Status != types.RunStatusCompleted {
			t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
		}
		if fakes.tool.executeCountSnapshot() != 3 || fakes.tool.maxActiveExecutions != 3 {
			t.Fatalf("executeCount=%d maxActive=%d, want 3 and 3", fakes.tool.executeCountSnapshot(), fakes.tool.maxActiveExecutions)
		}
	})
}

// TestRunParallelLimitHotReloadsOnNextBatchWithoutRestarting 钉住动态热生效与在途批次隔离：
// 同一运行时实例在不重启的前提下：
// 1) 在第 1 批（上限 2）执行中途把配置改成 6，第 1 批仍按 2 收尾且无数据竞争；
// 2) 第 2 批立即以新上限 6 并发执行；
// 3) 再下调为 1，第 3 批立即转为串行。
func TestRunParallelLimitHotReloadsOnNextBatchWithoutRestarting(t *testing.T) {
	fakes := newRuntimeFakes()
	runtime := newTestRuntime(t, fakes, Config{})
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 2}); err != nil {
		t.Fatalf("SaveToolParallelLimitConfig(2) error = %v", err)
	}

	// 第 1 批：上限 2，共 4 个工具；在途时把上限改成 6。
	release1 := make(chan struct{})
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "batch 1", ToolIntents: makeParallelToolIntents(4)},
		{ID: "m2", Content: "done 1"},
	}
	fakes.tool.executeBlock = release1
	run1, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "b1"})
	if err != nil {
		t.Fatalf("StartRun(1) error = %v", err)
	}
	waitActiveExecutionsAtLeast(t, fakes.tool, 2)
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 6}); err != nil {
		close(release1)
		t.Fatalf("SaveToolParallelLimitConfig(6) mid-flight error = %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if active := fakes.tool.activeExecutionCount(); active != 2 {
		close(release1)
		t.Fatalf("mid-flight batch 1 active = %d, want 2 (in-flight batch must stay isolated)", active)
	}
	close(release1)
	if final := waitRun(t, runtime, run1.ID); final.Status != types.RunStatusCompleted {
		t.Fatalf("run1 status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.maxActiveExecutions != 2 {
		t.Fatalf("batch 1 maxActive = %d, want 2", fakes.tool.maxActiveExecutions)
	}

	// 第 2 批：立即按最新上限 6 同时跑满 6 个工具。
	resetToolExecutionStats(fakes.tool)
	release2 := make(chan struct{})
	fakes.provider.mu.Lock()
	fakes.provider.calls = 0
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m3", Content: "batch 2", ToolIntents: makeParallelToolIntents(6)},
		{ID: "m4", Content: "done 2"},
	}
	fakes.provider.mu.Unlock()
	fakes.tool.executeBlock = release2
	run2, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "b2"})
	if err != nil {
		t.Fatalf("StartRun(2) error = %v", err)
	}
	waitActiveExecutionsAtLeast(t, fakes.tool, 6)
	close(release2)
	if final := waitRun(t, runtime, run2.ID); final.Status != types.RunStatusCompleted {
		t.Fatalf("run2 status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.maxActiveExecutions != 6 {
		t.Fatalf("batch 2 maxActive = %d, want 6", fakes.tool.maxActiveExecutions)
	}

	// 第 3 批：下调为 1，立即串行执行。
	resetToolExecutionStats(fakes.tool)
	fakes.tool.executeBlock = nil
	fakes.tool.executeDelay = 25 * time.Millisecond
	fakes.provider.mu.Lock()
	fakes.provider.calls = 0
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m5", Content: "batch 3", ToolIntents: makeParallelToolIntents(3)},
		{ID: "m6", Content: "done 3"},
	}
	fakes.provider.mu.Unlock()
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 1}); err != nil {
		t.Fatalf("SaveToolParallelLimitConfig(1) error = %v", err)
	}
	run3, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "b3"})
	if err != nil {
		t.Fatalf("StartRun(3) error = %v", err)
	}
	if final := waitRun(t, runtime, run3.ID); final.Status != types.RunStatusCompleted {
		t.Fatalf("run3 status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.maxActiveExecutions != 1 {
		t.Fatalf("batch 3 maxActive = %d, want 1", fakes.tool.maxActiveExecutions)
	}
}

// TestRunParallelQueueWaitDoesNotCountTowardAutoAsyncTimeout 钉住与自动转异步的协作边界：
// 并发上限为 1、自动转异步上限为 1 秒；两个工具各执行 600ms，总耗时 1.2 秒，
// 但第二个工具的排队时间不得计入自动转异步计时，因此两个工具都应同步正常完成，都不转后台。
func TestRunParallelQueueWaitDoesNotCountTowardAutoAsyncTimeout(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run 2 tools sequentially", ToolIntents: makeParallelToolIntents(2)},
		{ID: "m2", Content: "final"},
	}
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: true, TimeoutMs: types.ToolAutoAsyncTimeoutMsMin}
	fakes.tool.executeDelay = 600 * time.Millisecond
	runtime := newTestRuntime(t, fakes, Config{})
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 1}); err != nil {
		t.Fatalf("SaveToolParallelLimitConfig(1) error = %v", err)
	}

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "queue timing"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	for _, callID := range []string{"intent-01", "intent-02"} {
		part := toolPartByCallIDInSession(session, callID)
		if part == nil || part.State != "completed" {
			t.Fatalf("%s part = %#v, want completed (queue wait must not trigger auto-async)", callID, part)
		}
	}
	if len(session.AsyncToolTasks) != 0 {
		t.Fatalf("unexpected async tasks: %#v", session.AsyncToolTasks)
	}
}

// TestRunCancelWhileToolsQueuedOnParallelLimitExitsCleanly 钉住排队中取消：
// 并发上限为 1、4 个工具阻塞（1 个在跑、3 个在信号量排队），取消本轮后必须干净收尾，无泄漏。
func TestRunCancelWhileToolsQueuedOnParallelLimitExitsCleanly(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run 4 blocked tools", ToolIntents: makeParallelToolIntents(4)},
	}
	fakes.storage.toolAutoAsync = types.ToolAutoAsyncConfig{Enabled: false, TimeoutMs: types.ToolAutoAsyncTimeoutMsDefault}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	defer close(release)
	runtime := newTestRuntime(t, fakes, Config{})
	if _, err := runtime.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 1}); err != nil {
		t.Fatalf("SaveToolParallelLimitConfig(1) error = %v", err)
	}

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "cancel queued"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitActiveExecutionsAtLeast(t, fakes.tool, 1)
	if err := runtime.CancelRun(context.Background(), state.ID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
	fakes.tool.waitExecuteIdle(t)
}

// TestRunFailsFastWhenStoredParallelLimitIsInvalid 钉住非法持久化值快速失败：
// 存储层返回非法并发上限（<= 0）时，本轮必须显式失败，不得 panic 或死锁。
func TestRunFailsFastWhenStoredParallelLimitIsInvalid(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "run tools", ToolIntents: makeParallelToolIntents(2)},
		{ID: "m2", Content: "final"},
	}
	fakes.storage.toolParallelLimitSet = true
	fakes.storage.toolParallelLimit = types.ToolParallelLimitConfig{MaxParallelTools: 0}
	runtime := newTestRuntime(t, fakes, Config{})

	state, err := runtime.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "bad stored limit"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, runtime, state.ID)
	if final.Status != types.RunStatusFailed {
		t.Fatalf("status = %s reason=%s, want failed", final.Status, final.Reason)
	}
	if fakes.tool.executeCountSnapshot() != 0 {
		t.Fatalf("executeCount = %d, want 0 when parallel limit config is invalid", fakes.tool.executeCountSnapshot())
	}
}
