package toolcalling

import (
	"context"
	"testing"
	"time"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

type delayedConfirmationBridge struct {
	delay  time.Duration
	result types.ToolConfirmationOutcome
}

func (b *delayedConfirmationBridge) RelayToolConfirmation(ctx context.Context, _ types.ToolRunPlan, _ types.ToolConfirmationFact) (types.ToolConfirmationOutcome, error) {
	timer := time.NewTimer(b.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return b.result, nil
	case <-ctx.Done():
		return types.ToolConfirmationOutcome{}, ctx.Err()
	}
}

// TestCapabilitySessionTracksRelayedConfirmationWait 锁定嵌套工具确认的等待计时扣除事实：
// 工具在执行期转呈外部确认等待用户点击时，这段人工等待时间必须被累计记录，
// 供执行边界从工具真实执行耗时中扣除。
func TestCapabilitySessionTracksRelayedConfirmationWait(t *testing.T) {
	storage := newFakeToolStorage()
	bridge := &delayedConfirmationBridge{
		delay:  80 * time.Millisecond,
		result: types.ToolConfirmationOutcome{Status: types.ToolConfirmationStatusApproved, DecisionID: "decision-1"},
	}
	plan := capabilityTestPlan(storage, capabilityTestConfirmationTool())
	plan.Scope.RunID = "run-parent"
	session := newCapabilitySession(plan, storage, nil, bridge)

	result := session.handle(context.Background(), confirmationCapabilityRequest(t, testConfirmationFact()))
	if result.Status != toolcontrol.CapabilityStatusSuccess {
		t.Fatalf("relay result = %#v", result)
	}
	if waited := session.confirmationWait(); waited < 60*time.Millisecond {
		t.Fatalf("confirmationWait() = %v, want >= 60ms", waited)
	}
}

// TestExecutionDurationWithoutConfirmationWaitSubtractsWaitCleanly 锁定扣除函数边界：
// 正常情况扣除人工等待时长；极端时钟抖动下不出现负数。
func TestExecutionDurationWithoutConfirmationWaitSubtractsWaitCleanly(t *testing.T) {
	if got := executionDurationMs(250*time.Millisecond, 100*time.Millisecond); got != 150 {
		t.Fatalf("executionDurationMs(250ms, 100ms) = %d, want 150", got)
	}
	if got := executionDurationMs(50*time.Millisecond, 80*time.Millisecond); got != 0 {
		t.Fatalf("executionDurationMs(50ms, 80ms) = %d, want 0", got)
	}
}
