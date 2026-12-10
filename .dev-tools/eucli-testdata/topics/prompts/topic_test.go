package prompts_test

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/catalog"
	"devtools/eucli-testdata/topics/prompts"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
	placeholdersystem "eucli-box/src/placeholder-system"
)

const testSeed = int64(20261211)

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
	registry.RegisterTopic(catalog.New())
	registry.RegisterTopic(prompts.New())
	registry.RegisterPreset(engine.Preset{
		Name:        "prompt-suite",
		Description: "必备基底 + 实体骨架 + 提示词生态",
		Topics:      []string{"catalog", "prompts-and-knowledge"},
	})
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

func newPlaceholders(t *testing.T, outDir string) placeholdersystem.System {
	t.Helper()
	system, err := placeholdersystem.NewSystem(placeholdersystem.Config{RootDir: outDir})
	if err != nil {
		t.Fatalf("placeholdersystem.NewSystem() error = %v", err)
	}
	return system
}

func findReport(t *testing.T, reports []engine.TopicReport, topic string) engine.TopicReport {
	t.Helper()
	for _, report := range reports {
		if report.Topic == topic {
			return report
		}
	}
	t.Fatalf("缺少主题 %s 的生成报告", topic)
	return engine.TopicReport{}
}

func TestFreshGenerateWritesReadableKnowledge(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: testSeed, Preset: "prompt-suite"})

	if got, want := result.Topics, []string{"base", "catalog", "prompts-and-knowledge"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topics = %v, want %v", got, want)
	}
	ctx := context.Background()
	storage := newStorage(t, outDir)
	placeholders := newPlaceholders(t, outDir)

	verifyScopeLibrary(t, ctx, storage, types.PromptScopeRole, "td-base-role",
		"td-b001-role-folder-standards", "td-b001-role-folder-reviews", "td-b001-role-prompt-")
	verifyScopeLibrary(t, ctx, storage, types.PromptScopeWorkspace, "td-b001-workspace-core",
		"td-b001-workspace-folder-playbooks", "td-b001-workspace-folder-snippets", "td-b001-workspace-prompt-")
	verifyHookPrompts(t, ctx, storage, 2)
	verifyPlaceholders(t, ctx, placeholders)
	verifyTaskTree(t, ctx, storage)
	verifyStickers(t, ctx, storage, 1, 2)
	verifyRequestRecords(t, ctx, storage, 2)

	report := findReport(t, result.Reports, "prompts-and-knowledge")
	wantCounts := map[string]int{
		"prompts":           6,
		"promptFolders":     4,
		"hookPromptPresets": 2,
		"placeholders":      3,
		"taskNodes":         8,
		"stickerCategories": 1,
		"stickers":          2,
		"requestRecords":    2,
	}
	if !reflect.DeepEqual(report.Counts, wantCounts) {
		t.Fatalf("prompts counts = %v, want %v", report.Counts, wantCounts)
	}
}

func verifyScopeLibrary(t *testing.T, ctx context.Context, storage datastorage.System, scope string, ownerID string, rootFolderID string, childFolderID string, promptPrefix string) {
	t.Helper()
	library, err := storage.LoadPromptLibrary(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptLibrary(%s) error = %v", scope, err)
	}
	if len(library.Prompts) != 3 {
		t.Fatalf("%s 作用域提示词数量 = %d, want 3", scope, len(library.Prompts))
	}
	for _, prompt := range library.Prompts {
		if !strings.HasPrefix(prompt.ID, promptPrefix) || strings.TrimSpace(prompt.Name) == "" || strings.TrimSpace(prompt.Content) == "" {
			t.Fatalf("%s 作用域提示词 = %#v", scope, prompt)
		}
	}
	folders, err := storage.LoadPromptFolders(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptFolders(%s) error = %v", scope, err)
	}
	if len(folders.Folders) != 2 {
		t.Fatalf("%s 作用域收藏夹数量 = %d, want 2", scope, len(folders.Folders))
	}
	if got, want := folders.RootFolderIDs, []string{rootFolderID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%s 作用域根收藏夹 = %v, want %v", scope, got, want)
	}
	if len(folders.RootEntryOrder) != 1 || folders.RootEntryOrder[0] != "folder:"+rootFolderID {
		t.Fatalf("%s 作用域根级顺序 = %v", scope, folders.RootEntryOrder)
	}
	byID := make(map[string]types.PromptFolder, len(folders.Folders))
	for _, folder := range folders.Folders {
		byID[folder.ID] = folder
	}
	root, ok := byID[rootFolderID]
	if !ok {
		t.Fatalf("%s 作用域缺少根收藏夹 %s", scope, rootFolderID)
	}
	if got, want := root.FolderIDs, []string{childFolderID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%s 作用域根收藏夹子级 = %v, want %v", scope, got, want)
	}
	child, ok := byID[childFolderID]
	if !ok {
		t.Fatalf("%s 作用域缺少子收藏夹 %s", scope, childFolderID)
	}
	if len(root.PromptIDs) != 1 || len(child.PromptIDs) != 2 {
		t.Fatalf("%s 作用域收藏夹条目分布 = %v / %v", scope, root.PromptIDs, child.PromptIDs)
	}
	known := make(map[string]struct{}, len(library.Prompts))
	for _, prompt := range library.Prompts {
		known[prompt.ID] = struct{}{}
	}
	for _, promptID := range append(append([]string{}, root.PromptIDs...), child.PromptIDs...) {
		if _, ok := known[promptID]; !ok {
			t.Fatalf("%s 作用域收藏夹索引了不存在的提示词 %s", scope, promptID)
		}
	}
}

func verifyHookPrompts(t *testing.T, ctx context.Context, storage datastorage.System, want int) {
	t.Helper()
	library, err := storage.LoadHookPromptLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadHookPromptLibrary() error = %v", err)
	}
	if len(library.Presets) != want {
		t.Fatalf("Hook 预设数量 = %d, want %d", len(library.Presets), want)
	}
	for _, preset := range library.Presets {
		if strings.TrimSpace(preset.Name) == "" || len(preset.Messages) == 0 {
			t.Fatalf("Hook 预设 = %#v", preset)
		}
		for _, message := range preset.Messages {
			if !types.IsHookPromptPosition(message.Position) || strings.TrimSpace(message.Content) == "" {
				t.Fatalf("Hook 预设 %s 消息 = %#v", preset.ID, message)
			}
		}
	}
}

func verifyPlaceholders(t *testing.T, ctx context.Context, placeholders placeholdersystem.System) {
	t.Helper()
	library, err := placeholders.LoadPlaceholderLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadPlaceholderLibrary() error = %v", err)
	}
	if len(library.Placeholders) != 3 {
		t.Fatalf("占位符数量 = %d, want 3", len(library.Placeholders))
	}
	problems, err := placeholders.Problems(ctx)
	if err != nil {
		t.Fatalf("Problems() error = %v", err)
	}
	if len(problems) != 0 {
		t.Fatalf("占位符库应无问题，实际 = %#v", problems)
	}
	resolved, err := placeholders.ResolveText(ctx, "{{td-b001-placeholder-build-command}}")
	if err != nil {
		t.Fatalf("ResolveText() error = %v", err)
	}
	if strings.Contains(resolved.Text, "{{") || !strings.Contains(resolved.Text, "eucli-box 测试工坊") {
		t.Fatalf("占位符解析结果 = %q", resolved.Text)
	}
}

func verifyTaskTree(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	tree, err := storage.LoadTaskTree(ctx, types.TaskScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadTaskTree() error = %v", err)
	}
	if len(tree.Tasks) != 3 {
		t.Fatalf("任务树根节点数量 = %d, want 3", len(tree.Tasks))
	}
	statuses := make(map[string]struct{})
	highlights := 0
	var walk func(nodes []types.TaskNode, depth int) int
	maxDepth := 0
	walk = func(nodes []types.TaskNode, depth int) int {
		for _, node := range nodes {
			statuses[node.Status] = struct{}{}
			if node.CopyHighlight {
				highlights++
			}
			if depth > maxDepth {
				maxDepth = depth
			}
			walk(node.Children, depth+1)
		}
		return maxDepth
	}
	walk(tree.Tasks, 1)
	for _, status := range []string{types.TaskStatusTodo, types.TaskStatusDoing, types.TaskStatusDone, types.TaskStatusArchived} {
		if _, ok := statuses[status]; !ok {
			t.Fatalf("任务树缺少状态 %s：%#v", status, statuses)
		}
	}
	if highlights == 0 {
		t.Fatal("任务树缺少 CopyHighlight 标记")
	}
	design := findTaskNode(t, tree.Tasks, "td-b001-task-design")
	catalogNode := findTaskNode(t, design.Children, "td-b001-task-design-catalog")
	findTaskNode(t, catalogNode.Children, "td-b001-task-design-readback")
}

func findTaskNode(t *testing.T, nodes []types.TaskNode, id string) types.TaskNode {
	t.Helper()
	for _, node := range nodes {
		if node.ID == id {
			return node
		}
		if found, ok := tryFindTaskNode(node.Children, id); ok {
			return found
		}
	}
	t.Fatalf("任务树缺少节点 %s", id)
	return types.TaskNode{}
}

func tryFindTaskNode(nodes []types.TaskNode, id string) (types.TaskNode, bool) {
	for _, node := range nodes {
		if node.ID == id {
			return node, true
		}
		if found, ok := tryFindTaskNode(node.Children, id); ok {
			return found, true
		}
	}
	return types.TaskNode{}, false
}

func verifyStickers(t *testing.T, ctx context.Context, storage datastorage.System, wantCategories int, wantItems int) {
	t.Helper()
	categories, err := storage.ListStickerCategories(ctx)
	if err != nil {
		t.Fatalf("ListStickerCategories() error = %v", err)
	}
	if len(categories) != wantCategories {
		t.Fatalf("贴纸分类数量 = %d, want %d", len(categories), wantCategories)
	}
	library, err := storage.LoadStickerLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadStickerLibrary() error = %v", err)
	}
	total := 0
	for _, items := range library.Map {
		for _, item := range items {
			total++
			image, err := storage.LoadStickerImage(ctx, item.RelPath)
			if err != nil {
				t.Fatalf("LoadStickerImage(%s) error = %v", item.RelPath, err)
			}
			if !strings.HasPrefix(image, "data:image/png;base64,") {
				t.Fatalf("贴纸 %s 图片不是 PNG data URL", item.Name)
			}
		}
	}
	if total != wantItems {
		t.Fatalf("贴纸数量 = %d, want %d", total, wantItems)
	}
}

func verifyRequestRecords(t *testing.T, ctx context.Context, storage datastorage.System, want int) {
	t.Helper()
	summaries, err := storage.ListRequestRecords(ctx)
	if err != nil {
		t.Fatalf("ListRequestRecords() error = %v", err)
	}
	if len(summaries) != want {
		t.Fatalf("请求记录数量 = %d, want %d", len(summaries), want)
	}
	for _, summary := range summaries {
		record, err := storage.LoadRequestRecord(ctx, summary.ID)
		if err != nil {
			t.Fatalf("LoadRequestRecord(%s) error = %v", summary.ID, err)
		}
		if record.DurationMs <= 0 {
			t.Fatalf("请求记录 %s 缺少时延指标", record.ID)
		}
		if !strings.Contains(record.ResponseBody, "usage") {
			t.Fatalf("请求记录 %s 响应体缺少用量指标：%s", record.ID, record.ResponseBody)
		}
	}
}

func TestRoleScopeOnlyWhenNoWorkspace(t *testing.T) {
	registry := engine.NewRegistry()
	registry.RegisterTopic(base.New())
	registry.RegisterTopic(prompts.New())
	registry.RegisterPreset(engine.Preset{
		Name:        "prompt-role-only",
		Description: "仅基底与提示词生态，无工作区",
		Topics:      []string{"prompts-and-knowledge"},
	})
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: testSeed, Preset: "prompt-role-only"})
	ctx := context.Background()
	storage := newStorage(t, outDir)
	workspaces, err := storage.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces() error = %v", err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("本用例不应存在工作区：%#v", workspaces)
	}
	library, err := storage.LoadPromptLibrary(ctx, types.PromptScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadPromptLibrary(role) error = %v", err)
	}
	if len(library.Prompts) != 3 {
		t.Fatalf("角色作用域提示词数量 = %d, want 3", len(library.Prompts))
	}
	report := findReport(t, result.Reports, "prompts-and-knowledge")
	notes := strings.Join(report.Notes, "；")
	if !strings.Contains(notes, "工作区") {
		t.Fatalf("报告 Notes 应注明工作区作用域缺失：%v", report.Notes)
	}
	if report.Counts["prompts"] != 3 || report.Counts["promptFolders"] != 2 {
		t.Fatalf("角色作用域计数 = %v", report.Counts)
	}
}
