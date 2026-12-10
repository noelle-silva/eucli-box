package prompts_test

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

func TestAppendKeepsPriorBatchKnowledge(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	first := runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: testSeed, Preset: "prompt-suite"})
	if first.BatchPrefix != "b001" {
		t.Fatalf("首批前缀 = %q", first.BatchPrefix)
	}
	ctx := context.Background()
	storage := newStorage(t, outDir)
	beforeLibrary, err := storage.LoadPromptLibrary(ctx, types.PromptScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadPromptLibrary(before) error = %v", err)
	}
	beforePrompt := findPrompt(t, beforeLibrary, "td-b001-role-prompt-guideline")
	beforeFolders, err := storage.LoadPromptFolders(ctx, types.PromptScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadPromptFolders(before) error = %v", err)
	}
	beforeFolder := findFolder(t, beforeFolders, "td-b001-role-folder-standards")

	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Preset: "prompt-suite",
		Mode:   engine.WriteModeAppend,
	})
	if second.BatchIndex != 2 || second.BatchPrefix != "b002" {
		t.Fatalf("追加批次 = %d/%s, want 2/b002", second.BatchIndex, second.BatchPrefix)
	}

	roleLibrary, err := storage.LoadPromptLibrary(ctx, types.PromptScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadPromptLibrary(role) error = %v", err)
	}
	assertCount(t, "角色作用域提示词", len(roleLibrary.Prompts), 6)
	roleFolders, err := storage.LoadPromptFolders(ctx, types.PromptScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadPromptFolders(role) error = %v", err)
	}
	assertCount(t, "角色作用域收藏夹", len(roleFolders.Folders), 4)
	assertCount(t, "角色作用域根收藏夹", len(roleFolders.RootFolderIDs), 2)
	if !reflect.DeepEqual(findPrompt(t, roleLibrary, "td-b001-role-prompt-guideline"), beforePrompt) {
		t.Fatal("append 覆盖了首批提示词内容")
	}
	if !reflect.DeepEqual(findFolder(t, roleFolders, "td-b001-role-folder-standards"), beforeFolder) {
		t.Fatal("append 覆盖了首批收藏夹结构")
	}
	findPrompt(t, roleLibrary, "td-b002-role-prompt-guideline")

	// 工作区作用域按批次各自归属：首批写入 b001 工作区，追加批次写入 b002 工作区。
	for _, workspaceID := range []string{"td-b001-workspace-core", "td-b002-workspace-core"} {
		workspaceLibrary, err := storage.LoadPromptLibrary(ctx, types.PromptScopeWorkspace, workspaceID)
		if err != nil {
			t.Fatalf("LoadPromptLibrary(%s) error = %v", workspaceID, err)
		}
		assertCount(t, workspaceID+" 提示词", len(workspaceLibrary.Prompts), 3)
		workspaceFolders, err := storage.LoadPromptFolders(ctx, types.PromptScopeWorkspace, workspaceID)
		if err != nil {
			t.Fatalf("LoadPromptFolders(%s) error = %v", workspaceID, err)
		}
		assertCount(t, workspaceID+" 收藏夹", len(workspaceFolders.Folders), 2)
	}

	verifyHookPrompts(t, ctx, storage, 4)
	placeholders := newPlaceholders(t, outDir)
	placeholderLibrary, err := placeholders.LoadPlaceholderLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadPlaceholderLibrary() error = %v", err)
	}
	assertCount(t, "占位符", len(placeholderLibrary.Placeholders), 6)
	problems, err := placeholders.Problems(ctx)
	if err != nil {
		t.Fatalf("Problems() error = %v", err)
	}
	if len(problems) != 0 {
		t.Fatalf("append 后占位符库应无问题：%#v", problems)
	}
	tree, err := storage.LoadTaskTree(ctx, types.TaskScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadTaskTree() error = %v", err)
	}
	assertCount(t, "任务树根节点", len(tree.Tasks), 6)
	assertCount(t, "任务树节点", countTaskNodes(tree.Tasks), 16)
	verifyStickers(t, ctx, storage, 2, 4)
	verifyRequestRecords(t, ctx, storage, 4)

	manifest, found, err := engine.ReadManifest(outDir)
	if err != nil || !found {
		t.Fatalf("ReadManifest() = found %v, error %v", found, err)
	}
	assertCount(t, "批次清单记录", len(manifest.Batches), 2)
}

func assertCount(t *testing.T, label string, got int, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s 数量 = %d, want %d", label, got, want)
	}
}

func findPrompt(t *testing.T, library types.PromptLibrary, promptID string) types.Prompt {
	t.Helper()
	for _, prompt := range library.Prompts {
		if prompt.ID == promptID {
			return prompt
		}
	}
	t.Fatalf("提示词库缺少 %s", promptID)
	return types.Prompt{}
}

func findFolder(t *testing.T, library types.PromptFolderLibrary, folderID string) types.PromptFolder {
	t.Helper()
	for _, folder := range library.Folders {
		if folder.ID == folderID {
			return folder
		}
	}
	t.Fatalf("收藏夹库缺少 %s", folderID)
	return types.PromptFolder{}
}

func countTaskNodes(nodes []types.TaskNode) int {
	count := len(nodes)
	for _, node := range nodes {
		count += countTaskNodes(node.Children)
	}
	return count
}

func TestSameSeedProducesIdenticalKnowledge(t *testing.T) {
	registry := newTestRegistry()
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	first := runGenerate(t, registry, engine.GenerateRequest{OutDir: firstDir, Seed: 42, Preset: "prompt-suite"})
	second := runGenerate(t, registry, engine.GenerateRequest{OutDir: secondDir, Seed: 42, Preset: "prompt-suite"})
	if !reflect.DeepEqual(first.Reports, second.Reports) {
		t.Fatal("相同种子的主题报告不一致")
	}

	ctx := context.Background()
	firstStorage := newStorage(t, firstDir)
	secondStorage := newStorage(t, secondDir)
	compareScopeProjections(t, ctx, firstStorage, secondStorage, types.PromptScopeRole, "td-base-role")
	compareScopeProjections(t, ctx, firstStorage, secondStorage, types.PromptScopeWorkspace, "td-b001-workspace-core")

	firstHooks, err := firstStorage.LoadHookPromptLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadHookPromptLibrary(first) error = %v", err)
	}
	secondHooks, err := secondStorage.LoadHookPromptLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadHookPromptLibrary(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstHooks, secondHooks) {
		t.Fatal("相同种子的 Hook 提示词库不一致")
	}

	firstPlaceholders := newPlaceholders(t, firstDir)
	secondPlaceholders := newPlaceholders(t, secondDir)
	firstLibrary, err := firstPlaceholders.LoadPlaceholderLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadPlaceholderLibrary(first) error = %v", err)
	}
	secondLibrary, err := secondPlaceholders.LoadPlaceholderLibrary(ctx)
	if err != nil {
		t.Fatalf("LoadPlaceholderLibrary(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstLibrary, secondLibrary) {
		t.Fatal("相同种子的占位符库不一致")
	}

	firstTree, err := firstStorage.LoadTaskTree(ctx, types.TaskScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadTaskTree(first) error = %v", err)
	}
	secondTree, err := secondStorage.LoadTaskTree(ctx, types.TaskScopeRole, "td-base-role")
	if err != nil {
		t.Fatalf("LoadTaskTree(second) error = %v", err)
	}
	if !reflect.DeepEqual(projectTasks(firstTree.Tasks), projectTasks(secondTree.Tasks)) {
		t.Fatal("相同种子的任务树结构不一致")
	}

	if !reflect.DeepEqual(collectStickerProjections(t, ctx, firstStorage), collectStickerProjections(t, ctx, secondStorage)) {
		t.Fatal("相同种子的贴纸库结构不一致")
	}
	if !reflect.DeepEqual(collectRequestRecords(t, ctx, firstStorage), collectRequestRecords(t, ctx, secondStorage)) {
		t.Fatal("相同种子的请求记录不一致")
	}
}

type promptProjection struct {
	ID          string
	Name        string
	Content     string
	Description string
}

type folderProjection struct {
	ID         string
	Name       string
	FolderIDs  []string
	PromptIDs  []string
	EntryOrder []string
}

type folderTreeProjection struct {
	RootFolderIDs  []string
	RootEntryOrder []string
	Folders        []folderProjection
}

func compareScopeProjections(t *testing.T, ctx context.Context, first datastorage.System, second datastorage.System, scope string, ownerID string) {
	t.Helper()
	firstLibrary, err := first.LoadPromptLibrary(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptLibrary(first %s) error = %v", scope, err)
	}
	secondLibrary, err := second.LoadPromptLibrary(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptLibrary(second %s) error = %v", scope, err)
	}
	if !reflect.DeepEqual(projectPrompts(firstLibrary), projectPrompts(secondLibrary)) {
		t.Fatalf("相同种子的 %s 作用域提示词库不一致", scope)
	}
	firstFolders, err := first.LoadPromptFolders(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptFolders(first %s) error = %v", scope, err)
	}
	secondFolders, err := second.LoadPromptFolders(ctx, scope, ownerID)
	if err != nil {
		t.Fatalf("LoadPromptFolders(second %s) error = %v", scope, err)
	}
	if !reflect.DeepEqual(projectFolderTree(firstFolders), projectFolderTree(secondFolders)) {
		t.Fatalf("相同种子的 %s 作用域收藏夹不一致", scope)
	}
}

func projectPrompts(library types.PromptLibrary) []promptProjection {
	out := make([]promptProjection, 0, len(library.Prompts))
	for _, prompt := range library.Prompts {
		out = append(out, promptProjection{ID: prompt.ID, Name: prompt.Name, Content: prompt.Content, Description: prompt.Description})
	}
	sort.Slice(out, func(left int, right int) bool { return out[left].ID < out[right].ID })
	return out
}

func projectFolderTree(library types.PromptFolderLibrary) folderTreeProjection {
	folders := make([]folderProjection, 0, len(library.Folders))
	for _, folder := range library.Folders {
		folders = append(folders, folderProjection{
			ID:         folder.ID,
			Name:       folder.Name,
			FolderIDs:  folder.FolderIDs,
			PromptIDs:  folder.PromptIDs,
			EntryOrder: folder.EntryOrder,
		})
	}
	sort.Slice(folders, func(left int, right int) bool { return folders[left].ID < folders[right].ID })
	return folderTreeProjection{
		RootFolderIDs:  library.RootFolderIDs,
		RootEntryOrder: library.RootEntryOrder,
		Folders:        folders,
	}
}

type taskProjection struct {
	ID            string
	Name          string
	Description   string
	Content       string
	Status        string
	CopyHighlight bool
	Children      []taskProjection
}

func projectTasks(nodes []types.TaskNode) []taskProjection {
	out := make([]taskProjection, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, taskProjection{
			ID:            node.ID,
			Name:          node.Name,
			Description:   node.Description,
			Content:       node.Content,
			Status:        node.Status,
			CopyHighlight: node.CopyHighlight,
			Children:      projectTasks(node.Children),
		})
	}
	return out
}

type stickerItemProjection struct {
	Name  string
	Image string
}

type stickerCategoryProjection struct {
	Category string
	Items    []stickerItemProjection
}

func collectStickerProjections(t *testing.T, ctx context.Context, storage datastorage.System) []stickerCategoryProjection {
	t.Helper()
	categories, err := storage.ListStickerCategories(ctx)
	if err != nil {
		t.Fatalf("ListStickerCategories() error = %v", err)
	}
	out := make([]stickerCategoryProjection, 0, len(categories))
	for _, summary := range categories {
		category, err := storage.LoadStickerCategory(ctx, summary.Name)
		if err != nil {
			t.Fatalf("LoadStickerCategory(%s) error = %v", summary.Name, err)
		}
		items := make([]stickerItemProjection, 0, len(category.Items))
		for _, item := range category.Items {
			image, err := storage.LoadStickerImage(ctx, item.RelPath)
			if err != nil {
				t.Fatalf("LoadStickerImage(%s) error = %v", item.RelPath, err)
			}
			items = append(items, stickerItemProjection{Name: item.Name, Image: image})
		}
		sort.Slice(items, func(left int, right int) bool { return items[left].Name < items[right].Name })
		out = append(out, stickerCategoryProjection{Category: category.Name, Items: items})
	}
	sort.Slice(out, func(left int, right int) bool { return out[left].Category < out[right].Category })
	return out
}

func collectRequestRecords(t *testing.T, ctx context.Context, storage datastorage.System) []types.RequestRecord {
	t.Helper()
	summaries, err := storage.ListRequestRecords(ctx)
	if err != nil {
		t.Fatalf("ListRequestRecords() error = %v", err)
	}
	records := make([]types.RequestRecord, 0, len(summaries))
	for _, summary := range summaries {
		record, err := storage.LoadRequestRecord(ctx, summary.ID)
		if err != nil {
			t.Fatalf("LoadRequestRecord(%s) error = %v", summary.ID, err)
		}
		records = append(records, record)
	}
	return records
}
