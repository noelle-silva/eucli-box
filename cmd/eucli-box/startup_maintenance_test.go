package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	agentruntime "eucli-box/src/agent-runtime-system"
	datastorage "eucli-box/src/data-storage-system"
)

type startupMaintenanceStorageStub struct {
	datastorage.System
	syncStarted chan struct{}
	syncRelease chan struct{}
	syncCalls   atomic.Int32
}

func (s *startupMaintenanceStorageStub) SyncIndexes(ctx context.Context) error {
	s.syncCalls.Add(1)
	if s.syncStarted != nil {
		close(s.syncStarted)
	}
	if s.syncRelease != nil {
		select {
		case <-s.syncRelease:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type startupMaintenanceRuntimeStub struct {
	agentruntime.System
	recoverCalls atomic.Int32
	onRecover    func()
}

func (r *startupMaintenanceRuntimeStub) RecoverPersistedSessions(ctx context.Context) {
	r.recoverCalls.Add(1)
	if r.onRecover != nil {
		r.onRecover()
	}
}

func TestStartupMaintenanceRunsAsyncAndStopsCleanly(t *testing.T) {
	storageStub := &startupMaintenanceStorageStub{
		syncStarted: make(chan struct{}),
		syncRelease: make(chan struct{}),
	}
	var order atomic.Int32
	runtimeStub := &startupMaintenanceRuntimeStub{
		onRecover: func() {
			if storageStub.syncCalls.Load() != 1 {
				t.Errorf("RecoverPersistedSessions ran before SyncIndexes finished")
			}
			order.Store(2)
		},
	}

	cancel, done := startStartupMaintenance(context.Background(), storageStub, runtimeStub)
	defer cancel()

	// 确认后台同步已启动且未阻塞调用方。
	select {
	case <-storageStub.syncStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background SyncIndexes did not start")
	}
	if runtimeStub.recoverCalls.Load() != 0 {
		t.Fatal("RecoverPersistedSessions started before SyncIndexes finished")
	}

	close(storageStub.syncRelease)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("background startup maintenance did not finish")
	}
	if storageStub.syncCalls.Load() != 1 || runtimeStub.recoverCalls.Load() != 1 || order.Load() != 2 {
		t.Fatalf("unexpected maintenance execution: sync=%d recover=%d order=%d",
			storageStub.syncCalls.Load(), runtimeStub.recoverCalls.Load(), order.Load())
	}
}

func TestStartupMaintenanceCancelsPromptlyOnShutdown(t *testing.T) {
	storageStub := &startupMaintenanceStorageStub{
		syncStarted: make(chan struct{}),
		syncRelease: make(chan struct{}),
	}
	runtimeStub := &startupMaintenanceRuntimeStub{}

	cancel, done := startStartupMaintenance(context.Background(), storageStub, runtimeStub)
	select {
	case <-storageStub.syncStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background SyncIndexes did not start")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("background startup maintenance did not exit on cancel")
	}
	if runtimeStub.recoverCalls.Load() != 0 {
		t.Fatalf("RecoverPersistedSessions should not run after cancellation, calls=%d", runtimeStub.recoverCalls.Load())
	}
}
