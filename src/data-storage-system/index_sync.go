package datastorage

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eucli-box/pkg/types"
)

const indexScanConcurrency = 8

// mapConcurrent 以有界并发执行磁盘扫描转换并保持确定性顺序。
// 条目较少时直接串行执行，避免无谓协程开销；任一条目失败立即取消同行工作并返回首个错误。
func mapConcurrent[In any, Out any](ctx context.Context, items []In, fn func(context.Context, In) (Out, bool, error)) ([]Out, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) < indexScanConcurrency {
		out := make([]Out, 0, len(items))
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value, ok, err := fn(ctx, item)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, value)
			}
		}
		return out, nil
	}

	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]Out, len(items))
	present := make([]bool, len(items))
	var cursor atomic.Int64
	var firstErr error
	var errOnce sync.Once

	workers := indexScanConcurrency
	if len(items) < workers {
		workers = len(items)
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wg.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				idx := int(cursor.Add(1) - 1)
				if idx >= len(items) {
					return
				}
				value, ok, err := fn(workCtx, items[idx])
				if err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
				results[idx] = value
				present[idx] = ok
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Out, 0, len(items))
	for index := range results {
		if present[index] {
			out = append(out, results[index])
		}
	}
	return out, nil
}

// SyncIndexes 执行全领域增量索引校验与自愈：
// 未变化的域与作用域零全量读取、零磁盘写入；仅重建缺失、损坏、脏位或目录漂移的索引。
// 单个领域的坏数据不阻断其余健康领域，仅在上下文取消时立即中止。
func (s *system) SyncIndexes(ctx context.Context) error {
	start := time.Now()
	rebuiltDomains := 0
	var errs []error

	runDomain := func(fn func(context.Context) (bool, error)) bool {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			return false
		}
		rebuilt, err := fn(ctx)
		if err != nil {
			errs = append(errs, err)
			return ctx.Err() == nil
		}
		if rebuilt {
			rebuiltDomains++
		}
		return true
	}

	steps := []func(context.Context) (bool, error){
		s.syncRoleIndex,
		s.syncWorkspaceIndex,
		s.syncProviderIndex,
		s.syncToolIndex,
		s.syncStickerIndexes,
	}
	for _, step := range steps {
		if !runDomain(step) {
			return errors.Join(errs...)
		}
	}

	if ctx.Err() != nil {
		errs = append(errs, ctx.Err())
		return errors.Join(errs...)
	}
	scopesChecked, scopesRebuilt, sessionErr := s.syncSessionIndexes(ctx)
	if sessionErr != nil {
		errs = append(errs, sessionErr)
		if ctx.Err() != nil {
			return errors.Join(errs...)
		}
	}
	if scopesRebuilt > 0 {
		rebuiltDomains++
	}

	for _, step := range []func(context.Context) (bool, error){
		s.syncRequestRecordIndex,
		s.syncRecycleIndex,
	} {
		if !runDomain(step) {
			return errors.Join(errs...)
		}
	}

	log.Printf("data-storage-system: 启动索引校验完成（耗时 %s，重建域 %d，重建会话作用域 %d/%d）",
		time.Since(start).Round(time.Millisecond), rebuiltDomains, scopesRebuilt, scopesChecked)
	return errors.Join(errs...)
}

func (s *system) syncRoleIndex(ctx context.Context) (bool, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	roles, err := s.ListRoles(ctx)
	if err != nil {
		return false, err
	}
	return writeIndexIfChanged(ctx, filepath.Join(s.paths.rolesRoot(), "index.json"), rootIndex[types.RoleSummary]{Items: roles})
}

func (s *system) syncWorkspaceIndex(ctx context.Context) (bool, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	workspaces, err := s.ListWorkspaces(ctx)
	if err != nil {
		return false, err
	}
	return writeIndexIfChanged(ctx, filepath.Join(s.paths.workspacesRoot(), "index.json"), rootIndex[types.WorkspaceSummary]{Items: workspaces})
}

func (s *system) syncProviderIndex(ctx context.Context) (bool, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	providers, err := s.ListProviders(ctx)
	if err != nil {
		return false, err
	}
	return writeIndexIfChanged(ctx, filepath.Join(s.paths.providersRoot(), "index.json"), rootIndex[types.ProviderSummary]{Items: providers})
}

func (s *system) syncToolIndex(ctx context.Context) (bool, error) {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	tools, err := s.ListTools(ctx)
	if err != nil {
		return false, err
	}
	return writeIndexIfChanged(ctx, s.toolIndexFile(), rootIndex[types.ToolSummary]{Items: tools})
}

// syncRecycleIndex 增量校验回收站索引：
// 当现有 index.json 与目录条目一致时零 deleted-at.json 读取、零写入；
// 局部漂移时仅补读新增目录的 deleted-at.json。
func (s *system) syncRecycleIndex(ctx context.Context) (bool, error) {
	s.recycleMu.Lock()
	defer s.recycleMu.Unlock()

	root := s.paths.recycleRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, storageReadFailed("failed to scan recycle directory", err)
	}
	diskIDs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			diskIDs[entry.Name()] = struct{}{}
		}
	}

	indexPath := filepath.Join(root, "index.json")
	existing, readErr := readJSON[rootIndex[types.RecycleRecord]](ctx, indexPath)
	if readErr != nil {
		if len(diskIDs) == 0 && errors.Is(readErr, os.ErrNotExist) {
			return false, nil
		}
		if err := rebuildRecycleIndexLocked(ctx, s.paths); err != nil {
			return false, err
		}
		return true, nil
	}

	kept, seen, hadDanglingOrDup := filterValidRecycleRecords(existing.Items, diskIDs)
	extraIDs := missingMapIDs(diskIDs, seen)
	if !hadDanglingOrDup && len(extraIDs) == 0 {
		return false, nil
	}

	added, err := loadRecycleRecordsByIDs(ctx, root, extraIDs)
	if err != nil {
		return false, err
	}
	if !hadDanglingOrDup && len(added) == 0 {
		return false, nil
	}
	merged := append(kept, added...)
	sortRecycleRecords(merged)
	if err := writeIndex(ctx, indexPath, rootIndex[types.RecycleRecord]{Items: merged}); err != nil {
		return false, err
	}
	return true, nil
}

// appendRecycleIndex 在 recycleMu 保护下把新删除条目增量并入 recycle/index.json，
// 避免每次删除都全量重扫历史回收站目录。
func appendRecycleIndex(ctx context.Context, paths paths, record types.RecycleRecord) error {
	indexPath := filepath.Join(paths.recycleRoot(), "index.json")
	existing, err := readJSON[rootIndex[types.RecycleRecord]](ctx, indexPath)
	if err != nil {
		return rebuildRecycleIndexLocked(ctx, paths)
	}
	records := make([]types.RecycleRecord, 0, len(existing.Items)+1)
	for _, item := range existing.Items {
		if item.ID == record.ID {
			continue
		}
		records = append(records, item)
	}
	records = append(records, record)
	sortRecycleRecords(records)
	return writeIndex(ctx, indexPath, rootIndex[types.RecycleRecord]{Items: records})
}

func filterValidRecycleRecords(items []types.RecycleRecord, diskIDs map[string]struct{}) ([]types.RecycleRecord, map[string]struct{}, bool) {
	kept := make([]types.RecycleRecord, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	hadDanglingOrDup := false
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			hadDanglingOrDup = true
			continue
		}
		if _, exists := diskIDs[id]; !exists {
			hadDanglingOrDup = true
			continue
		}
		if _, dup := seen[id]; dup {
			hadDanglingOrDup = true
			continue
		}
		seen[id] = struct{}{}
		kept = append(kept, item)
	}
	return kept, seen, hadDanglingOrDup
}

func missingMapIDs(diskIDs map[string]struct{}, seen map[string]struct{}) []string {
	if len(diskIDs) <= len(seen) {
		return nil
	}
	extra := make([]string, 0, len(diskIDs)-len(seen))
	for id := range diskIDs {
		if _, ok := seen[id]; !ok {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	return extra
}

func loadRecycleRecordsByIDs(ctx context.Context, root string, ids []string) ([]types.RecycleRecord, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return mapConcurrent(ctx, ids, func(ctx context.Context, id string) (types.RecycleRecord, bool, error) {
		target := filepath.Join(root, id, "deleted-at.json")
		if !dataFileExists(target) {
			return types.RecycleRecord{}, false, nil
		}
		record, err := readJSON[types.RecycleRecord](ctx, target)
		if err != nil {
			return types.RecycleRecord{}, false, err
		}
		return record, true, nil
	})
}

func sortRecycleRecords(records []types.RecycleRecord) {
	sort.Slice(records, func(i, j int) bool {
		if !records[i].DeletedAt.Equal(records[j].DeletedAt) {
			return records[i].DeletedAt.After(records[j].DeletedAt)
		}
		return records[i].ID < records[j].ID
	})
}
