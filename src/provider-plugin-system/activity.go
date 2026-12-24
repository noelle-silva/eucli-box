package providerplugin

import (
	"context"
	"sync"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

type pluginActivity struct {
	mu             sync.Mutex
	lifecycleMu    sync.Mutex
	activeRequests int
	updating       bool
	operationID    string
	changed        chan struct{}
	cancel         context.CancelFunc
	phase          string
	progress       types.ReleaseOperationProgress
	baseVersion    string
	baseInstalled  bool
	done           chan struct{}
}

func (a *pluginActivity) tryBeginLifecycle() bool {
	return a.lifecycleMu.TryLock()
}

func (a *pluginActivity) endLifecycle() {
	a.lifecycleMu.Unlock()
}

func (a *pluginActivity) ensureChanged() {
	if a.changed == nil {
		a.changed = make(chan struct{}, 1)
	}
}

func (a *pluginActivity) notifyChanged() {
	a.ensureChanged()
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

func (a *pluginActivity) acquire() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.updating {
		if a.operationID != "" {
			return types.ArtifactErrorUpdateInProgress
		}
		return types.ArtifactErrorProviderPluginActive
	}
	a.activeRequests++
	a.notifyChanged()
	return ""
}

func (a *pluginActivity) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.activeRequests > 0 {
		a.activeRequests--
	}
	a.notifyChanged()
}

func (a *pluginActivity) beginUpdate(operationID string, cancel context.CancelFunc, waitTimeout time.Duration) string {
	a.mu.Lock()
	if a.updating {
		a.mu.Unlock()
		return types.ArtifactErrorUpdateInProgress
	}
	a.updating = true
	a.operationID = operationID
	a.cancel = cancel
	a.phase = types.ArtifactPhaseCandidate
	a.progress = types.ReleaseOperationProgress{}
	a.done = make(chan struct{})
	a.ensureChanged()
	changed := a.changed
	a.mu.Unlock()

	deadline := time.Now().Add(waitTimeout)
	for {
		a.mu.Lock()
		running := a.activeRequests
		a.mu.Unlock()
		if running == 0 {
			return ""
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			a.endUpdate()
			a.finishUpdate()
			return types.ArtifactErrorProviderPluginActive
		}
		select {
		case <-changed:
		case <-time.After(remaining):
			a.endUpdate()
			a.finishUpdate()
			return types.ArtifactErrorProviderPluginActive
		}
	}
}

func (a *pluginActivity) setRunningBase(currentVersion string, installed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.updating {
		return
	}
	a.baseVersion = currentVersion
	a.baseInstalled = installed
}

func (a *pluginActivity) endUpdate() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.updating = false
	a.operationID = ""
	a.cancel = nil
	a.phase = ""
	a.progress = types.ReleaseOperationProgress{}
	a.baseVersion = ""
	a.baseInstalled = false
	a.notifyChanged()
}

func (a *pluginActivity) finishUpdate() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil {
		close(a.done)
		a.done = nil
	}
}

func (a *pluginActivity) updatePhase(phase string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.updating {
		return
	}
	a.phase = phase
}

func (a *pluginActivity) updateProgress(progress types.ReleaseOperationProgress) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.updating {
		return
	}
	a.progress = progress
}

func (a *pluginActivity) runningSnapshot() *release.RunningOperationSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.updating {
		return nil
	}
	return &release.RunningOperationSnapshot{
		OperationID:    a.operationID,
		Phase:          a.phase,
		Progress:       a.progress,
		CurrentVersion: a.baseVersion,
		Installed:      a.baseInstalled,
	}
}

func (a *pluginActivity) cancelUpdate() (context.CancelFunc, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.updating || a.cancel == nil {
		return nil, false
	}
	return a.cancel, true
}

func (a *pluginActivity) waitDone(ctx context.Context) error {
	a.mu.Lock()
	done := a.done
	a.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func (a *pluginActivity) state() types.ArtifactActivityState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return types.ArtifactActivityState{
		Active:         a.activeRequests > 0,
		ActiveRequests: a.activeRequests,
		Updating:       a.updating,
	}
}

func (a *pluginActivity) waitForIdle(ctx context.Context) error {
	for {
		a.mu.Lock()
		running := a.activeRequests
		a.ensureChanged()
		changed := a.changed
		a.mu.Unlock()
		if running == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (s *system) activityFor(pluginID string) *pluginActivity {
	s.mu.Lock()
	defer s.mu.Unlock()
	activity := s.activities[pluginID]
	if activity == nil {
		activity = &pluginActivity{}
		s.activities[pluginID] = activity
	}
	return activity
}
