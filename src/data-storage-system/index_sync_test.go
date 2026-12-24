package datastorage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func reopenStorageSystem(t testing.TB, root string) *system {
	t.Helper()
	created, err := NewSystem(Config{RootDir: root})
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	sys, ok := created.(*system)
	if !ok {
		t.Fatalf("unexpected system type %T", created)
	}
	if err := sys.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	return sys
}

func TestInitializeSkipsFullIndexScan(t *testing.T) {
	first := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 10; i++ {
		session := types.Session{
			ID:         fmt.Sprintf("session-%02d", i),
			RoleID:     "developer",
			Title:      fmt.Sprintf("Chat %d", i),
			Status:     string(types.RunStatusCompleted),
			CreatedAt:  now,
			UpdatedAt:  now,
			LastActive: now.Add(time.Duration(i) * time.Second),
		}
		if err := first.SaveSession(ctx, session); err != nil {
			t.Fatalf("SaveSession(%d) error = %v", i, err)
		}
	}

	reopened := reopenStorageSystem(t, first.paths.root)
	metrics := reopened.SessionStorageMetrics()
	if metrics.IndexRebuilds != 0 || metrics.DataReads != 0 || metrics.IndexWrites != 0 {
		t.Fatalf("Initialize() must not scan or rewrite indexes, metrics = %+v", metrics)
	}
}

func TestSyncIndexesSkipsUnchangedDomains(t *testing.T) {
	first := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()

	if err := first.SaveRole(ctx, types.Role{ID: "developer", Name: "Developer", UpdatedAt: now}); err != nil {
		t.Fatalf("SaveRole() error = %v", err)
	}
	if err := first.SaveSession(ctx, types.Session{
		ID: "session-1", RoleID: "developer", Title: "Clean", Status: string(types.RunStatusCompleted),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}
	if _, err := first.AppendRequestRecord(ctx, types.RequestRecord{
		ID: "req-1", CreatedAt: now, Method: "POST", URL: "https://api.example.com", Body: "{}",
	}); err != nil {
		t.Fatalf("AppendRequestRecord() error = %v", err)
	}
	if err := first.SaveSession(ctx, types.Session{
		ID: "session-del", RoleID: "developer", Title: "Del", Status: string(types.RunStatusCompleted),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("SaveSession(del) error = %v", err)
	}
	if err := first.DeleteSession(ctx, "developer", "session-del"); err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	if err := first.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes(first) error = %v", err)
	}

	reopened := reopenStorageSystem(t, first.paths.root)
	// 故意破坏已索引条目的底层文件，验证增量校验在目录无变化时零读取、零重写。
	if err := os.WriteFile(filepath.Join(reopened.paths.root, "sessions", "roles", "developer", "session-1", "data.json"), []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt session data.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(reopened.paths.root, "request-records", "req-1", "summary.json"), []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt request summary.json: %v", err)
	}

	if err := reopened.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes(unchanged) error = %v", err)
	}
	metrics := reopened.SessionStorageMetrics()
	if metrics.IndexRebuilds != 0 || metrics.IndexWrites != 0 || metrics.DataReads != 0 {
		t.Fatalf("unchanged SyncIndexes must skip rebuild/write/data-read, metrics = %+v", metrics)
	}
}

func TestSyncIndexesHealsDirtyAndDivergentScopesOnly(t *testing.T) {
	first := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, roleID := range []string{"role-dirty", "role-added", "role-removed", "role-clean"} {
		if err := first.SaveSession(ctx, types.Session{
			ID: "s1", RoleID: roleID, Title: roleID, Status: string(types.RunStatusCompleted),
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}); err != nil {
			t.Fatalf("SaveSession(%s) error = %v", roleID, err)
		}
	}

	cleanScope := roleSessionScope("role-clean")
	cleanIndexBefore := readSessionIndexDocument(t, first, cleanScope)

	// 1. role-dirty：标记脏位
	dirtyScope := roleSessionScope("role-dirty")
	dirtyDoc := readSessionIndexDocument(t, first, dirtyScope)
	dirtyDoc.Dirty = true
	dirtyIndexPath, _ := first.sessionIndexFile(dirtyScope)
	if err := writeJSON(ctx, dirtyIndexPath, dirtyDoc); err != nil {
		t.Fatalf("write dirty index: %v", err)
	}

	// 2. role-added：磁盘外部新增会话目录
	externalDir := filepath.Join(first.paths.root, "sessions", "roles", "role-added", "s2-external")
	if err := os.MkdirAll(externalDir, 0o755); err != nil {
		t.Fatalf("mkdir external session: %v", err)
	}
	if err := writeJSON(ctx, filepath.Join(externalDir, "data.json"), types.Session{
		ID: "s2-external", RoleID: "role-added", Title: "External", Status: string(types.RunStatusRunning),
		CreatedAt: now, UpdatedAt: now, LastActive: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("write external session: %v", err)
	}

	// 3. role-removed：磁盘外部删除会话目录
	if err := os.RemoveAll(filepath.Join(first.paths.root, "sessions", "roles", "role-removed", "s1")); err != nil {
		t.Fatalf("remove session dir: %v", err)
	}

	// 4. role-clean：故意破坏底层 data.json 以证明未触碰该健康作用域
	if err := os.WriteFile(filepath.Join(first.paths.root, "sessions", "roles", "role-clean", "s1", "data.json"), []byte("not-json"), 0o644); err != nil {
		t.Fatalf("corrupt clean session data: %v", err)
	}

	reopened := reopenStorageSystem(t, first.paths.root)
	if err := reopened.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes() error = %v", err)
	}

	if metrics := reopened.SessionStorageMetrics(); metrics.IndexRebuilds != 3 {
		t.Fatalf("IndexRebuilds = %d, want 3 (dirty + added + removed only)", metrics.IndexRebuilds)
	}
	cleanIndexAfter := readSessionIndexDocument(t, reopened, cleanScope)
	if cleanIndexAfter.Rev != cleanIndexBefore.Rev {
		t.Fatalf("clean scope Rev changed: before=%d after=%d", cleanIndexBefore.Rev, cleanIndexAfter.Rev)
	}
	addedSummaries, err := reopened.ListSessions(ctx, "role-added")
	if err != nil {
		t.Fatalf("ListSessions(role-added) error = %v", err)
	}
	if len(addedSummaries) != 2 || addedSummaries[0].ID != "s2-external" || !addedSummaries[0].NeedsRecovery {
		t.Fatalf("role-added summaries = %#v", addedSummaries)
	}
	removedSummaries, err := reopened.ListSessions(ctx, "role-removed")
	if err != nil {
		t.Fatalf("ListSessions(role-removed) error = %v", err)
	}
	if len(removedSummaries) != 0 {
		t.Fatalf("role-removed summaries = %#v, want empty", removedSummaries)
	}
}

func TestSyncIndexesUpgradesLegacySchema4SessionIndex(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()

	if err := sys.SaveSession(ctx, types.Session{
		ID: "s-running", RoleID: "developer", Title: "Running", Status: string(types.RunStatusRunning),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	scope := roleSessionScope("developer")
	doc := readSessionIndexDocument(t, sys, scope)
	doc.SchemaVersion = 4
	doc.Sessions[0].NeedsRecovery = false
	indexPath, _ := sys.sessionIndexFile(scope)
	if err := writeJSON(ctx, indexPath, doc); err != nil {
		t.Fatalf("write legacy v4 index: %v", err)
	}

	if err := sys.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes() error = %v", err)
	}
	upgraded := readSessionIndexDocument(t, sys, scope)
	if upgraded.SchemaVersion != sessionIndexSchemaVersion {
		t.Fatalf("schemaVersion = %d, want %d", upgraded.SchemaVersion, sessionIndexSchemaVersion)
	}
	if len(upgraded.Sessions) != 1 || !upgraded.Sessions[0].NeedsRecovery {
		t.Fatalf("upgraded sessions = %#v, want NeedsRecovery=true", upgraded.Sessions)
	}
}

func TestSyncIndexesHealsRequestRecordsIncrementally(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()

	for i := 0; i < 3; i++ {
		if _, err := sys.AppendRequestRecord(ctx, types.RequestRecord{
			ID: fmt.Sprintf("rec-%d", i), CreatedAt: now.Add(time.Duration(i) * time.Second),
			Method: "POST", URL: "https://api.example.com", Body: "{}",
		}); err != nil {
			t.Fatalf("AppendRequestRecord(%d) error = %v", i, err)
		}
	}

	// 外部新增 rec-3，同时故意损坏 rec-0 的 summary.json 验证增量校验复用旧摘要不重读 rec-0。
	extraDir := filepath.Join(sys.paths.requestRecordsRoot(), "rec-3")
	if err := writeJSON(ctx, filepath.Join(extraDir, "summary.json"), types.RequestRecordSummary{
		ID: "rec-3", CreatedAt: now.Add(3 * time.Second), Method: "POST", URL: "https://api.example.com", Status: 200,
	}); err != nil {
		t.Fatalf("write extra summary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sys.paths.requestRecordsRoot(), "rec-0", "summary.json"), []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt rec-0 summary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sys.paths.requestRecordsRoot(), "rec-0", "data.json"), []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt rec-0 data: %v", err)
	}

	if err := sys.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes() error = %v", err)
	}
	records, err := sys.ListRequestRecords(ctx)
	if err != nil {
		t.Fatalf("ListRequestRecords() error = %v", err)
	}
	if len(records) != 4 || records[0].ID != "rec-3" {
		t.Fatalf("records after incremental sync = %#v", records)
	}

	// 验证 ListRequestRecords 在 index.json 缺失时可即时自愈。
	if err := os.RemoveAll(filepath.Join(sys.paths.requestRecordsRoot(), "rec-0")); err != nil {
		t.Fatalf("remove rec-0: %v", err)
	}
	if err := os.Remove(sys.requestRecordIndexFile()); err != nil {
		t.Fatalf("remove request-records index: %v", err)
	}
	healed, err := sys.ListRequestRecords(ctx)
	if err != nil {
		t.Fatalf("ListRequestRecords(missing index) error = %v", err)
	}
	if len(healed) != 3 || healed[0].ID != "rec-3" {
		t.Fatalf("healed records = %#v", healed)
	}
}

func TestSyncIndexesAndDeleteMaintainRecycleIndexIncrementally(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	now := time.Now().UTC()

	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("session-del-%d", i)
		if err := sys.SaveSession(ctx, types.Session{
			ID: id, RoleID: "developer", Title: id, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}); err != nil {
			t.Fatalf("SaveSession(%s) error = %v", id, err)
		}
		if err := sys.DeleteSession(ctx, "developer", id); err != nil {
			t.Fatalf("DeleteSession(%s) error = %v", id, err)
		}
	}

	// 故意损坏一条既有回收站条目的 deleted-at.json，验证后续删除与无变化同步都不再重扫旧条目。
	recycleEntries, err := os.ReadDir(sys.paths.recycleRoot())
	if err != nil {
		t.Fatalf("ReadDir(recycle) error = %v", err)
	}
	corruptedOld := false
	for _, entry := range recycleEntries {
		if entry.IsDir() {
			if err := os.WriteFile(filepath.Join(sys.paths.recycleRoot(), entry.Name(), "deleted-at.json"), []byte("corrupt"), 0o644); err != nil {
				t.Fatalf("corrupt deleted-at.json: %v", err)
			}
			corruptedOld = true
			break
		}
	}
	if !corruptedOld {
		t.Fatal("expected at least one recycle entry")
	}

	// 再次删除一条会话：应通过 appendRecycleIndex 增量并入，不因旧条目的坏文件失败。
	if err := sys.SaveSession(ctx, types.Session{
		ID: "session-del-new", RoleID: "developer", Title: "new", CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("SaveSession(new) error = %v", err)
	}
	if err := sys.DeleteSession(ctx, "developer", "session-del-new"); err != nil {
		t.Fatalf("DeleteSession(new) error = %v", err)
	}
	if err := sys.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes() error = %v", err)
	}
	index, err := readJSON[rootIndex[types.RecycleRecord]](ctx, filepath.Join(sys.paths.recycleRoot(), "index.json"))
	if err != nil {
		t.Fatalf("read recycle index: %v", err)
	}
	if len(index.Items) != 4 {
		t.Fatalf("recycle index items = %d, want 4", len(index.Items))
	}
}

func TestSaveSessionMessagesEnforcesExpectedVersionCAS(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	session, err := sys.CreateSession(ctx, "developer", "CAS")
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if _, err := sys.UpdateSessionTitle(ctx, "developer", session.ID, "Updated"); err != nil {
		t.Fatalf("UpdateSessionTitle() error = %v", err)
	}
	// 当前版本为 2，携带旧版本 1 必须触发 storage.conflict。
	err = sys.SaveSessionMessages(ctx, types.SessionMessageSave{
		Session:         session,
		Status:          types.RunStatusFailed,
		ExpectedVersion: 1,
	})
	assertAppErrorCode(t, err, "storage.conflict")

	// 携带正确版本 2 应成功写入并推进至版本 3。
	err = sys.SaveSessionMessages(ctx, types.SessionMessageSave{
		Session:         session,
		Status:          types.RunStatusFailed,
		ExpectedVersion: 2,
	})
	if err != nil {
		t.Fatalf("SaveSessionMessages(expectedVersion=2) error = %v", err)
	}
	loaded, err := sys.LoadSession(ctx, "developer", session.ID)
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if loaded.Version != 3 || loaded.Status != string(types.RunStatusFailed) {
		t.Fatalf("loaded = version:%d status:%q, want version:3 status:failed", loaded.Version, loaded.Status)
	}
}

// TestColdStartScale4000Items 模拟真实 4,000 份历史数据（2,500 会话 + 1,000 回收站 + 500 请求记录），
// 验证冷启动初始化、无变化增量校验、全量重建与增量删除的实际耗时与零无效读盘行为。
func TestColdStartScale4000Items(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 4000-item scale test in short mode")
	}
	ctx := context.Background()
	root := t.TempDir()
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if err := WriteStorageVersion(ctx, root, StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	sys := reopenStorageSystem(t, root)

	// 1. 直接铺设 2,500 份历史会话（分布于 10 个角色 + 10 个工作区角色作用域），连同合法 v5 索引。
	const (
		roleScopeCount      = 10
		workspaceScopeCount = 10
		sessionsPerScope    = 125 // 20 * 125 = 2,500 sessions
		recycleCount        = 1000
		requestRecordCount  = 500
	)
	if _, err := sys.SaveRequestRecordConfig(ctx, types.RequestRecordConfig{Enabled: true, Limit: requestRecordCount}); err != nil {
		t.Fatalf("SaveRequestRecordConfig() error = %v", err)
	}

	writeFastJSON := func(target string, value any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", target, err)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", target, err)
		}
		if err := os.WriteFile(target, append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("write %s: %v", target, err)
		}
	}

	seedScope := func(scope sessionScope, prefix string) {
		summaries := make([]types.SessionSummary, 0, sessionsPerScope)
		for i := 0; i < sessionsPerScope; i++ {
			id := fmt.Sprintf("%s-s-%04d", prefix, i)
			ts := now.Add(time.Duration(i) * time.Second)
			session := types.Session{
				ID:          id,
				RoleID:      scope.RoleID,
				WorkspaceID: scope.WorkspaceID,
				Title:       "历史会话 " + id,
				Status:      string(types.RunStatusCompleted),
				Version:     2,
				CreatedAt:   ts,
				UpdatedAt:   ts,
				LastActive:  ts,
				Messages: []types.Message{
					{ID: "u1", Type: "user", Content: "这是一条历史用户消息，用来模拟真实会话体量。", BranchID: "main", CreatedAt: ts, UpdatedAt: ts},
					{ID: "a1", Type: "assistant", Content: "这是一条历史助手回复，包含完整正文内容。", ParentMessageID: "u1", BranchID: "main", CreatedAt: ts, UpdatedAt: ts},
				},
			}
			if scope.Kind == sessionScopeRole {
				session.RoleID = scope.ID
			}
			dataPath, err := sys.sessionDataFile(scope, id)
			if err != nil {
				t.Fatalf("sessionDataFile: %v", err)
			}
			writeFastJSON(dataPath, toSessionStorageDocument(session))
			summaries = append(summaries, sessionSummaryFromStored(session, scope))
		}
		indexPath, err := sys.sessionIndexFile(scope)
		if err != nil {
			t.Fatalf("sessionIndexFile: %v", err)
		}
		writeFastJSON(indexPath, newSessionIndexDocument(1, summaries))
	}

	for r := 0; r < roleScopeCount; r++ {
		roleID := fmt.Sprintf("role-%02d", r)
		seedScope(roleSessionScope(roleID), roleID)
	}
	for w := 0; w < workspaceScopeCount; w++ {
		wsID := fmt.Sprintf("ws-%02d", w)
		roleID := fmt.Sprintf("role-%02d", w%roleScopeCount)
		seedScope(workspaceSessionScope(wsID, roleID), wsID+"-"+roleID)
	}

	// 2. 铺设 1,000 条回收站条目及 recycle/index.json。
	recycleRecords := make([]types.RecycleRecord, 0, recycleCount)
	for i := 0; i < recycleCount; i++ {
		rec := types.RecycleRecord{
			ID:           fmt.Sprintf("session-recycled-%04d", i),
			OriginalID:   fmt.Sprintf("orig-%04d", i),
			OriginalType: types.StorageItemSession,
			DeletedAt:    now.Add(time.Duration(i) * time.Second),
		}
		writeFastJSON(filepath.Join(sys.paths.recycleRoot(), rec.ID, "deleted-at.json"), rec)
		recycleRecords = append(recycleRecords, rec)
	}
	sortRecycleRecords(recycleRecords)
	writeFastJSON(filepath.Join(sys.paths.recycleRoot(), "index.json"), rootIndex[types.RecycleRecord]{Items: recycleRecords})

	// 3. 铺设 500 条请求记录及 request-records/index.json。
	reqSummaries := make([]types.RequestRecordSummary, 0, requestRecordCount)
	for i := 0; i < requestRecordCount; i++ {
		sum := types.RequestRecordSummary{
			ID:         fmt.Sprintf("req-%04d", i),
			CreatedAt:  now.Add(time.Duration(i) * time.Second),
			Method:     "POST",
			URL:        "https://api.example.com/v1/chat/completions",
			Status:     200,
			DurationMs: 120,
		}
		writeFastJSON(filepath.Join(sys.paths.requestRecordsRoot(), sum.ID, "summary.json"), sum)
		reqSummaries = append(reqSummaries, sum)
	}
	sortRequestRecordSummaries(reqSummaries)
	writeFastJSON(sys.requestRecordIndexFile(), requestRecordIndex{Records: reqSummaries})

	// 补齐其余目录索引，进入稳态冷启动基准。
	if err := sys.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes(seed) error = %v", err)
	}

	// 基准 1：稳态冷启动 Initialize 耗时（必须极快，不扫任何历史文件）。
	initStart := time.Now()
	cold := reopenStorageSystem(t, root)
	initElapsed := time.Since(initStart)
	if metrics := cold.SessionStorageMetrics(); metrics.DataReads != 0 || metrics.IndexRebuilds != 0 {
		t.Fatalf("cold Initialize read data/rebuilt index: %+v", metrics)
	}
	if initElapsed > 1*time.Second {
		t.Fatalf("cold Initialize took %s on 4000 items, want < 1s", initElapsed)
	}

	// 基准 2：无变化后台 SyncIndexes 耗时与零无效读盘。
	syncStart := time.Now()
	if err := cold.SyncIndexes(ctx); err != nil {
		t.Fatalf("SyncIndexes(unchanged 4000) error = %v", err)
	}
	syncElapsed := time.Since(syncStart)
	if metrics := cold.SessionStorageMetrics(); metrics.DataReads != 0 || metrics.IndexRebuilds != 0 || metrics.IndexWrites != 0 {
		t.Fatalf("unchanged SyncIndexes on 4000 items must not rebuild/write: %+v", metrics)
	}
	if syncElapsed > 2*time.Second {
		t.Fatalf("unchanged SyncIndexes on 4000 items took %s, want < 2s", syncElapsed)
	}

	// 基准 3：单次删除在 1,000 条回收站规模下的耗时（增量更新 recycle/index.json）。
	delStart := time.Now()
	if err := cold.DeleteSession(ctx, "role-00", "role-00-s-0000"); err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	delElapsed := time.Since(delStart)

	// 基准 4：枚举真实会话作用域，验证数量恰好 20（无笛卡尔空探测）。
	scopes, err := cold.ListSessionScopes(ctx)
	if err != nil {
		t.Fatalf("ListSessionScopes() error = %v", err)
	}
	if len(scopes) != roleScopeCount+workspaceScopeCount {
		t.Fatalf("ListSessionScopes() = %d, want %d", len(scopes), roleScopeCount+workspaceScopeCount)
	}

	t.Logf("4,000-item cold-start metrics: Initialize=%s, SyncIndexes(unchanged)=%s, DeleteSession(1000 recycle)=%s, Scopes=%d",
		initElapsed.Round(time.Millisecond), syncElapsed.Round(time.Millisecond), delElapsed.Round(time.Millisecond), len(scopes))
}
