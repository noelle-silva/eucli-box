package richrender_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/richrender"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

const testSeed int64 = 20261211

var curatedSessionTitles = []string{
	"复杂 Markdown 与排版全集",
	"数学公式与图表全集",
	"思考过程、原生工具链与多模态附件",
	"多分支消息树样本",
}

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
	registry.RegisterTopic(richrender.New())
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

func sessionByTitle(t *testing.T, sessions []types.Session, fragment string) types.Session {
	t.Helper()
	for _, session := range sessions {
		if strings.Contains(session.Title, fragment) {
			return session
		}
	}
	t.Fatalf("未找到标题包含 %q 的会话", fragment)
	return types.Session{}
}

func TestFreshGenerateWritesCuratedRenderSessions(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Topics: []string{"rich-render"},
	})
	report := reportByName(t, result.Reports, "rich-render")
	if report.Counts["sessions"] != len(curatedSessionTitles) {
		t.Fatalf("report.Counts[sessions] = %d, want %d", report.Counts["sessions"], len(curatedSessionTitles))
	}
	storage := newStorage(t, outDir)
	sessions := loadRoleSessions(t, storage, result.BaseEntities.RoleID)
	if len(sessions) != len(curatedSessionTitles) {
		t.Fatalf("角色会话数量 = %d, want %d", len(sessions), len(curatedSessionTitles))
	}
	for _, session := range sessions {
		if !strings.HasPrefix(session.Title, result.BatchPrefix+" ") {
			t.Errorf("会话标题 %q 缺少批次前缀 %q", session.Title, result.BatchPrefix)
		}
	}
	for _, fragment := range curatedSessionTitles {
		sessionByTitle(t, sessions, fragment)
	}

	verifyMarkdownSession(t, sessionByTitle(t, sessions, "复杂 Markdown 与排版全集"))
	verifyDiagramSession(t, sessionByTitle(t, sessions, "数学公式与图表全集"))
	verifyTraceSession(t, storage, sessionByTitle(t, sessions, "思考过程、原生工具链与多模态附件"))
	verifyBranchSession(t, sessionByTitle(t, sessions, "多分支消息树样本"))

	totalMessages := 0
	totalBranches := 0
	totalAttachments := 0
	for _, session := range sessions {
		totalMessages += len(session.Messages)
		totalAttachments += countAttachments(session.Messages)
		for _, message := range session.Messages {
			if message.BranchID != "" && message.BranchID != "main" {
				totalBranches++
			}
		}
	}
	if report.Counts["messages"] != totalMessages {
		t.Errorf("report.Counts[messages] = %d, want %d", report.Counts["messages"], totalMessages)
	}
	if report.Counts["branches"] != totalBranches {
		t.Errorf("report.Counts[branches] = %d, want %d", report.Counts["branches"], totalBranches)
	}
	if report.Counts["attachments"] != totalAttachments {
		t.Errorf("report.Counts[attachments] = %d, want %d", report.Counts["attachments"], totalAttachments)
	}
	if totalAttachments != 1 {
		t.Errorf("图片附件数量 = %d, want 1", totalAttachments)
	}
}

func TestAppendKeepsCuratedSessionsDistinct(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	first := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Topics: []string{"rich-render"},
	})
	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Topics: []string{"rich-render"},
		Mode:   engine.WriteModeAppend,
	})
	if second.BatchPrefix != "b002" {
		t.Fatalf("append 批次前缀 = %q, want b002", second.BatchPrefix)
	}
	storage := newStorage(t, outDir)
	sessions := loadRoleSessions(t, storage, second.BaseEntities.RoleID)
	if len(sessions) != 2*len(curatedSessionTitles) {
		t.Fatalf("append 后角色会话数量 = %d, want %d", len(sessions), 2*len(curatedSessionTitles))
	}
	seen := map[string]struct{}{}
	firstCount := 0
	secondCount := 0
	for _, session := range sessions {
		if _, exists := seen[session.Title]; exists {
			t.Fatalf("append 后标题重名：%q", session.Title)
		}
		seen[session.Title] = struct{}{}
		switch {
		case strings.HasPrefix(session.Title, first.BatchPrefix+" "):
			firstCount++
		case strings.HasPrefix(session.Title, second.BatchPrefix+" "):
			secondCount++
		default:
			t.Errorf("会话标题 %q 不属于任何批次", session.Title)
		}
	}
	if firstCount != len(curatedSessionTitles) || secondCount != len(curatedSessionTitles) {
		t.Fatalf("批次分布 = %d/%d, want %d/%d", firstCount, secondCount, len(curatedSessionTitles), len(curatedSessionTitles))
	}
	report := reportByName(t, second.Reports, "rich-render")
	if report.Counts["sessions"] != len(curatedSessionTitles) {
		t.Errorf("append 批次报告 sessions = %d, want %d", report.Counts["sessions"], len(curatedSessionTitles))
	}
}

func assistantContent(session types.Session) string {
	blocks := make([]string, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.Type == "assistant" {
			blocks = append(blocks, message.Content)
		}
	}
	return strings.Join(blocks, "\n\n")
}

func verifyMarkdownSession(t *testing.T, session types.Session) {
	t.Helper()
	content := assistantContent(session)
	needles := []string{
		"- 顶层条目 A",
		"    - 第三层条目 A.1.a",
		"- [x] 已完成的回归用例",
		"> > > 三级引用",
		"| :--- | :---: | ---: | :--- |",
		"```go",
		"```typescript",
		"```rust",
		"```json",
		"```bash",
		"```diff",
		"````markdown",
		`<script>alert("xss")</script>`,
		"https://example.com/docs?q=markdown&lang=zh",
	}
	for _, needle := range needles {
		if !strings.Contains(content, needle) {
			t.Errorf("Markdown 会话缺少片段 %q", needle)
		}
	}
	if !hasLongLine(content, 240) {
		t.Error("Markdown 会话缺少超过 240 字符的超长单行")
	}
}

func verifyDiagramSession(t *testing.T, session types.Session) {
	t.Helper()
	content := assistantContent(session)
	needles := []string{
		"$E=mc^2$",
		`\begin{bmatrix}`,
		"flowchart TD",
		"sequenceDiagram",
		"stateDiagram-v2",
		"classDiagram",
		"erDiagram",
		"A[ --> ???",
		"故意写坏",
		"B -- 否（含非法字符） --> D[返回错误（中文括号标签）]",
	}
	for _, needle := range needles {
		if !strings.Contains(content, needle) {
			t.Errorf("图表会话缺少片段 %q", needle)
		}
	}
	if got := strings.Count(content, "```mermaid"); got != 6 {
		t.Errorf("Mermaid 代码块数量 = %d, want 6", got)
	}
}

func verifyTraceSession(t *testing.T, storage datastorage.System, session types.Session) {
	t.Helper()
	var (
		reasoningSeen  bool
		toolSeen       bool
		asyncSeen      bool
		metricsSeen    bool
		boundarySeen   bool
		summarySeen    bool
		failureSeen    bool
		attachmentSeen bool
	)
	for _, message := range session.Messages {
		if part := reasoningPart(message); part != nil {
			reasoningSeen = true
			if strings.TrimSpace(part.Text) == "" {
				t.Error("reasoning 部件的文本为空")
			}
		}
		if part := toolPart(message); part != nil {
			toolSeen = true
			verifyToolPart(t, part)
		}
		if message.Type == types.MessageTypeAsyncToolResult {
			asyncSeen = true
			if message.AsyncToolTaskID == "" || message.ToolName == "" {
				t.Errorf("异步工具回灌消息缺少任务或工具标识：%#v", message)
			}
		}
		if message.CacheRate != nil && message.ContextTokens != nil && message.FirstTokenMs > 0 && message.ModelDurationMs > 0 && message.RequestModel != nil {
			metricsSeen = true
			verifyMetrics(t, message)
		}
		if message.Control != nil {
			switch message.Control.Kind {
			case types.MessageControlKindCompressionBoundary:
				boundarySeen = true
			case types.MessageControlKindCompressionSummary:
				summarySeen = true
			}
			if message.Control.CompressedUntilMessageID == "" {
				t.Errorf("压缩控制消息缺少 CompressedUntilMessageID：%#v", message.Control)
			}
		}
		if message.Error != nil {
			failureSeen = true
			if strings.TrimSpace(message.Error.Message) == "" {
				t.Error("失败态消息的 ErrorPayload 缺少 message")
			}
		}
		if len(message.Attachments) > 0 {
			attachmentSeen = true
			verifyAttachment(t, storage, message.Attachments)
		}
	}
	for name, seen := range map[string]bool{
		"reasoning":       reasoningSeen,
		"tool":            toolSeen,
		"async":           asyncSeen,
		"metrics":         metricsSeen,
		"compression":     boundarySeen && summarySeen,
		"failure":         failureSeen,
		"imageAttachment": attachmentSeen,
	} {
		if !seen {
			t.Errorf("思考/工具/多模态会话缺少 %s 样本", name)
		}
	}
}

func verifyToolPart(t *testing.T, part *types.MessagePart) {
	t.Helper()
	if part.CallID == "" || part.ToolName == "" {
		t.Errorf("工具部件缺少 CallID 或 ToolName：%#v", part)
	}
	if part.Input == nil {
		t.Error("工具部件缺少 Input")
	}
	if part.Result == nil || part.Result.Status != types.ToolStatusSuccess {
		t.Errorf("工具部件缺少成功结果：%#v", part.Result)
	}
	if part.DurationMs <= 0 {
		t.Errorf("工具部件 DurationMs = %d, want > 0", part.DurationMs)
	}
	if !part.IsToolResultHidden() {
		t.Error("工具部件未标记 hideResult")
	}
}

func verifyMetrics(t *testing.T, message types.Message) {
	t.Helper()
	if *message.CacheRate <= 0 {
		t.Errorf("CacheRate = %v, want > 0", *message.CacheRate)
	}
	if *message.ContextTokens <= 0 {
		t.Errorf("ContextTokens = %d, want > 0", *message.ContextTokens)
	}
	if message.RequestModel.ModelID == "" || message.RequestModel.ProviderID == "" {
		t.Errorf("RequestModel = %#v", message.RequestModel)
	}
	if message.RequestModel.ProviderName == "" {
		t.Error("RequestModel.ProviderName 为空")
	}
}

func verifyAttachment(t *testing.T, storage datastorage.System, attachments []types.MessageAttachment) {
	t.Helper()
	attachment := attachments[0]
	if attachment.Kind != "image" || attachment.Mime != "image/png" || attachment.Path == "" {
		t.Errorf("附件字段不完整：%#v", attachment)
	}
	dataURL, err := storage.LoadSessionAttachmentImage(context.Background(), attachment.Path)
	if err != nil {
		t.Fatalf("LoadSessionAttachmentImage() error = %v", err)
	}
	if !strings.HasPrefix(dataURL, "data:image/png;base64,") {
		t.Errorf("附件 data URL = %q", dataURL)
	}
}

func verifyBranchSession(t *testing.T, session types.Session) {
	t.Helper()
	if got := session.Metadata["activeBranchId"]; got != "main" {
		t.Errorf("activeBranchId = %q, want main", got)
	}
	byID := map[string]types.Message{}
	for _, message := range session.Messages {
		byID[message.ID] = message
	}
	branchMessages := 0
	siblingBranches := map[string]map[string]struct{}{}
	secondLevelFork := false
	for _, message := range session.Messages {
		if message.ParentMessageID != "" {
			if _, ok := byID[message.ParentMessageID]; !ok {
				t.Errorf("消息 %s 的父消息 %s 不存在", message.ID, message.ParentMessageID)
			}
		}
		if message.BranchID != "" && message.BranchID != "main" {
			branchMessages++
			if hasNonMainChild(session.Messages, message.ID) {
				secondLevelFork = true
			}
		}
		if message.ParentMessageID == "" {
			continue
		}
		if siblingBranches[message.ParentMessageID] == nil {
			siblingBranches[message.ParentMessageID] = map[string]struct{}{}
		}
		siblingBranches[message.ParentMessageID][message.BranchID] = struct{}{}
	}
	if branchMessages != 5 {
		t.Errorf("分支消息数量 = %d, want 5", branchMessages)
	}
	multipleBranches := false
	for _, branches := range siblingBranches {
		if len(branches) >= 2 {
			multipleBranches = true
			break
		}
	}
	if !multipleBranches {
		t.Error("未找到同一父消息下的兄弟分支")
	}
	if !secondLevelFork {
		t.Error("未找到二级再分叉")
	}
}

func hasNonMainChild(messages []types.Message, parentID string) bool {
	for _, message := range messages {
		if message.ParentMessageID == parentID && message.BranchID != "" && message.BranchID != "main" {
			return true
		}
	}
	return false
}

func reasoningPart(message types.Message) *types.MessagePart {
	for index := range message.Parts {
		if message.Parts[index].Type == "reasoning" {
			return &message.Parts[index]
		}
	}
	return nil
}

func toolPart(message types.Message) *types.MessagePart {
	for index := range message.Parts {
		if message.Parts[index].Type == "tool" {
			return &message.Parts[index]
		}
	}
	return nil
}

func countAttachments(messages []types.Message) int {
	count := 0
	for _, message := range messages {
		count += len(message.Attachments)
	}
	return count
}

func hasLongLine(content string, threshold int) bool {
	for _, line := range strings.Split(content, "\n") {
		if len([]rune(line)) >= threshold {
			return true
		}
	}
	return false
}
