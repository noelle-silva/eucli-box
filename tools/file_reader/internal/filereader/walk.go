package filereader

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	minSearchWorkers = 4
	maxSearchWorkers = 16
	binaryProbeBytes = 8 * 1024
)

type walkOptions struct {
	Root           string
	ShowHidden     bool
	IncludeIgnored bool
	ShouldStop     func() bool
	OnDir          func(absPath string, relPath string, entry os.DirEntry)
	OnFile         func(probeBuf []byte, absPath string, relPath string, entry os.DirEntry)
	OnReadDirError func()
}

type walkStats struct {
	SkippedIgnoredDirs int
}

type walkDirTask struct {
	absPath string
	relPath string
	ignore  *gitignoreLayer
}

type dirWorkQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	tasks   []walkDirTask
	pending int
	aborted bool
}

func newDirWorkQueue(initial walkDirTask) *dirWorkQueue {
	q := &dirWorkQueue{
		tasks:   []walkDirTask{initial},
		pending: 1,
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *dirWorkQueue) pop() (walkDirTask, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.tasks) == 0 && q.pending > 0 && !q.aborted {
		q.cond.Wait()
	}
	if q.aborted || len(q.tasks) == 0 {
		return walkDirTask{}, false
	}
	last := len(q.tasks) - 1
	task := q.tasks[last]
	q.tasks = q.tasks[:last]
	return task, true
}

func (q *dirWorkQueue) push(task walkDirTask) {
	q.mu.Lock()
	if !q.aborted {
		q.tasks = append(q.tasks, task)
		q.pending++
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *dirWorkQueue) doneOne() {
	q.mu.Lock()
	q.pending--
	if q.pending <= 0 {
		q.cond.Broadcast()
	}
	q.mu.Unlock()
}

func (q *dirWorkQueue) abort() {
	q.mu.Lock()
	if !q.aborted {
		q.aborted = true
		q.tasks = nil
		q.cond.Broadcast()
	}
	q.mu.Unlock()
}

func searchWorkerCount() int {
	count := runtime.GOMAXPROCS(0) * 2
	if count < minSearchWorkers {
		return minSearchWorkers
	}
	if count > maxSearchWorkers {
		return maxSearchWorkers
	}
	return count
}

// walkSearchTree 并行遍历搜索目录树：
// 跳过隐藏与默认忽略重目录（受 showHidden / includeIgnored 控制），
// 并在上下文取消或结果达到上限时即时广播终止所有工作协程。
func walkSearchTree(ctx context.Context, opts walkOptions) walkStats {
	queue := newDirWorkQueue(walkDirTask{absPath: opts.Root})
	var skippedIgnoredDirs atomic.Int64

	walkDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			queue.abort()
		case <-walkDone:
		}
	}()

	stopped := func() bool {
		if ctx.Err() != nil {
			queue.abort()
			return true
		}
		if opts.ShouldStop != nil && opts.ShouldStop() {
			queue.abort()
			return true
		}
		return false
	}

	workers := searchWorkerCount()
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			probeBuf := make([]byte, binaryProbeBytes)
			for {
				task, ok := queue.pop()
				if !ok {
					return
				}
				processWalkDir(task, opts, queue, probeBuf, &skippedIgnoredDirs, stopped)
				queue.doneOne()
			}
		}()
	}

	wg.Wait()
	close(walkDone)
	return walkStats{SkippedIgnoredDirs: int(skippedIgnoredDirs.Load())}
}

func processWalkDir(task walkDirTask, opts walkOptions, queue *dirWorkQueue, probeBuf []byte, skippedIgnoredDirs *atomic.Int64, stopped func() bool) {
	if stopped() {
		return
	}
	entries, err := os.ReadDir(task.absPath)
	if err != nil {
		if opts.OnReadDirError != nil {
			opts.OnReadDirError()
		}
		return
	}
	ignoreLayer := task.ignore
	if !opts.IncludeIgnored && hasGitignoreEntry(entries) {
		ignoreLayer = loadGitignoreLayer(task.ignore, task.absPath, task.relPath)
	}
	for _, entry := range entries {
		if stopped() {
			return
		}
		handleWalkEntry(task, entry, ignoreLayer, opts, queue, probeBuf, skippedIgnoredDirs)
	}
}

func handleWalkEntry(task walkDirTask, entry os.DirEntry, ignoreLayer *gitignoreLayer, opts walkOptions, queue *dirWorkQueue, probeBuf []byte, skippedIgnoredDirs *atomic.Int64) {
	name := entry.Name()
	if !opts.ShowHidden && isHiddenName(name) {
		return
	}
	relPath := joinRelSlash(task.relPath, name)
	absPath := filepath.Join(task.absPath, name)

	if entry.IsDir() {
		if !opts.IncludeIgnored && (isDefaultIgnoredDir(name) || ignoreLayer.isIgnored(relPath, name, true)) {
			skippedIgnoredDirs.Add(1)
			return
		}
		if opts.OnDir != nil {
			opts.OnDir(absPath, relPath, entry)
		}
		queue.push(walkDirTask{absPath: absPath, relPath: relPath, ignore: ignoreLayer})
		return
	}
	if !opts.IncludeIgnored && ignoreLayer.isIgnored(relPath, name, false) {
		return
	}
	if opts.OnFile != nil {
		opts.OnFile(probeBuf, absPath, relPath, entry)
	}
}

func hasGitignoreEntry(entries []os.DirEntry) bool {
	for _, entry := range entries {
		if !entry.IsDir() && entry.Name() == gitignoreFileName {
			return true
		}
	}
	return false
}

func joinRelSlash(base string, name string) string {
	if base == "" {
		return name
	}
	return base + "/" + name
}
