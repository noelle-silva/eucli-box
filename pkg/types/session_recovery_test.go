package types

import (
	"testing"
	"time"
)

func TestSessionNeedsStartupRecovery(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	settledResult := &ToolPartResult{ID: "res-1", ActionID: "call-1", ToolName: "file_reader", Status: ToolStatusSuccess, Content: "ok", CreatedAt: now}

	cases := []struct {
		name    string
		session Session
		want    bool
	}{
		{
			name:    "clean created session",
			session: Session{ID: "s1", Status: string(RunStatusCreated)},
			want:    false,
		},
		{
			name: "clean completed session with settled and async_pending tool parts",
			session: Session{
				ID:     "s2",
				Status: string(RunStatusCompleted),
				Messages: []Message{{
					ID:   "a1",
					Type: "assistant",
					Parts: []MessagePart{
						{ID: "p1", Type: "tool", State: "completed", Result: settledResult},
						{ID: "p2", Type: "tool", State: ToolPartStateAsyncPending, Result: settledResult},
					},
				}},
				AsyncToolTasks: []AsyncToolTask{{
					ID:          "t1",
					Status:      AsyncToolTaskStatusCompleted,
					CompletedAt: now,
				}},
			},
			want: false,
		},
		{
			name:    "active running status",
			session: Session{ID: "s3", Status: string(RunStatusRunning)},
			want:    true,
		},
		{
			name:    "active waiting_confirmation status",
			session: Session{ID: "s4", Status: string(RunStatusWaitingConfirmation)},
			want:    true,
		},
		{
			name: "completed session with running tool part",
			session: Session{
				ID:     "s5",
				Status: string(RunStatusCompleted),
				Messages: []Message{{
					ID:    "a1",
					Type:  "assistant",
					Parts: []MessagePart{{ID: "p1", Type: "tool", State: "running"}},
				}},
			},
			want: true,
		},
		{
			name: "completed session with terminal tool part missing result",
			session: Session{
				ID:     "s6",
				Status: string(RunStatusCompleted),
				Messages: []Message{{
					ID:    "a1",
					Type:  "assistant",
					Parts: []MessagePart{{ID: "p1", Type: "tool", State: "completed", Result: nil}},
				}},
			},
			want: true,
		},
		{
			name: "completed session with pending async task",
			session: Session{
				ID:     "s7",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:     "t1",
					Status: AsyncToolTaskStatusPending,
				}},
			},
			want: true,
		},
		{
			name: "completed session with running async task",
			session: Session{
				ID:     "s8",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:     "t1",
					Status: AsyncToolTaskStatusRunning,
				}},
			},
			want: true,
		},
		{
			name: "completed session with succeeded uncompleted async task",
			session: Session{
				ID:     "s9",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:     "t1",
					Status: AsyncToolTaskStatusSucceeded,
				}},
			},
			want: true,
		},
		{
			name: "completed session with failed uncompleted async task",
			session: Session{
				ID:     "s10",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:     "t1",
					Status: AsyncToolTaskStatusFailed,
				}},
			},
			want: true,
		},
		{
			name: "completed task without CompletedAt but with stale claim",
			session: Session{
				ID:     "s11",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:                 "t1",
					Status:             AsyncToolTaskStatusCompleted,
					InjectionClaimedAt: now,
				}},
			},
			want: true,
		},
		{
			name: "completed task without CompletedAt and without claim",
			session: Session{
				ID:     "s12",
				Status: string(RunStatusCompleted),
				AsyncToolTasks: []AsyncToolTask{{
					ID:     "t1",
					Status: AsyncToolTaskStatusCompleted,
				}},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionNeedsStartupRecovery(tc.session); got != tc.want {
				t.Fatalf("SessionNeedsStartupRecovery() = %v, want %v", got, tc.want)
			}
		})
	}
}
