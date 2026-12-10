package bulksessions_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/bulksessions"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

const testSeed int64 = 20261211

func testRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := engine.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	return root
}

func newTestRegistry() *engine.Registry {
	registry := engine.NewRegistry()
	registry.RegisterTopic(base.New())
	registry.RegisterTopic(bulksessions.New())
	registry.RegisterPreset(engine.Preset{Name: "minimal", Description: "测试预设"})
	return registry
}

func runGenerate(t *testing.T, registry *engine.Registry, request engine.GenerateRequest) engine.GenerateResult {
	t.Helper()
	request.RepoRoot = testRepoRoot(t)
	if request.Mode == "" {
		request.Mode = engine.WriteModeFresh
	}
	if request.Scale == 0 {
		request.Scale = 1
	}
	result, err := engine.GenerateWithRegistry(context.Background(), registry, request)
	if err != nil {
		t.Fatalf("GenerateWithRegistry() error = %v", err)
	}
	return result
}

func newStorage(t *testing.T, outDir string) datastorage.System {
	t.Helper()
	system, err := datastorage.NewSystem(datastorage.Config{RootDir: outDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	return system
}

func reportByName(t *testing.T, reports []engine.TopicReport, name string) engine.TopicReport {
	t.Helper()
	for _, report := range reports {
		if report.Topic == name {
			return report
		}
	}
	t.Fatalf("缺少主题报告 %s", name)
	return engine.TopicReport{}
}

func loadRoleSessions(t *testing.T, storage datastorage.System, roleID string) []types.Session {
	t.Helper()
	ctx := context.Background()
	summaries, err := storage.ListSessions(ctx, roleID)
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	sessions := make([]types.Session, 0, len(summaries))
	for _, summary := range summaries {
		session, err := storage.LoadSession(ctx, roleID, summary.ID)
		if err != nil {
			t.Fatalf("LoadSession(%s) error = %v", summary.ID, err)
		}
		sessions = append(sessions, session)
	}
	return sessions
}

func TestScaleControlsVolume(t *testing.T) {
	registry := newTestRegistry()
	for _, scale := range []int{1, 2} {
		t.Run(fmt.Sprintf("scale=%d", scale), func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), "data")
			result := runGenerate(t, registry, engine.GenerateRequest{
				OutDir: outDir,
				Seed:   testSeed,
				Scale:  scale,
				Topics: []string{"bulk-sessions"},
			})
			report := reportByName(t, result.Reports, "bulk-sessions")
			wantSessions := 6 * scale
			if report.Counts["sessions"] != wantSessions {
				t.Fatalf("report.Counts[sessions] = %d, want %d", report.Counts["sessions"], wantSessions)
			}
			storage := newStorage(t, outDir)
			sessions := loadRoleSessions(t, storage, result.BaseEntities.RoleID)
			if len(sessions) != wantSessions {
				t.Fatalf("角色会话数量 = %d, want %d", len(sessions), wantSessions)
			}
			maxMessages := 20 * scale
			if maxMessages > 120 {
				maxMessages = 120
			}
			totalMessages := 0
			totalBranches := 0
			for _, session := range sessions {
				if len(session.Messages) < 8 || len(session.Messages) > maxMessages {
					t.Fatalf("会话 %q 消息数量 = %d, want [8, %d]", session.Title, len(session.Messages), maxMessages)
				}
				sessionBranches := countBranchMessages(session.Messages)
				if sessionBranches == 0 {
					t.Errorf("会话 %q 缺少分支节点", session.Title)
				}
				totalMessages += len(session.Messages)
				totalBranches += sessionBranches
			}
			if report.Counts["messages"] != totalMessages {
				t.Errorf("report.Counts[messages] = %d, want %d", report.Counts["messages"], totalMessages)
			}
			if report.Counts["branches"] != totalBranches {
				t.Errorf("report.Counts[branches] = %d, want %d", report.Counts["branches"], totalBranches)
			}
			if totalBranches < wantSessions {
				t.Errorf("分支节点总数 = %d, want >= %d", totalBranches, wantSessions)
			}
		})
	}
}

func TestSameSeedProducesIdenticalSessions(t *testing.T) {
	registry := newTestRegistry()
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	first := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: firstDir,
		Seed:   testSeed,
		Scale:  2,
		Topics: []string{"bulk-sessions"},
	})
	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: secondDir,
		Seed:   testSeed,
		Scale:  2,
		Topics: []string{"bulk-sessions"},
	})
	firstSessions := loadRoleSessions(t, newStorage(t, firstDir), first.BaseEntities.RoleID)
	secondSessions := loadRoleSessions(t, newStorage(t, secondDir), second.BaseEntities.RoleID)
	if len(firstSessions) != len(secondSessions) {
		t.Fatalf("两次生成会话数 = %d/%d", len(firstSessions), len(secondSessions))
	}
	for index := range firstSessions {
		left := firstSessions[index]
		right := secondSessions[index]
		if left.Title != right.Title {
			t.Fatalf("第 %d 个会话标题 = %q/%q", index, left.Title, right.Title)
		}
		if !reflect.DeepEqual(left.Messages, right.Messages) {
			t.Fatalf("第 %d 个会话（%s）消息内容不一致", index, left.Title)
		}
		if !left.CreatedAt.Equal(right.CreatedAt) || !left.UpdatedAt.Equal(right.UpdatedAt) || !left.LastActive.Equal(right.LastActive) {
			t.Fatalf("第 %d 个会话（%s）时间戳不一致", index, left.Title)
		}
	}
}

func TestAppendDiscoversGroupsAndWorkspaces(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	first := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Scale:  1,
		Topics: []string{"bulk-sessions"},
	})
	storage := newStorage(t, outDir)
	ctx := context.Background()
	roleID := first.BaseEntities.RoleID
	fixedTime := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	groupID := "td-b001-group-bulk"
	group := types.ChatGroup{
		ID:              groupID,
		Name:            "压测群组",
		Mode:            "roundRobin",
		MemberRoleIDs:   []string{roleID},
		RoundRobinOrder: []string{roleID},
		CreatedAt:       fixedTime,
		UpdatedAt:       fixedTime,
	}
	if err := storage.SaveChatGroup(ctx, group); err != nil {
		t.Fatalf("SaveChatGroup() error = %v", err)
	}
	workspaceDir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	workspaceID := "td-b001-workspace-bulk"
	workspace := types.Workspace{
		ID:                workspaceID,
		Name:              "压测工作区",
		Directories:       []types.WorkspaceDirectory{{Path: workspaceDir, Alias: "sandbox"}},
		RegisteredRoleIDs: []string{roleID},
		CreatedAt:         fixedTime,
		UpdatedAt:         fixedTime,
	}
	if err := storage.SaveWorkspace(ctx, workspace); err != nil {
		t.Fatalf("SaveWorkspace() error = %v", err)
	}

	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Scale:  1,
		Topics: []string{"bulk-sessions"},
		Mode:   engine.WriteModeAppend,
	})
	report := reportByName(t, second.Reports, "bulk-sessions")
	roleSessions := loadRoleSessions(t, storage, roleID)
	if len(roleSessions) != 12 {
		t.Fatalf("append 后角色会话数量 = %d, want 12", len(roleSessions))
	}
	groupSessions := loadGroupSessions(t, storage, groupID)
	if len(groupSessions) != 2 {
		t.Fatalf("append 后群组会话数量 = %d, want 2", len(groupSessions))
	}
	workspaceSessions := loadWorkspaceSessions(t, storage, workspaceID, roleID)
	if len(workspaceSessions) != 2 {
		t.Fatalf("append 后工作区会话数量 = %d, want 2", len(workspaceSessions))
	}
	if report.Counts["sessions"] != 10 {
		t.Errorf("append 批次报告 sessions = %d, want 10", report.Counts["sessions"])
	}
	appendedMessages := 0
	for _, session := range roleSessions {
		if strings.HasPrefix(session.Title, second.BatchPrefix+" ") {
			appendedMessages += len(session.Messages)
		}
	}
	for _, session := range groupSessions {
		appendedMessages += len(session.Messages)
	}
	for _, session := range workspaceSessions {
		appendedMessages += len(session.Messages)
	}
	if report.Counts["messages"] != appendedMessages {
		t.Errorf("append 批次报告 messages = %d, want %d", report.Counts["messages"], appendedMessages)
	}
	for _, session := range groupSessions {
		if !strings.HasPrefix(session.Title, second.BatchPrefix+" ") {
			t.Errorf("群组会话标题 %q 缺少批次前缀", session.Title)
		}
		if session.GroupID != groupID {
			t.Errorf("群组会话 GroupID = %q, want %q", session.GroupID, groupID)
		}
	}
	for _, session := range workspaceSessions {
		if !strings.HasPrefix(session.Title, second.BatchPrefix+" ") {
			t.Errorf("工作区会话标题 %q 缺少批次前缀", session.Title)
		}
		if session.WorkspaceID != workspaceID || session.RoleID != roleID {
			t.Errorf("工作区会话作用域 = %q/%q", session.WorkspaceID, session.RoleID)
		}
	}
}

func loadGroupSessions(t *testing.T, storage datastorage.System, groupID string) []types.Session {
	t.Helper()
	ctx := context.Background()
	summaries, err := storage.ListGroupSessions(ctx, groupID)
	if err != nil {
		t.Fatalf("ListGroupSessions() error = %v", err)
	}
	sessions := make([]types.Session, 0, len(summaries))
	for _, summary := range summaries {
		session, err := storage.LoadGroupSession(ctx, groupID, summary.ID)
		if err != nil {
			t.Fatalf("LoadGroupSession(%s) error = %v", summary.ID, err)
		}
		sessions = append(sessions, session)
	}
	return sessions
}

func loadWorkspaceSessions(t *testing.T, storage datastorage.System, workspaceID string, roleID string) []types.Session {
	t.Helper()
	ctx := context.Background()
	summaries, err := storage.ListWorkspaceSessions(ctx, workspaceID, roleID)
	if err != nil {
		t.Fatalf("ListWorkspaceSessions() error = %v", err)
	}
	sessions := make([]types.Session, 0, len(summaries))
	for _, summary := range summaries {
		session, err := storage.LoadWorkspaceSession(ctx, workspaceID, roleID, summary.ID)
		if err != nil {
			t.Fatalf("LoadWorkspaceSession(%s) error = %v", summary.ID, err)
		}
		sessions = append(sessions, session)
	}
	return sessions
}

func countBranchMessages(messages []types.Message) int {
	count := 0
	for _, message := range messages {
		if message.BranchID != "" && message.BranchID != "main" {
			count++
		}
	}
	return count
}
