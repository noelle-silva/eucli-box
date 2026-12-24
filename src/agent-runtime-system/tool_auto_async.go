package agentruntime

import (
	"context"
	"sync"
	"time"

	"eucli-box/pkg/types"
)

// 同步工具自动转异步：到点接手的是「同一次执行」，不是重跑一次工具。
//
// 一次同步工具执行在这里被当成一个有归属的运行期对象：
//   - 计时起点是工具真正开始执行的那一刻（确认等待、并发排队都不计入）；
//   - 到点时先向本轮交回到点前已产出的输出 + 宿主标记，模型不必再等；
//   - 接手只改变结果的去向：执行协程照旧把这次执行跑完，结果交给后台任务回灌；
//   - 取消归属同时转移：接手前执行随本轮取消，接手后与本轮解绑。

// toolPartStateAsyncPending 是已转后台的部件状态：与现有异步受理完全同源，
// 客户端据此知道这次调用还在后台跑。
const toolPartStateAsyncPending = types.ToolPartStateAsyncPending

// toolAutoAsyncPolicy 是一批工具执行的自动转异步判定依据：上限为 0 表示关闭。
type toolAutoAsyncPolicy struct {
	timeoutMs int64
}

func (policy toolAutoAsyncPolicy) enabled() bool {
	return policy.timeoutMs > 0
}

func (policy toolAutoAsyncPolicy) timeout() time.Duration {
	return time.Duration(policy.timeoutMs) * time.Millisecond
}

// loadToolAutoAsyncPolicy 读取本批使用的转后台判定依据。
// 配置缺省取默认值；显式写死的越界值直接拒绝，绝不带着错误的上限继续跑。
func (s *system) loadToolAutoAsyncPolicy(ctx context.Context) (toolAutoAsyncPolicy, error) {
	config, err := s.storage.LoadToolAutoAsyncConfig(ctx)
	if err != nil {
		return toolAutoAsyncPolicy{}, runtimeStorageFailed("failed to load tool auto async config", err)
	}
	if !config.Enabled {
		return toolAutoAsyncPolicy{}, nil
	}
	config = types.NormalizeToolAutoAsyncConfig(config)
	if !types.ToolAutoAsyncTimeoutMsValid(config.TimeoutMs) {
		return toolAutoAsyncPolicy{}, runtimeInvalid("tool auto async timeout is out of range", nil)
	}
	return toolAutoAsyncPolicy{timeoutMs: config.TimeoutMs}, nil
}

// toolExecutionOutcome 是一次工具执行的终局：工具给出的结果与执行边界的错误。
type toolExecutionOutcome struct {
	Result types.ToolResult
	Err    error
}

// toolExecutionHandoff 是一次工具执行的取消归属。
// 未解绑前它跟随本轮上下文取消（与没有本机制时完全一致）；
// 解绑后它与本轮脱钩，本轮停止不再终止这次执行。
type toolExecutionHandoff struct {
	runCtx   context.Context
	ctx      context.Context
	cancel   context.CancelFunc
	stop     func() bool
	mu       sync.Mutex
	detached bool
}

func newToolExecutionHandoff(runCtx context.Context) *toolExecutionHandoff {
	// 执行上下文只与「已解绑」这一件事相关：它继承本轮的取值，但取消由归属决定。
	ctx, cancel := context.WithCancel(context.WithoutCancel(runCtx))
	handoff := &toolExecutionHandoff{runCtx: runCtx, ctx: ctx, cancel: cancel}
	handoff.stop = context.AfterFunc(runCtx, handoff.cancelWithRun)
	return handoff
}

// cancelWithRun 在本轮取消时终止这次执行；已解绑则不再理会。
// 取消与解绑在同一把锁上裁决，因此不存在「已解绑却仍被本轮取消」的窗口。
func (handoff *toolExecutionHandoff) cancelWithRun() {
	handoff.mu.Lock()
	defer handoff.mu.Unlock()
	if handoff.detached {
		return
	}
	handoff.cancel()
}

// detach 把这次执行从本轮的取消归属里解绑，返回是否解绑成功。
// 本轮已经取消时返回 false：这次执行没有可接手的未来。
func (handoff *toolExecutionHandoff) detach() bool {
	handoff.mu.Lock()
	defer handoff.mu.Unlock()
	if handoff.detached || handoff.runCtx.Err() != nil || handoff.ctx.Err() != nil {
		return false
	}
	handoff.detached = true
	return true
}

// release 结束这次执行的归属：不再跟随本轮，并归还执行上下文。
func (handoff *toolExecutionHandoff) release() {
	handoff.stop()
	handoff.cancel()
}

// toolOutputPreview 汇总一次执行过程中最后一帧实时输出尾窗：
// 到点接手时，它就是要写进正文的「已产出的输出」。
type toolOutputPreview struct {
	mu      sync.Mutex
	preview string
}

func (preview *toolOutputPreview) observe(update types.ToolOutputUpdate) {
	if preview == nil || update.Preview == "" {
		return
	}
	preview.mu.Lock()
	preview.preview = update.Preview
	preview.mu.Unlock()
}

func (preview *toolOutputPreview) snapshot() string {
	if preview == nil {
		return ""
	}
	preview.mu.Lock()
	defer preview.mu.Unlock()
	return preview.preview
}

// toolExecutionAttempt 是一次工具执行的运行期把手：
// 执行协程把终局写进 outcome 并关闭 finished，读到终局的一方决定这次执行的结局。
type toolExecutionAttempt struct {
	entry    toolRunEntry
	handoff  *toolExecutionHandoff
	live     *toolOutputPreview
	outcome  chan toolExecutionOutcome
	finished chan struct{}
}

func newToolExecutionAttempt(runCtx context.Context, entry toolRunEntry) *toolExecutionAttempt {
	return &toolExecutionAttempt{
		entry:    entry,
		handoff:  newToolExecutionHandoff(runCtx),
		live:     &toolOutputPreview{},
		outcome:  make(chan toolExecutionOutcome, 1),
		finished: make(chan struct{}),
	}
}

// settled 报告执行是否已经交出终局。
func (attempt *toolExecutionAttempt) settled() bool {
	select {
	case <-attempt.finished:
		return true
	default:
		return false
	}
}

// autoAsyncTakeOver 是一次「到点转后台」的接手事实：
// 任务身份、仍在跑的这次执行、真实启动时刻、转后台前已执行的同步时长，以及到点前已产出的输出。
type autoAsyncTakeOver struct {
	task      types.AsyncToolTask
	attempt   *toolExecutionAttempt
	produced  string
	timeoutMs int64
	startedAt time.Time
	elapsedMs int64
}

// takeOverToolExecution 判定到点时能不能接手这次执行。
// 接手成立的前提有两个，缺一不可：执行真的还在跑，而且本轮没有正在取消它。
func takeOverToolExecution(entry toolRunEntry, attempt *toolExecutionAttempt, scaffold asyncToolTaskScaffold, policy toolAutoAsyncPolicy, startedAt time.Time) (autoAsyncTakeOver, bool) {
	if attempt.settled() {
		return autoAsyncTakeOver{}, false
	}
	if !attempt.handoff.detach() {
		return autoAsyncTakeOver{}, false
	}
	// 解绑与执行结束可能同时发生：再确认一次，避免接手一次已经结束的执行。
	if attempt.settled() {
		return autoAsyncTakeOver{}, false
	}
	var elapsedMs int64
	if !startedAt.IsZero() {
		if ms := time.Since(startedAt).Milliseconds(); ms > 0 {
			elapsedMs = ms
		}
	}
	return autoAsyncTakeOver{
		task:      scaffold.newTask(entry.Action, entry.Plan),
		attempt:   attempt,
		produced:  attempt.live.snapshot(),
		timeoutMs: policy.timeoutMs,
		startedAt: startedAt,
		elapsedMs: elapsedMs,
	}, true
}

// autoAsyncTakeOverResult 是到点交回本轮的结果：
// 正文是到点前已产出的输出 + 宿主标记，DurationMs 如实记下转后台前已经执行的同步时长，
// 元数据带任务身份，与现有异步受理同一套事实。
func autoAsyncTakeOverResult(entry toolRunEntry, takeOver autoAsyncTakeOver) types.ToolResult {
	return types.ToolResult{
		ID:         newRuntimeID("tool-result"),
		ActionID:   entry.Action.ID,
		ToolName:   entry.Action.ToolName,
		Status:     types.ToolStatusSuccess,
		Content:    types.AppendToolExecutionMarker(takeOver.produced, types.ToolExecutionStateAccepted, types.ToolExecutionNoticeAutoAsync(takeOver.timeoutMs)),
		Metadata:   map[string]any{"asyncTaskId": takeOver.task.ID, "asyncAccepted": true},
		DurationMs: takeOver.elapsedMs,
		CreatedAt:  time.Now().UTC(),
	}
}

// registerAutoAsyncToolTask 在运行主干受理一次到点转后台：
// 任务登记进会话副本与运行期台账，保留工具真实开始执行的时刻，随后的部件落盘会一并写下它。
func (s *system) registerAutoAsyncToolTask(record *runRecord, takeOver *autoAsyncTakeOver) {
	takeOver.task.Status = types.AsyncToolTaskStatusRunning
	startedAt := takeOver.startedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	takeOver.task.StartedAt = startedAt
	record.session.AsyncToolTasks = upsertAsyncToolTask(record.session.AsyncToolTasks, takeOver.task)
	s.upsertRuntimeAsyncToolTask(takeOver.task)
}

// startAutoAsyncToolTask 公布已受理的后台任务，并等这次执行交出终局。
// 它不重跑工具、不重读会话：结果落定与回灌和显式异步任务走同一条链路。
func (s *system) startAutoAsyncToolTask(takeOver autoAsyncTakeOver) {
	s.publishAsyncToolTaskUpdate(takeOver.task)
	go s.awaitAutoAsyncToolExecution(takeOver.task, takeOver.attempt)
}

// awaitAutoAsyncToolExecution 等这次已在跑的执行交出终局，把它落定成后台任务的结果。
// 执行已经跑完时立刻返回：接手与结束之间的竞态由它在终局通道上直接收走。
func (s *system) awaitAutoAsyncToolExecution(task types.AsyncToolTask, attempt *toolExecutionAttempt) {
	outcome := <-attempt.outcome
	s.finishAsyncToolTask(task, outcome.Result, outcome.Err)
}
