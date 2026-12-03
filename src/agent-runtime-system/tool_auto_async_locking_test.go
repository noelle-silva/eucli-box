package agentruntime

import (
	"context"
	"sync"
	"testing"

	"eucli-box/pkg/types"
)

// sessionHasTask 判定会话副本上是否已登记该后台任务。
func sessionHasTask(record *runRecord, taskID string) bool {
	for _, task := range record.session.AsyncToolTasks {
		if task.ID == taskID {
			return true
		}
	}
	return false
}

// 到点转后台的任务登记必须与部件落定在同一次会话临界区里完成。
//
// 这条约束的另一半在工具确认投影上：projectToolConfirmation 在工具执行协程里
// 持 sessionMu 读整份 record.session 并落盘。登记若落在临界区之外，就与它构成
// 对同一份会话的并发读写。
func TestCommitToolExecutionResultHoldsSessionLock(t *testing.T) {
	runtime, record := newConfirmationBridgeTestSystem(t)
	takeOver := &autoAsyncTakeOver{task: types.AsyncToolTask{ID: "async-1", SessionID: "session-1", ToolName: "subagent"}}
	result := toolExecutionResult{
		Entry:     toolRunEntry{Action: testBlockedAction()},
		Result:    types.ToolResult{Status: types.ToolStatusSuccess, Content: "partial"},
		PartState: toolPartStateAsyncPending,
		TakeOver:  takeOver,
	}

	var lockHeld bool
	var registeredBeforePartWrite bool
	err := runtime.commitToolExecutionResult(context.Background(), record, result, func(toolExecutionResult) error {
		// 回调在临界区内被调用：此时再取同一把锁必须拿不到。
		// 拿到锁说明调用方没持锁，必须立刻还回去以避免污染后续流程。
		if record.sessionMu.TryLock() {
			record.sessionMu.Unlock()
			lockHeld = false
		} else {
			lockHeld = true
		}
		registeredBeforePartWrite = sessionHasTask(record, "async-1")
		return nil
	})
	if err != nil {
		t.Fatalf("commitToolExecutionResult() error = %v", err)
	}
	if !lockHeld {
		t.Fatal("部件落定发生在会话锁之外，与确认投影的会话读取构成并发")
	}
	if !registeredBeforePartWrite {
		t.Fatal("任务登记必须先于部件写入生效，两者同处一次临界区")
	}
	if !sessionHasTask(record, "async-1") {
		t.Fatal("take-over task was not written into the session")
	}
}

// 转后台登记与确认投影并发进行时不得出现数据竞争：这是上面那条约束的运行时证据。
// 有 -race 时它直接抓到写-写竞争；没有 -race 时它只验证两条路径能各自跑通。
func TestAutoAsyncTakeOverRegistrationIsSerializedWithConfirmationProjection(t *testing.T) {
	runtime, record := newConfirmationBridgeTestSystem(t)
	action := testBlockedAction()
	fact := testBlockedFact()

	const rounds = 40
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for index := 0; index < rounds; index++ {
			task := &autoAsyncTakeOver{task: types.AsyncToolTask{
				ID:        "async-" + string(rune('a'+index%26)),
				SessionID: "session-1",
				ToolName:  "subagent",
			}}
			result := toolExecutionResult{
				Entry:     toolRunEntry{Action: action},
				Result:    types.ToolResult{Status: types.ToolStatusSuccess, Content: "partial"},
				PartState: toolPartStateAsyncPending,
				TakeOver:  task,
			}
			_ = runtime.commitToolExecutionResult(context.Background(), record, result, func(toolExecutionResult) error {
				upsertRunToolPart(record, action, toolPartStateAsyncPending, nil, nil)
				return nil
			})
		}
	}()
	go func() {
		defer wg.Done()
		for index := 0; index < rounds; index++ {
			_ = runtime.projectToolConfirmation(context.Background(), record.runID, action, fact)
		}
	}()
	wg.Wait()
}
