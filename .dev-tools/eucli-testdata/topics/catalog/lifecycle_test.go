package catalog_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

func TestAppendKeepsPriorBatchEntities(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	first := runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: testSeed, Preset: "catalog-suite"})
	if first.BatchPrefix != "b001" {
		t.Fatalf("首批前缀 = %q", first.BatchPrefix)
	}
	second := runGenerate(t, registry, engine.GenerateRequest{
		OutDir: outDir,
		Seed:   testSeed,
		Preset: "catalog-suite",
		Mode:   engine.WriteModeAppend,
	})
	if second.BatchIndex != 2 || second.BatchPrefix != "b002" {
		t.Fatalf("追加批次 = %d/%s, want 2/b002", second.BatchIndex, second.BatchPrefix)
	}
	if !reflect.DeepEqual(first.BaseEntities, second.BaseEntities) {
		t.Fatalf("append 应复用基底实体：first = %#v, second = %#v", first.BaseEntities, second.BaseEntities)
	}

	ctx := context.Background()
	storage := newStorage(t, outDir)
	assertCount(t, "供应商", countProviders(t, ctx, storage), 7)
	assertCount(t, "模型组", countModelGroups(t, ctx, storage), 5)
	assertCount(t, "角色", countRoles(t, ctx, storage), 7)
	assertCount(t, "群组", countChatGroups(t, ctx, storage), 4)
	assertCount(t, "工作区", countWorkspaces(t, ctx, storage), 4)

	favorites, err := storage.LoadSessionFavorites(ctx)
	if err != nil {
		t.Fatalf("LoadSessionFavorites() error = %v", err)
	}
	assertCount(t, "会话收藏夹", len(favorites.Folders), 4)
	desks, err := storage.LoadSessionDesks(ctx)
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	assertCount(t, "桌面分组", len(desks.Items), 4)

	for _, roleID := range []string{"td-b001-role-architect", "td-b002-role-architect"} {
		if _, err := storage.LoadRole(ctx, roleID); err != nil {
			t.Fatalf("批次角色 %s 不可读：%v", roleID, err)
		}
		avatar, err := storage.LoadRoleAvatar(ctx, roleID)
		if err != nil || avatar == "" {
			t.Fatalf("批次角色 %s 头像不可读：%v", roleID, err)
		}
	}
	for _, workspaceID := range []string{"td-b001-workspace-core", "td-b002-workspace-core"} {
		if _, err := storage.LoadWorkspace(ctx, workspaceID); err != nil {
			t.Fatalf("批次工作区 %s 不可读：%v", workspaceID, err)
		}
		if _, err := storage.LoadWorkspaceIcon(ctx, workspaceID); err != nil {
			t.Fatalf("批次工作区 %s 图标不可读：%v", workspaceID, err)
		}
	}
	for _, groupID := range []string{"td-b001-model-group-sequential", "td-b002-model-group-sequential"} {
		if !modelGroupExists(t, ctx, storage, groupID) {
			t.Fatalf("批次模型组 %s 被覆盖或丢失", groupID)
		}
	}
	manifest, found, err := engine.ReadManifest(outDir)
	if err != nil || !found {
		t.Fatalf("ReadManifest() = found %v, error %v", found, err)
	}
	if len(manifest.Batches) != 2 {
		t.Fatalf("批次清单记录数 = %d, want 2", len(manifest.Batches))
	}
}

func assertCount(t *testing.T, label string, got int, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s 数量 = %d, want %d", label, got, want)
	}
}

func countProviders(t *testing.T, ctx context.Context, storage datastorage.System) int {
	t.Helper()
	items, err := storage.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}
	return len(items)
}

func countModelGroups(t *testing.T, ctx context.Context, storage datastorage.System) int {
	t.Helper()
	items, err := storage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	return len(items)
}

func countRoles(t *testing.T, ctx context.Context, storage datastorage.System) int {
	t.Helper()
	items, err := storage.ListRoles(ctx)
	if err != nil {
		t.Fatalf("ListRoles() error = %v", err)
	}
	return len(items)
}

func countChatGroups(t *testing.T, ctx context.Context, storage datastorage.System) int {
	t.Helper()
	items, err := storage.ListChatGroups(ctx)
	if err != nil {
		t.Fatalf("ListChatGroups() error = %v", err)
	}
	return len(items)
}

func countWorkspaces(t *testing.T, ctx context.Context, storage datastorage.System) int {
	t.Helper()
	items, err := storage.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces() error = %v", err)
	}
	return len(items)
}

func modelGroupExists(t *testing.T, ctx context.Context, storage datastorage.System, groupID string) bool {
	t.Helper()
	groups, err := storage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	for _, group := range groups {
		if group.ID == groupID {
			return true
		}
	}
	return false
}

func TestSameSeedProducesIdenticalCatalog(t *testing.T) {
	registry := newTestRegistry()
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	first := runGenerate(t, registry, engine.GenerateRequest{OutDir: firstDir, Seed: 42, Preset: "catalog-suite"})
	second := runGenerate(t, registry, engine.GenerateRequest{OutDir: secondDir, Seed: 42, Preset: "catalog-suite"})
	if !reflect.DeepEqual(first.Reports, second.Reports) {
		t.Fatal("相同种子的主题报告不一致")
	}

	ctx := context.Background()
	firstStorage := newStorage(t, firstDir)
	secondStorage := newStorage(t, secondDir)
	for _, id := range []string{
		"td-b001-provider-openai",
		"td-b001-provider-anthropic-latest",
		"td-b001-provider-anthropic-legacy",
	} {
		left := loadProvider(t, ctx, firstStorage, id)
		right := loadProvider(t, ctx, secondStorage, id)
		if !reflect.DeepEqual(left, right) {
			t.Fatalf("相同种子的供应商 %s 内容不一致", id)
		}
	}
	for _, id := range []string{
		"td-b001-role-architect",
		"td-b001-role-doc-reviewer",
		"td-b001-role-code-reviewer",
	} {
		left := loadRole(t, ctx, firstStorage, id)
		right := loadRole(t, ctx, secondStorage, id)
		if !reflect.DeepEqual(left, right) {
			t.Fatalf("相同种子的角色 %s 内容不一致", id)
		}
	}
	for _, id := range []string{"td-b001-group-round-robin", "td-b001-group-random"} {
		left := loadChatGroup(t, ctx, firstStorage, id)
		right := loadChatGroup(t, ctx, secondStorage, id)
		if !reflect.DeepEqual(left, right) {
			t.Fatalf("相同种子的群组 %s 内容不一致", id)
		}
	}
	firstGroups, err := firstStorage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups(first) error = %v", err)
	}
	secondGroups, err := secondStorage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstGroups, secondGroups) {
		t.Fatal("相同种子的模型组内容不一致")
	}
	firstFavorites, err := firstStorage.LoadSessionFavorites(ctx)
	if err != nil {
		t.Fatalf("LoadSessionFavorites(first) error = %v", err)
	}
	secondFavorites, err := secondStorage.LoadSessionFavorites(ctx)
	if err != nil {
		t.Fatalf("LoadSessionFavorites(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstFavorites, secondFavorites) {
		t.Fatal("相同种子的会话收藏夹不一致")
	}
	firstDesks, err := firstStorage.LoadSessionDesks(ctx)
	if err != nil {
		t.Fatalf("LoadSessionDesks(first) error = %v", err)
	}
	secondDesks, err := secondStorage.LoadSessionDesks(ctx)
	if err != nil {
		t.Fatalf("LoadSessionDesks(second) error = %v", err)
	}
	if !reflect.DeepEqual(firstDesks, secondDesks) {
		t.Fatal("相同种子的会话桌面不一致")
	}
	for _, id := range []string{"td-b001-workspace-core", "td-b001-workspace-lab"} {
		left := loadWorkspaceProjection(t, ctx, firstStorage, id)
		right := loadWorkspaceProjection(t, ctx, secondStorage, id)
		if !reflect.DeepEqual(left, right) {
			t.Fatalf("相同种子的工作区 %s 核心结构不一致", id)
		}
		leftIcon := loadWorkspaceIcon(t, ctx, firstStorage, id)
		rightIcon := loadWorkspaceIcon(t, ctx, secondStorage, id)
		if !reflect.DeepEqual(leftIcon, rightIcon) {
			t.Fatalf("相同种子的工作区 %s 图标不一致", id)
		}
	}
}

func loadProvider(t *testing.T, ctx context.Context, storage datastorage.System, id string) types.Provider {
	t.Helper()
	entity, err := storage.LoadProvider(ctx, id)
	if err != nil {
		t.Fatalf("LoadProvider(%s) error = %v", id, err)
	}
	return entity
}

func loadRole(t *testing.T, ctx context.Context, storage datastorage.System, id string) types.Role {
	t.Helper()
	entity, err := storage.LoadRole(ctx, id)
	if err != nil {
		t.Fatalf("LoadRole(%s) error = %v", id, err)
	}
	return entity
}

func loadChatGroup(t *testing.T, ctx context.Context, storage datastorage.System, id string) types.ChatGroup {
	t.Helper()
	entity, err := storage.LoadChatGroup(ctx, id)
	if err != nil {
		t.Fatalf("LoadChatGroup(%s) error = %v", id, err)
	}
	return entity
}

type workspaceProjection struct {
	ID                string
	Name              string
	Description       string
	Prompt            string
	RegisteredRoleIDs []string
	DirectoryAliases  []string
}

func loadWorkspaceProjection(t *testing.T, ctx context.Context, storage datastorage.System, id string) workspaceProjection {
	t.Helper()
	workspace, err := storage.LoadWorkspace(ctx, id)
	if err != nil {
		t.Fatalf("LoadWorkspace(%s) error = %v", id, err)
	}
	aliases := make([]string, 0, len(workspace.Directories))
	for _, directory := range workspace.Directories {
		aliases = append(aliases, directory.Alias+"|"+directory.Description)
	}
	return workspaceProjection{
		ID:                workspace.ID,
		Name:              workspace.Name,
		Description:       workspace.Description,
		Prompt:            workspace.Prompt,
		RegisteredRoleIDs: workspace.RegisteredRoleIDs,
		DirectoryAliases:  aliases,
	}
}

func loadWorkspaceIcon(t *testing.T, ctx context.Context, storage datastorage.System, id string) types.WorkspaceIconContent {
	t.Helper()
	icon, err := storage.LoadWorkspaceIcon(ctx, id)
	if err != nil {
		t.Fatalf("LoadWorkspaceIcon(%s) error = %v", id, err)
	}
	return icon
}
