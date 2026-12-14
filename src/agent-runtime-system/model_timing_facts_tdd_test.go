package agentruntime

import (
	"context"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

// timedSequenceProvider 按调用序号为每轮模型调用提供独立延迟与响应，
// 用于钉住多轮连续纯工具调用场景下，每条消息各自承接本轮耗时与用量，绝不串台。
type timedSequenceProvider struct {
	mu        sync.Mutex
	steps     []timedModelStep
	calls     int
	streamGap time.Duration
}

type timedModelStep struct {
	delay           time.Duration
	firstEventDelay time.Duration
	streamEvents    []types.ModelStreamEvent
	response        types.ModelResponse
}

func (p *timedSequenceProvider) nextStep() timedModelStep {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := p.calls
	p.calls++
	if index >= len(p.steps) {
		return timedModelStep{response: types.ModelResponse{ID: "fallback-done", Content: "done"}}
	}
	return p.steps[index]
}

func (p *timedSequenceProvider) Complete(ctx context.Context, _ types.ModelRequest) (types.ModelResponse, error) {
	step := p.nextStep()
	if step.delay > 0 {
		timer := time.NewTimer(step.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	return step.response, nil
}

func (p *timedSequenceProvider) CompleteStream(ctx context.Context, _ types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
	step := p.nextStep()
	if step.firstEventDelay > 0 {
		timer := time.NewTimer(step.firstEventDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	for index, event := range step.streamEvents {
		if index > 0 && p.streamGap > 0 {
			timer := time.NewTimer(p.streamGap)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return types.ModelResponse{}, ctx.Err()
			}
		}
		if onEvent != nil {
			if err := onEvent(event); err != nil {
				return types.ModelResponse{}, err
			}
		}
	}
	if step.delay > 0 {
		timer := time.NewTimer(step.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	return step.response, nil
}

func floatPtr(value float64) *float64 {
	return &value
}

func intPtr(value int) *int {
	return &value
}

func assistantMessagesInSession(session types.Session) []types.Message {
	out := make([]types.Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.Type == "assistant" {
			out = append(out, message)
		}
	}
	return out
}

// TestToolOnlyTurnSettlesAllModelFactsOntoOwnAssistantMessage 锁定纯工具回合事实归属：
// 即使本轮模型没有正文也没有思考，新诞生的工具回合助手消息也必须完整拿到本轮的
// requestModel、cacheRate、contextTokens 与 modelDurationMs，绝不能丢字段。
func TestToolOnlyTurnSettlesAllModelFactsOntoOwnAssistantMessage(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.completeDelay = 25 * time.Millisecond
	reqModel := types.RequestModel{ProviderID: "p-main", ProviderName: "主供应商", ModelID: "gpt-6.3"}
	fakes.provider.responses = []types.ModelResponse{
		{
			ID:                 "m1",
			Content:            "",
			ToolIntents:        []types.ToolIntent{{ID: "call-1", ToolName: "file-reader", Arguments: map[string]any{"path": "a.txt"}}},
			CacheRate:          floatPtr(0.91),
			ContextTokens:      intPtr(1000),
			ContextTotalTokens: intPtr(1200),
			RequestModel:       &reqModel,
		},
		{
			ID:                 "m2",
			Content:            "读取完成",
			CacheRate:          floatPtr(0.95),
			ContextTokens:      intPtr(1300),
			ContextTotalTokens: intPtr(1400),
			RequestModel:       &reqModel,
		},
	}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "读文件"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s reason=%s", final.Status, final.Reason)
	}

	session := fakes.storage.lastSession()
	user := userMessageInSession(session)
	if user.ContextTokens == nil || *user.ContextTokens != 1000 {
		t.Fatalf("user.ContextTokens = %#v, want 1000", user.ContextTokens)
	}
	assistants := assistantMessagesInSession(session)
	if len(assistants) != 2 {
		t.Fatalf("assistant messages = %d, want 2: %#v", len(assistants), assistants)
	}

	toolTurn := assistants[0]
	if toolTurn.RequestModel == nil || toolTurn.RequestModel.ProviderName != "主供应商" || toolTurn.RequestModel.ModelID != "gpt-6.3" {
		t.Fatalf("toolTurn.RequestModel = %#v, want 主供应商/gpt-6.3", toolTurn.RequestModel)
	}
	if toolTurn.CacheRate == nil || *toolTurn.CacheRate != 0.91 {
		t.Fatalf("toolTurn.CacheRate = %#v, want 0.91", toolTurn.CacheRate)
	}
	if toolTurn.ContextTokens == nil || *toolTurn.ContextTokens != 1200 {
		t.Fatalf("toolTurn.ContextTokens = %#v, want 1200", toolTurn.ContextTokens)
	}
	if toolTurn.ModelDurationMs <= 0 {
		t.Fatalf("toolTurn.ModelDurationMs = %d, want > 0", toolTurn.ModelDurationMs)
	}

	finalTurn := assistants[1]
	if finalTurn.CacheRate == nil || *finalTurn.CacheRate != 0.95 {
		t.Fatalf("finalTurn.CacheRate = %#v, want 0.95", finalTurn.CacheRate)
	}
	if finalTurn.ContextTokens == nil || *finalTurn.ContextTokens != 1400 {
		t.Fatalf("finalTurn.ContextTokens = %#v, want 1400", finalTurn.ContextTokens)
	}
}

// TestConsecutiveToolOnlyTurnsDoNotPollutePreviousAssistantMessage 精确复现并锁定连续纯工具回合：
// 第二轮纯工具调用的耗时、模型、缓存率、上下文绝不能回退覆写到第一轮助手消息上，
// 第二轮自己也必须完整持有自己的事实（不出现 ? · ? 与重复秒数）。
func TestConsecutiveToolOnlyTurnsDoNotPollutePreviousAssistantMessage(t *testing.T) {
	fakes := newRuntimeFakes()
	modelA := types.RequestModel{ProviderID: "p-a", ProviderName: "供应商A", ModelID: "model-a"}
	modelB := types.RequestModel{ProviderID: "p-b", ProviderName: "供应商B", ModelID: "model-b"}
	provider := &timedSequenceProvider{
		steps: []timedModelStep{
			{
				delay: 20 * time.Millisecond,
				response: types.ModelResponse{
					ID:                 "turn-1",
					ToolIntents:        []types.ToolIntent{{ID: "call-1", ToolName: "shell_command", Arguments: map[string]any{"command": "echo 1"}}},
					CacheRate:          floatPtr(0.80),
					ContextTokens:      intPtr(4000),
					ContextTotalTokens: intPtr(4100),
					RequestModel:       &modelA,
				},
			},
			{
				delay: 95 * time.Millisecond,
				response: types.ModelResponse{
					ID:                 "turn-2",
					ToolIntents:        []types.ToolIntent{{ID: "call-2", ToolName: "shell_command", Arguments: map[string]any{"command": "echo 2"}}},
					CacheRate:          floatPtr(0.996),
					ContextTokens:      intPtr(4500),
					ContextTotalTokens: intPtr(4510),
					RequestModel:       &modelB,
				},
			},
			{
				delay: 15 * time.Millisecond,
				response: types.ModelResponse{
					ID:                 "turn-3",
					Content:            "全部完成",
					CacheRate:          floatPtr(0.999),
					ContextTokens:      intPtr(4600),
					ContextTotalTokens: intPtr(4650),
					RequestModel:       &modelB,
				},
			},
		},
	}
	system, err := NewSystem(Config{}, fakes.storage, fakes.roles, provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "连跑两个命令"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s reason=%s", final.Status, final.Reason)
	}

	assistants := assistantMessagesInSession(fakes.storage.lastSession())
	if len(assistants) != 3 {
		t.Fatalf("assistant messages = %d, want 3", len(assistants))
	}

	first := assistants[0]
	second := assistants[1]
	third := assistants[2]

	if first.RequestModel == nil || first.RequestModel.ProviderID != "p-a" || first.RequestModel.ModelID != "model-a" {
		t.Fatalf("first.RequestModel = %#v, want p-a/model-a (must not be overwritten by turn 2)", first.RequestModel)
	}
	if first.CacheRate == nil || *first.CacheRate != 0.80 {
		t.Fatalf("first.CacheRate = %#v, want 0.80", first.CacheRate)
	}
	if first.ContextTokens == nil || *first.ContextTokens != 4100 {
		t.Fatalf("first.ContextTokens = %#v, want 4100", first.ContextTokens)
	}
	if first.ModelDurationMs <= 0 || first.ModelDurationMs >= 80 {
		t.Fatalf("first.ModelDurationMs = %d, want ~20ms (must not inherit turn 2 duration)", first.ModelDurationMs)
	}

	if second.RequestModel == nil || second.RequestModel.ProviderID != "p-b" || second.RequestModel.ModelID != "model-b" {
		t.Fatalf("second.RequestModel = %#v, want p-b/model-b (must not be missing)", second.RequestModel)
	}
	if second.CacheRate == nil || *second.CacheRate != 0.996 {
		t.Fatalf("second.CacheRate = %#v, want 0.996 (must not be missing)", second.CacheRate)
	}
	if second.ContextTokens == nil || *second.ContextTokens != 4510 {
		t.Fatalf("second.ContextTokens = %#v, want 4510 (must not be missing)", second.ContextTokens)
	}
	if second.ModelDurationMs < 80 {
		t.Fatalf("second.ModelDurationMs = %d, want >= 80ms", second.ModelDurationMs)
	}

	if third.RequestModel == nil || third.RequestModel.ModelID != "model-b" || third.ContextTokens == nil || *third.ContextTokens != 4650 {
		t.Fatalf("third message facts = %#v", third)
	}
}

// TestStreamingPureToolCallRecordsFirstTokenFromToolCallDelta 锁定流式纯工具回合的首字计时：
// 只要流式收到了工具调用增量，就必须记录真实的 firstTokenMs，且不虚构正文/思考部件时长。
func TestStreamingPureToolCallRecordsFirstTokenFromToolCallDelta(t *testing.T) {
	fakes := newRuntimeFakes()
	reqModel := types.RequestModel{ProviderID: "p1", ProviderName: "智纽", ModelID: "gpt-6.3"}
	provider := &timedSequenceProvider{
		streamGap: 45 * time.Millisecond,
		steps: []timedModelStep{
			{
				firstEventDelay: 35 * time.Millisecond,
				streamEvents: []types.ModelStreamEvent{
					{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolCallID: "call-1", ToolName: "shell_command", CreatedAt: time.Now().UTC()},
					{Type: types.ModelStreamEventToolCallDelta, ToolCallIndex: 0, ToolArgumentsDelta: `{"command":"pwd"}`, CreatedAt: time.Now().UTC()},
				},
				response: types.ModelResponse{
					ID:                 "stream-tool-1",
					ToolIntents:        []types.ToolIntent{{ID: "call-1", ToolName: "shell_command", Arguments: map[string]any{"command": "pwd"}}},
					CacheRate:          floatPtr(0.88),
					ContextTokens:      intPtr(4000),
					ContextTotalTokens: intPtr(4200),
					RequestModel:       &reqModel,
				},
			},
			{
				firstEventDelay: 20 * time.Millisecond,
				streamEvents: []types.ModelStreamEvent{
					{Type: types.ModelStreamEventContentDelta, ContentDelta: "好了", Content: "好了", CreatedAt: time.Now().UTC()},
				},
				response: types.ModelResponse{
					ID:                 "stream-final",
					Content:            "好了",
					CacheRate:          floatPtr(0.92),
					ContextTokens:      intPtr(4300),
					ContextTotalTokens: intPtr(4320),
					RequestModel:       &reqModel,
				},
			},
		},
	}
	system, err := NewSystem(Config{}, fakes.storage, fakes.roles, provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(true), Message: "执行命令"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s reason=%s", final.Status, final.Reason)
	}

	assistants := assistantMessagesInSession(fakes.storage.lastSession())
	if len(assistants) != 2 {
		t.Fatalf("assistants = %d, want 2", len(assistants))
	}
	toolMsg := assistants[0]
	if toolMsg.FirstTokenMs < 20 || toolMsg.FirstTokenMs >= toolMsg.ModelDurationMs {
		t.Fatalf("toolMsg.FirstTokenMs = %d, ModelDurationMs = %d; want 20 <= FirstTokenMs < ModelDurationMs", toolMsg.FirstTokenMs, toolMsg.ModelDurationMs)
	}
	if toolMsg.ModelDurationMs < 60 {
		t.Fatalf("toolMsg.ModelDurationMs = %d, want >= 60ms", toolMsg.ModelDurationMs)
	}
	if toolMsg.RequestModel == nil || toolMsg.CacheRate == nil || *toolMsg.CacheRate != 0.88 || toolMsg.ContextTokens == nil || *toolMsg.ContextTokens != 4200 {
		t.Fatalf("toolMsg missing model facts: %#v", toolMsg)
	}
	if textPart := textPartByType(toolMsg); textPart != nil {
		t.Fatalf("tool-only turn must not fabricate text part: %#v", textPart)
	}
}

// TestRunFactsNeverFallbackToPreviousAssistantMessage 直接锁定无兜底铁律：
// activeAssistantID 为空时，settleRunModelFacts 绝不允许回退到 messageParent 改写历史助手消息。
func TestRunFactsNeverFallbackToPreviousAssistantMessage(t *testing.T) {
	oldRate := 0.5
	oldTokens := 100
	oldModel := types.RequestModel{ProviderID: "old-p", ProviderName: "旧供应商", ModelID: "old-m"}
	prev := types.Message{
		ID:              "assistant-prev",
		Type:            "assistant",
		Content:         "上一轮",
		ModelDurationMs: 1234,
		FirstTokenMs:    222,
		CacheRate:       &oldRate,
		ContextTokens:   &oldTokens,
		RequestModel:    &oldModel,
	}
	start := time.Now().UTC()
	timing := modelCallTiming{}
	timing.begin(start)
	timing.markToken(start.Add(300 * time.Millisecond))
	timing.finish(start.Add(9999 * time.Millisecond))

	newModel := types.RequestModel{ProviderID: "new-p", ProviderName: "新供应商", ModelID: "new-m"}
	record := &runRecord{
		session:           types.Session{ID: "s1", Messages: []types.Message{prev}},
		messageParent:     prev,
		activeAssistantID: "",
		modelTiming:       timing,
	}

	applyRunModelFacts(record, types.ModelResponse{
		CacheRate:          floatPtr(0.99),
		ContextTokens:      intPtr(9000),
		ContextTotalTokens: intPtr(9500),
		RequestModel:       &newModel,
	})

	got := record.session.Messages[0]
	if got.ModelDurationMs != 1234 || got.FirstTokenMs != 222 {
		t.Fatalf("previous assistant timing was polluted: model=%d firstToken=%d", got.ModelDurationMs, got.FirstTokenMs)
	}
	if got.CacheRate == nil || *got.CacheRate != 0.5 {
		t.Fatalf("previous assistant cacheRate was polluted: %#v", got.CacheRate)
	}
	if got.ContextTokens == nil || *got.ContextTokens != 100 {
		t.Fatalf("previous assistant contextTokens was polluted: %#v", got.ContextTokens)
	}
	if got.RequestModel == nil || got.RequestModel.ProviderID != "old-p" {
		t.Fatalf("previous assistant requestModel was polluted: %#v", got.RequestModel)
	}
}

// TestInputMessageContextDoesNotOverwriteAssistantMessage 锁定输入上下文归属：
// 当运行起点（例如异步续跑 session_tail）落到历史助手消息上且该助手消息缺上下文时，
// 不得把新一轮的输入上下文错写到该历史助手消息上。
func TestInputMessageContextDoesNotOverwriteAssistantMessage(t *testing.T) {
	prevAssistant := types.Message{ID: "assistant-prev", Type: "assistant", Content: "历史回复"}
	record := &runRecord{
		session:        types.Session{ID: "s1", Messages: []types.Message{prevAssistant}},
		inputMessageID: prevAssistant.ID,
	}
	if settled := settleInputMessageContext(record, intPtr(8888)); settled {
		t.Fatalf("settleInputMessageContext() = true on assistant message, want false")
	}
	if record.session.Messages[0].ContextTokens != nil {
		t.Fatalf("assistant message contextTokens = %#v, want nil", record.session.Messages[0].ContextTokens)
	}
}

// TestClearAssistantOutputClearsRequestModelAndAllTimingFacts 锁定重试清账完整性：
// 失败尝试的 ModelDurationMs、FirstTokenMs、CacheRate、ContextTokens 与 RequestModel 必须一并清空。
func TestClearAssistantOutputClearsRequestModelAndAllTimingFacts(t *testing.T) {
	message := types.Message{
		ID:              "a1",
		Type:            "assistant",
		Content:         "partial",
		ModelDurationMs: 500,
		FirstTokenMs:    100,
		CacheRate:       floatPtr(0.7),
		ContextTokens:   intPtr(3000),
		RequestModel:    &types.RequestModel{ProviderID: "p1", ProviderName: "供应商", ModelID: "m1"},
	}
	clearAssistantOutput(&message)
	if message.ModelDurationMs != 0 || message.FirstTokenMs != 0 || message.CacheRate != nil || message.ContextTokens != nil || message.RequestModel != nil {
		t.Fatalf("clearAssistantOutput did not clear all model facts: %#v", message)
	}
}

// TestToolOnlyTurnPublishesAssistantMessageUpdateWithModelFactsForDeniedTools 锁定事件同步：
// 当纯工具回合的工具被拒绝（无需进入 executeReadyTools）时，仍必须发布携带完整模型事实的
// assistant_message_update，避免视窗端直到整轮结束前都看不到模型名、缓存率与耗时。
func TestToolOnlyTurnPublishesAssistantMessageUpdateWithModelFactsForDeniedTools(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.completeDelay = 20 * time.Millisecond
	reqModel := types.RequestModel{ProviderID: "p1", ProviderName: "主供应商", ModelID: "gpt-6.3"}
	fakes.provider.responses = []types.ModelResponse{
		{
			ID:                 "m1",
			ToolIntents:        []types.ToolIntent{{ID: "call-denied", ToolName: "shell_command", Arguments: map[string]any{"command": "rm -rf"}}},
			CacheRate:          floatPtr(0.85),
			ContextTokens:      intPtr(1000),
			ContextTotalTokens: intPtr(1100),
			RequestModel:       &reqModel,
		},
		{ID: "m2", Content: "好的，我不执行了"},
	}
	fakes.tool.prepareDecision = types.PermissionDecision{Status: types.PermissionStatusDenied, Reason: "blocked"}
	system := newTestRuntime(t, fakes, Config{})

	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "删库"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	var deniedUpdate *types.Message
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event := <-events:
			if event.RunID != state.ID {
				continue
			}
			if event.Type == "assistant_message_update" {
				if payload, ok := event.Payload.(types.RunAssistantMessageUpdate); ok {
					if toolPartByCallID(payload.Message, "call-denied") != nil {
						copied := payload.Message
						deniedUpdate = &copied
					}
				}
			}
			if event.Type == "run_completed" || event.Type == "run_failed" {
				goto done
			}
		case <-deadline:
			t.Fatal("timed out waiting for run events")
		}
	}

done:
	if deniedUpdate == nil {
		t.Fatal("expected assistant_message_update for denied tool-only assistant message")
	}
	if deniedUpdate.RequestModel == nil || deniedUpdate.CacheRate == nil || *deniedUpdate.CacheRate != 0.85 || deniedUpdate.ContextTokens == nil || *deniedUpdate.ContextTokens != 1100 || deniedUpdate.ModelDurationMs <= 0 {
		t.Fatalf("denied tool-only update missing model facts: %#v", deniedUpdate)
	}
}

// TestAutoAsyncTakeOverRecordsElapsedDurationAndRealStartTime 锁定自动转异步的两处耗时事实：
// 1. 原工具卡片（已转异步）如实记录转异步前已经执行的同步时长（即约等于设定的转异步时间）；
// 2. 后台任务记录真实的开始执行时刻，且跑完回灌的 async_tool_result 消息携带完整真实执行耗时 ToolDurationMs。
func TestAutoAsyncTakeOverRecordsElapsedDurationAndRealStartTime(t *testing.T) {
	beforeRun := time.Now().UTC()
	fakes, runtime, runID, release := autoAsyncToolBlockedRun(t, types.ToolAutoAsyncTimeoutMsMin, func(fakes *runtimeFakes) {
		fakes.tool.executeResult = types.ToolResult{
			ID:         "result-slow",
			Status:     types.ToolStatusSuccess,
			Content:    "background finished",
			DurationMs: 2450,
			CreatedAt:  time.Now().UTC(),
		}
	})

	final := waitRun(t, runtime, runID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	sessionAfterTakeover := fakes.storage.lastSession()
	part := toolPartByCallIDInSession(sessionAfterTakeover, "intent-slow")
	if part == nil || part.Result == nil {
		t.Fatalf("auto-async tool part missing: %#v", part)
	}
	if part.Result.DurationMs < types.ToolAutoAsyncTimeoutMsMin-50 {
		t.Fatalf("auto-async takeover part.Result.DurationMs = %d, want >= %d", part.Result.DurationMs, types.ToolAutoAsyncTimeoutMsMin-50)
	}

	tasks, err := runtime.ListAsyncToolTasks(context.Background(), types.AsyncToolTaskQuery{RoleID: "developer", SessionID: sessionAfterTakeover.ID})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ListAsyncToolTasks() = %#v, err = %v", tasks, err)
	}
	// StartedAt 必须是转后台之前的真实开始时刻，而非到点接手那一刻。
	if tasks[0].StartedAt.IsZero() || tasks[0].StartedAt.Sub(beforeRun) > 500*time.Millisecond {
		t.Fatalf("async task StartedAt = %v, beforeRun = %v; want real execution start before timeout", tasks[0].StartedAt, beforeRun)
	}

	close(release)
	sessionAfterFinish := waitStoredSessionLastContent(t, fakes.storage, "final after async result")
	asyncMsg := asyncResultMessage(sessionAfterFinish)
	if asyncMsg.ID == "" {
		t.Fatalf("async result message was not flushed")
	}
	if asyncMsg.ToolDurationMs != 2450 {
		t.Fatalf("asyncMsg.ToolDurationMs = %d, want 2450", asyncMsg.ToolDurationMs)
	}
	if asyncMsg.ModelDurationMs != 0 {
		t.Fatalf("asyncMsg.ModelDurationMs = %d, want 0 (tool duration must not pollute modelDurationMs)", asyncMsg.ModelDurationMs)
	}
}

// TestExplicitAsyncToolAcceptHasZeroSyncDurationAndResultCarriesRealDuration 锁定显式异步工具：
// 受理瞬间没有同步执行过程，原卡片不虚构耗时（0）；后台跑完后的 async_tool_result 携带真实执行耗时。
func TestExplicitAsyncToolAcceptHasZeroSyncDurationAndResultCarriesRealDuration(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "", ToolIntents: []types.ToolIntent{{ID: "call-async", ToolName: "slow-async-tool", InvocationMode: types.ToolInvocationModeAsync}}},
		{ID: "m2", Content: "已提交后台"},
		{ID: "m3", Content: "后台完成了"},
	}
	release := make(chan struct{})
	fakes.tool.executeBlock = release
	fakes.tool.executeResult = types.ToolResult{
		ID:         "res-async",
		Status:     types.ToolStatusSuccess,
		Content:    "async ok",
		DurationMs: 4321,
		CreatedAt:  time.Now().UTC(),
	}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "跑个异步工具"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	close(release)
	session := waitStoredSessionLastContent(t, fakes.storage, "后台完成了")

	part := toolPartByCallIDInSession(session, "call-async")
	if part == nil || part.Result == nil {
		t.Fatalf("explicit async part missing: %#v", part)
	}
	if part.Result.DurationMs != 0 {
		t.Fatalf("explicit async accept DurationMs = %d, want 0 (never ran synchronously)", part.Result.DurationMs)
	}
	asyncMsg := asyncResultMessage(session)
	if asyncMsg.ToolDurationMs != 4321 {
		t.Fatalf("asyncMsg.ToolDurationMs = %d, want 4321", asyncMsg.ToolDurationMs)
	}
}

// TestModelTimingAdoptsWinningCandidateWindowOnFallback 锁定模型组兜底切换后的计时口径：
// 当底层返回实际成功候选的起止窗口时，totalMs 与 firstTokenMs 均按成功候选计算，
// 不把前面失败候选的超时等待混入成功候选。
func TestModelTimingAdoptsWinningCandidateWindowOnFallback(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	timing := modelCallTiming{}
	timing.begin(t0)
	// 候选 1 失败耗时 5s；候选 2 在 t0+5s 发起，t0+5.3s 吐出首字，t0+6.2s 结束。
	winningStart := t0.Add(5 * time.Second)
	winningFinish := t0.Add(6200 * time.Millisecond)
	timing.markToken(t0.Add(5300 * time.Millisecond))
	timing.finishWithWindow(winningFinish, winningStart, winningFinish)

	if got := timing.totalMs(); got != 1200 {
		t.Fatalf("totalMs() = %d, want 1200 (must exclude failed candidate wait)", got)
	}
	if got := timing.firstTokenMs(); got != 300 {
		t.Fatalf("firstTokenMs() = %d, want 300 (must measure from winning candidate start)", got)
	}
}

// TestParallelQueuedToolDoesNotEnterRunningStateUntilSemaphoreAcquired 锁定并发排队工具的状态锚点：
// 当并行上限为 1 时，排队中的第二个工具在拿到执行槽位前不得提前进入 running 状态，
// 避免视窗端实时秒表把排队时间算成执行耗时。
func TestParallelQueuedToolDoesNotEnterRunningStateUntilSemaphoreAcquired(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.storage.toolParallelLimitSet = true
	fakes.storage.toolParallelLimit = types.ToolParallelLimitConfig{MaxParallelTools: 1}
	fakes.provider.responses = []types.ModelResponse{
		{
			ID: "m1",
			ToolIntents: []types.ToolIntent{
				{ID: "call-1", ToolName: "file-reader", Arguments: map[string]any{"path": "1.txt"}},
				{ID: "call-2", ToolName: "file-reader", Arguments: map[string]any{"path": "2.txt"}},
			},
		},
		{ID: "m2", Content: "done"},
	}
	blockFirst := make(chan struct{})
	fakes.tool.executeBlocks = map[string]<-chan struct{}{"call-1": blockFirst}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "并发测试"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	time.Sleep(40 * time.Millisecond)

	// 第一个工具占着唯一槽位时，第二个工具尚未获得槽位，绝不能已经被标成 running。
	midSession := fakes.storage.lastSession()
	part1 := toolPartByCallIDInSession(midSession, "call-1")
	part2 := toolPartByCallIDInSession(midSession, "call-2")
	if part1 == nil || part1.State != "running" {
		t.Fatalf("call-1 state while executing = %#v, want running", part1)
	}
	if part2 == nil || part2.State == "running" {
		t.Fatalf("call-2 state while queued behind semaphore = %#v, must not be running yet", part2)
	}

	close(blockFirst)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s reason=%s", final.Status, final.Reason)
	}
}

// TestSingleChunkStreamingTextHasNoFabricatedTextDuration 锁定单帧流式正文不虚构输出耗时：
// 思考有多帧则记思考耗时，正文仅一帧则 text.DurationMs 保持 0（不虚构），总耗时与首字如实记录。
func TestSingleChunkStreamingTextHasNoFabricatedTextDuration(t *testing.T) {
	fakes := newRuntimeFakes()
	const gap = 30 * time.Millisecond
	fakes.provider.streamFirstEventDelay = gap
	fakes.provider.streamEventGap = gap
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "思", Reasoning: "思", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "考", Reasoning: "思考", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "好的", Content: "好的", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "m-single-text", Reasoning: "思考", Content: "好的"}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(true), Message: "hi"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s reason=%s", final.Status, final.Reason)
	}
	msg := lastAssistantMessage(fakes.storage.lastSession())
	if msg.ModelDurationMs <= 0 || msg.FirstTokenMs <= 0 {
		t.Fatalf("model timing missing: model=%d firstToken=%d", msg.ModelDurationMs, msg.FirstTokenMs)
	}
	reasoning := reasoningPartByType(msg)
	if reasoning == nil || reasoning.DurationMs <= 0 {
		t.Fatalf("reasoning duration = %#v, want > 0", reasoning)
	}
	text := textPartByType(msg)
	if text == nil || text.DurationMs != 0 {
		t.Fatalf("single-chunk text duration = %#v, want 0 (must not fabricate)", text)
	}
}
