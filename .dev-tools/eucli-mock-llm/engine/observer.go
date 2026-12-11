package engine

import (
	"context"
	"strings"
	"sync"
)

const (
	defaultObserverCapacity = 200
	redactedHeaderValue     = "[PRESENT]"
)

// RequestObserver 是线程安全的请求观测器：以固定容量环缓冲区保留最近请求，
// 并以事件驱动方式等待被下游取消的请求（绝不轮询）。
type RequestObserver struct {
	mu       sync.Mutex
	capacity int
	entries  []CapturedRequest
	start    int
	count    int
	seq      int64
	waiters  map[chan struct{}]struct{}
}

// NewObserver 创建观测器；capacity <= 0 时使用默认容量 200。
func NewObserver(capacity int) *RequestObserver {
	if capacity <= 0 {
		capacity = defaultObserverCapacity
	}
	return &RequestObserver{
		capacity: capacity,
		entries:  make([]CapturedRequest, capacity),
		waiters:  make(map[chan struct{}]struct{}),
	}
}

// Record 记录一次请求快照，自动递增 Seq，并对敏感鉴权头脱敏；
// 若该请求已被取消，则唤醒全部等待者。
func (observer *RequestObserver) Record(entry CapturedRequest) {
	entry.Headers = sanitizeHeaders(entry.Headers)
	observer.mu.Lock()
	defer observer.mu.Unlock()
	observer.seq++
	entry.Seq = observer.seq
	if observer.count == observer.capacity {
		observer.start = (observer.start + 1) % observer.capacity
	} else {
		observer.count++
	}
	position := (observer.start + observer.count - 1) % observer.capacity
	observer.entries[position] = entry
	if entry.Cancelled {
		observer.broadcastLocked()
	}
}

// Recent 返回按时间正序排列的最近记录；limit <= 0 返回全部。
func (observer *RequestObserver) Recent(limit int) []CapturedRequest {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if limit <= 0 || limit > observer.count {
		limit = observer.count
	}
	entries := make([]CapturedRequest, 0, limit)
	offset := observer.count - limit
	for index := 0; index < limit; index++ {
		position := (observer.start + offset + index) % observer.capacity
		entries = append(entries, cloneCapturedRequest(observer.entries[position]))
	}
	return entries
}

// Reset 清空全部记录并重置序号。
func (observer *RequestObserver) Reset() {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	clear(observer.entries)
	observer.start = 0
	observer.count = 0
	observer.seq = 0
}

// WaitCancelled 事件驱动地等待一条已取消的请求记录：
// scenarioID 为空表示任意场景；先检查已有记录，再等待新记录或 ctx 结束。
func (observer *RequestObserver) WaitCancelled(ctx context.Context, scenarioID string) (CapturedRequest, error) {
	for {
		observer.mu.Lock()
		if entry, found := observer.latestCancelledLocked(scenarioID); found {
			observer.mu.Unlock()
			return entry, nil
		}
		waiter := make(chan struct{}, 1)
		observer.waiters[waiter] = struct{}{}
		observer.mu.Unlock()

		select {
		case <-ctx.Done():
			observer.removeWaiter(waiter)
			return CapturedRequest{}, ctx.Err()
		case <-waiter:
			observer.removeWaiter(waiter)
		}
	}
}

func (observer *RequestObserver) latestCancelledLocked(scenarioID string) (CapturedRequest, bool) {
	for offset := observer.count - 1; offset >= 0; offset-- {
		position := (observer.start + offset) % observer.capacity
		entry := observer.entries[position]
		if !entry.Cancelled {
			continue
		}
		if scenarioID != "" && entry.MatchedScenarioID != scenarioID {
			continue
		}
		return cloneCapturedRequest(entry), true
	}
	return CapturedRequest{}, false
}

func (observer *RequestObserver) broadcastLocked() {
	for waiter := range observer.waiters {
		select {
		case waiter <- struct{}{}:
		default:
		}
	}
}

func (observer *RequestObserver) removeWaiter(waiter chan struct{}) {
	observer.mu.Lock()
	defer observer.mu.Unlock()
	delete(observer.waiters, waiter)
}

func sanitizeHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(headers))
	for key, value := range headers {
		if isSensitiveHeader(key) && value != "" {
			cloned[key] = redactedHeaderValue
			continue
		}
		cloned[key] = value
	}
	return cloned
}

func isSensitiveHeader(key string) bool {
	return strings.EqualFold(key, "Authorization") || strings.EqualFold(key, "X-Api-Key")
}

func cloneCapturedRequest(entry CapturedRequest) CapturedRequest {
	if len(entry.Headers) > 0 {
		cloned := make(map[string]string, len(entry.Headers))
		for key, value := range entry.Headers {
			cloned[key] = value
		}
		entry.Headers = cloned
	}
	return entry
}
