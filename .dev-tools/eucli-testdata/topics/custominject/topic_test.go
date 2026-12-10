package custominject_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/custominject"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

const testSeed int64 = 20261211

const validSpec = `{
  "sessions": [
    {
      "title": "排障复现会话",
      "messages": [
        { "type": "user", "content": "复现输入" },
        { "type": "assistant", "content": "复现回复", "reasoning": "可选思考内容" },
        { "type": "user", "content": "分支追问", "parentIndex": 0, "branchId": "branch-b" },
        { "type": "assistant", "content": "失败样本", "parentIndex": 2, "errorMessage": "上游返回 502" }
      ]
    }
  ]
}`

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
	registry.RegisterTopic(custominject.New())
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

func TestValidSpecInjectsSessionWithBranchesAndErrors(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{
		OutDir:     outDir,
		Seed:       testSeed,
		Topics:     []string{"custom-inject"},
		CustomJSON: validSpec,
	})
	report := reportByName(t, result.Reports, "custom-inject")
	if report.Counts["sessions"] != 1 || report.Counts["messages"] != 4 {
		t.Fatalf("report.Counts = %#v, want sessions=1 messages=4", report.Counts)
	}
	if report.Counts["branches"] != 2 {
		t.Errorf("report.Counts[branches] = %d, want 2", report.Counts["branches"])
	}
	if report.Counts["errors"] != 1 {
		t.Errorf("report.Counts[errors] = %d, want 1", report.Counts["errors"])
	}
	storage := newStorage(t, outDir)
	sessions := loadRoleSessions(t, storage, result.BaseEntities.RoleID)
	if len(sessions) != 1 {
		t.Fatalf("角色会话数量 = %d, want 1", len(sessions))
	}
	session := sessions[0]
	if session.Title != "排障复现会话" {
		t.Errorf("会话标题 = %q", session.Title)
	}
	if session.RoleID != result.BaseEntities.RoleID {
		t.Errorf("会话 RoleID = %q, want %q", session.RoleID, result.BaseEntities.RoleID)
	}
	if len(session.Messages) != 4 {
		t.Fatalf("消息数量 = %d, want 4", len(session.Messages))
	}
	assertMessage(t, session.Messages[0], "user", "复现输入", "main", "")
	assertMessage(t, session.Messages[1], "assistant", "复现回复", "main", session.Messages[0].ID)
	if got := reasoningText(session.Messages[1]); got != "可选思考内容" {
		t.Errorf("reasoning 文本 = %q", got)
	}
	assertMessage(t, session.Messages[2], "user", "分支追问", "branch-b", session.Messages[0].ID)
	assertMessage(t, session.Messages[3], "assistant", "失败样本", "branch-b", session.Messages[2].ID)
	if session.Messages[3].Error == nil || session.Messages[3].Error.Message != "上游返回 502" {
		t.Errorf("失败态 ErrorPayload = %#v", session.Messages[3].Error)
	}

	appended := runGenerate(t, registry, engine.GenerateRequest{
		OutDir:     outDir,
		Seed:       testSeed,
		Topics:     []string{"custom-inject"},
		CustomJSON: validSpec,
		Mode:       engine.WriteModeAppend,
	})
	appendedReport := reportByName(t, appended.Reports, "custom-inject")
	if appendedReport.Counts["sessions"] != 1 {
		t.Errorf("append 批次报告 sessions = %d, want 1", appendedReport.Counts["sessions"])
	}
	if got := len(loadRoleSessions(t, storage, result.BaseEntities.RoleID)); got != 2 {
		t.Errorf("append 后角色会话数量 = %d, want 2", got)
	}
}

func TestExplicitRoleIDIsHonored(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Topics: []string{"custom-inject"},
		CustomJSON: `{
  "roleId": "td-base-role",
  "sessions": [
    { "title": "显式角色会话", "messages": [ { "type": "user", "content": "你好" } ] }
  ]
}`,
	})
	storage := newStorage(t, outDir)
	sessions := loadRoleSessions(t, storage, result.BaseEntities.RoleID)
	if len(sessions) != 1 || sessions[0].RoleID != "td-base-role" {
		t.Fatalf("显式角色会话 = %#v", sessions)
	}
}

func TestRejectsInvalidSpecs(t *testing.T) {
	cases := []struct {
		name       string
		customJSON string
		want       string
	}{
		{"缺少规格", "", "custom-file"},
		{"非法 JSON", "{not json", "合法 JSON"},
		{"空会话列表", `{"sessions": []}`, "sessions 不能为空"},
		{"缺少消息类型", `{"sessions": [{"title": "t", "messages": [{"content": "x"}]}]}`, "缺少 type"},
		{"不支持的消息类型", `{"sessions": [{"title": "t", "messages": [{"type": "system", "content": "x"}]}]}`, "不受支持"},
		{"父下标越界", `{"sessions": [{"title": "t", "messages": [{"type": "user", "content": "x", "parentIndex": 3}]}]}`, "越界"},
		{"父下标指向自身", `{"sessions": [{"title": "t", "messages": [{"type": "user", "content": "x", "parentIndex": 0}]}]}`, "更早"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			registry := newTestRegistry()
			outDir := filepath.Join(t.TempDir(), "data")
			_, err := engine.GenerateWithRegistry(context.Background(), registry, engine.GenerateRequest{
				OutDir:     outDir,
				RepoRoot:   testRepoRoot(t),
				Seed:       testSeed,
				Scale:      1,
				Topics:     []string{"custom-inject"},
				CustomJSON: testCase.customJSON,
			})
			if err == nil {
				t.Fatalf("规格 %q 期望生成失败", testCase.name)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %v, want 包含 %q", err, testCase.want)
			}
		})
	}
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

func assertMessage(t *testing.T, message types.Message, messageType string, content string, branchID string, parentID string) {
	t.Helper()
	if message.Type != messageType {
		t.Errorf("消息 %s 类型 = %q, want %q", message.ID, message.Type, messageType)
	}
	if message.Content != content {
		t.Errorf("消息 %s 内容 = %q, want %q", message.ID, message.Content, content)
	}
	if message.BranchID != branchID {
		t.Errorf("消息 %s 分支 = %q, want %q", message.ID, message.BranchID, branchID)
	}
	if message.ParentMessageID != parentID {
		t.Errorf("消息 %s 父消息 = %q, want %q", message.ID, message.ParentMessageID, parentID)
	}
}

func reasoningText(message types.Message) string {
	for _, part := range message.Parts {
		if part.Type == "reasoning" {
			return part.Text
		}
	}
	return ""
}
