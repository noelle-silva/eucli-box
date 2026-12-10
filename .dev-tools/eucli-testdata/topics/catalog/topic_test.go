package catalog_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/catalog"
	"eucli-box/pkg/types"
	"eucli-box/pkg/workspacehealth"
	datastorage "eucli-box/src/data-storage-system"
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
	registry.RegisterPreset(engine.Preset{
		Name:        "catalog-suite",
		Description: "必备基底 + 实体骨架",
		Topics:      []string{"catalog"},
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

func TestFreshGenerateWritesReadableCatalog(t *testing.T) {
	registry := newTestRegistry()
	outDir := filepath.Join(t.TempDir(), "data")
	result := runGenerate(t, registry, engine.GenerateRequest{OutDir: outDir, Seed: testSeed, Preset: "catalog-suite"})

	if !result.OK {
		t.Fatal("result.OK = false")
	}
	if result.BatchIndex != 1 || result.BatchPrefix != "b001" {
		t.Fatalf("batch = %d/%s, want 1/b001", result.BatchIndex, result.BatchPrefix)
	}
	if got, want := result.Topics, []string{"base", "catalog"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topics = %v, want %v", got, want)
	}

	ctx := context.Background()
	storage := newStorage(t, outDir)
	verifyProviders(t, ctx, storage)
	verifyModelGroups(t, ctx, storage)
	verifyRoles(t, ctx, storage)
	verifyGroups(t, ctx, storage)
	verifyWorkspaces(t, ctx, storage)
	verifyDesktopOrganization(t, ctx, storage)

	report := findReport(t, result.Reports, "catalog")
	wantCounts := map[string]int{
		"providers":       3,
		"modelGroups":     2,
		"roles":           3,
		"roleAvatars":     2,
		"groups":          2,
		"groupAvatars":    1,
		"workspaces":      2,
		"workspaceIcons":  2,
		"favoriteFolders": 2,
		"deskGroups":      2,
	}
	if !reflect.DeepEqual(report.Counts, wantCounts) {
		t.Fatalf("catalog counts = %v, want %v", report.Counts, wantCounts)
	}
}

func verifyProviders(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	providers, err := storage.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}
	if len(providers) != 4 {
		t.Fatalf("供应商数量 = %d, want 4（基底 1 + catalog 3）", len(providers))
	}
	cases := []struct {
		id       string
		protocol types.ProviderProtocol
	}{
		{"td-b001-provider-openai", types.ProviderProtocolOpenAI},
		{"td-b001-provider-anthropic-latest", types.ProviderProtocolAnthropicLatest},
		{"td-b001-provider-anthropic-legacy", types.ProviderProtocolAnthropicLegacy},
	}
	for _, item := range cases {
		provider, err := storage.LoadProvider(ctx, item.id)
		if err != nil {
			t.Fatalf("LoadProvider(%s) error = %v", item.id, err)
		}
		if provider.Protocol != item.protocol {
			t.Fatalf("provider %s protocol = %q, want %q", item.id, provider.Protocol, item.protocol)
		}
		if len(provider.APIKeys) != 1 || !provider.APIKeys[0].Enabled || strings.TrimSpace(provider.APIKeys[0].Key) == "" {
			t.Fatalf("provider %s api keys = %#v", item.id, provider.APIKeys)
		}
		if len(provider.RegisteredModels) != 1 || !provider.RegisteredModels[0].SupportsReasoning {
			t.Fatalf("provider %s registered models = %#v", item.id, provider.RegisteredModels)
		}
	}
}

func verifyModelGroups(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	groups, err := storage.LoadModelGroups(ctx)
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("模型组数量 = %d, want 3（基底 1 + catalog 2）", len(groups))
	}
	byID := make(map[string]types.ModelGroup, len(groups))
	for _, group := range groups {
		byID[group.ID] = group
	}
	sequential, ok := byID["td-b001-model-group-sequential"]
	if !ok {
		t.Fatal("缺少顺序轮询模型组")
	}
	if len(sequential.Models) != 3 || sequential.Models[0].Strategy != types.RotationStrategySequential {
		t.Fatalf("顺序轮询模型组 = %#v", sequential.Models)
	}
	fallback, ok := byID["td-b001-model-group-fallback"]
	if !ok {
		t.Fatal("缺少跨协议兜底模型组")
	}
	if len(fallback.Models) != 1 || fallback.Models[0].Strategy != types.RotationStrategyFallback {
		t.Fatalf("跨协议兜底模型组 = %#v", fallback.Models)
	}
	if len(fallback.Models[0].Members) != 2 {
		t.Fatalf("兜底成员数量 = %d, want 2", len(fallback.Models[0].Members))
	}
	for _, member := range fallback.Models[0].Members {
		if _, err := storage.LoadProvider(ctx, member.ProviderID); err != nil {
			t.Fatalf("模型组成员指向的供应商 %s 不可读：%v", member.ProviderID, err)
		}
	}
}

func verifyRoles(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	roles, err := storage.ListRoles(ctx)
	if err != nil {
		t.Fatalf("ListRoles() error = %v", err)
	}
	if len(roles) != 4 {
		t.Fatalf("角色数量 = %d, want 4（基底 1 + catalog 3）", len(roles))
	}
	architect, err := storage.LoadRole(ctx, "td-b001-role-architect")
	if err != nil {
		t.Fatalf("LoadRole(architect) error = %v", err)
	}
	if len(architect.Prompts) != 1 || architect.Prompts[0].Role != "system" || strings.TrimSpace(architect.Prompts[0].Content) == "" {
		t.Fatalf("架构师提示词 = %#v", architect.Prompts)
	}
	candidate, ok := architect.ModelConfig.DefaultCandidate()
	if !ok {
		t.Fatalf("架构师模型配置 = %#v", architect.ModelConfig)
	}
	if candidate.Coordinate.ProviderID != "td-b001-provider-anthropic-latest" {
		t.Fatalf("架构师默认模型坐标 = %#v", candidate.Coordinate)
	}

	for _, roleID := range []string{"td-b001-role-architect", "td-b001-role-doc-reviewer"} {
		avatar, err := storage.LoadRoleAvatar(ctx, roleID)
		if err != nil {
			t.Fatalf("LoadRoleAvatar(%s) error = %v", roleID, err)
		}
		if !strings.HasPrefix(avatar, "data:image/png;base64,") {
			t.Fatalf("角色 %s 头像不是 PNG data URL", roleID)
		}
	}
	if _, err := storage.LoadRoleAvatar(ctx, "td-b001-role-code-reviewer"); err == nil {
		t.Fatal("代码审查角色未写入头像，读取应返回错误")
	}
}

func verifyGroups(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	groups, err := storage.ListChatGroups(ctx)
	if err != nil {
		t.Fatalf("ListChatGroups() error = %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("群组数量 = %d, want 2", len(groups))
	}
	roundRobin, err := storage.LoadChatGroup(ctx, "td-b001-group-round-robin")
	if err != nil {
		t.Fatalf("LoadChatGroup(round-robin) error = %v", err)
	}
	if roundRobin.Mode != "roundRobin" || len(roundRobin.MemberRoleIDs) != 3 {
		t.Fatalf("轮询群组 = %#v", roundRobin)
	}
	random, err := storage.LoadChatGroup(ctx, "td-b001-group-random")
	if err != nil {
		t.Fatalf("LoadChatGroup(random) error = %v", err)
	}
	if random.Mode != "random" || len(random.Random.WeightsByRoleID) != 2 {
		t.Fatalf("随机群组 = %#v", random)
	}
	avatar, err := storage.LoadChatGroupAvatar(ctx, "td-b001-group-round-robin")
	if err != nil {
		t.Fatalf("LoadChatGroupAvatar() error = %v", err)
	}
	if !strings.HasPrefix(avatar, "data:image/png;base64,") {
		t.Fatal("群组头像不是 PNG data URL")
	}
}

func verifyWorkspaces(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	workspaces, err := storage.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces() error = %v", err)
	}
	if len(workspaces) != 2 {
		t.Fatalf("工作区数量 = %d, want 2", len(workspaces))
	}
	cases := []struct {
		id       string
		iconKind string
	}{
		{"td-b001-workspace-core", types.WorkspaceIconKindSVG},
		{"td-b001-workspace-lab", types.WorkspaceIconKindImage},
	}
	for _, item := range cases {
		workspace, err := storage.LoadWorkspace(ctx, item.id)
		if err != nil {
			t.Fatalf("LoadWorkspace(%s) error = %v", item.id, err)
		}
		if len(workspace.Directories) != 1 || !filepath.IsAbs(workspace.Directories[0].Path) {
			t.Fatalf("工作区 %s 目录登记 = %#v", item.id, workspace.Directories)
		}
		info, err := os.Stat(workspace.Directories[0].Path)
		if err != nil || !info.IsDir() {
			t.Fatalf("工作区 %s 沙箱目录不可用：%v", item.id, err)
		}
		health := workspacehealth.Probe(ctx, workspace.Directories)
		if health.Status != types.WorkspaceHealthHealthy {
			t.Fatalf("工作区 %s 健康状态 = %#v", item.id, health)
		}
		if len(workspace.RegisteredRoleIDs) == 0 {
			t.Fatalf("工作区 %s 缺少登记角色", item.id)
		}
		icon, err := storage.LoadWorkspaceIcon(ctx, item.id)
		if err != nil {
			t.Fatalf("LoadWorkspaceIcon(%s) error = %v", item.id, err)
		}
		if icon.Kind != item.iconKind {
			t.Fatalf("工作区 %s 图标载体 = %q, want %q", item.id, icon.Kind, item.iconKind)
		}
		if item.iconKind == types.WorkspaceIconKindSVG && strings.TrimSpace(icon.SVG) == "" {
			t.Fatalf("工作区 %s SVG 图标为空", item.id)
		}
		if item.iconKind == types.WorkspaceIconKindImage && !strings.HasPrefix(icon.DataURL, "data:image/png;base64,") {
			t.Fatalf("工作区 %s 图像图标不是 PNG data URL", item.id)
		}
	}
}

func verifyDesktopOrganization(t *testing.T, ctx context.Context, storage datastorage.System) {
	t.Helper()
	favorites, err := storage.LoadSessionFavorites(ctx)
	if err != nil {
		t.Fatalf("LoadSessionFavorites() error = %v", err)
	}
	if len(favorites.Folders) != 2 {
		t.Fatalf("会话收藏夹数量 = %d, want 2", len(favorites.Folders))
	}
	parents := make(map[string]string, len(favorites.Folders))
	for _, folder := range favorites.Folders {
		parents[folder.ID] = folder.ParentID
	}
	if parents["td-b001-favorite-archive"] != "td-b001-favorite-common" {
		t.Fatalf("收藏夹层级 = %#v", parents)
	}
	desks, err := storage.LoadSessionDesks(ctx)
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	if len(desks.Items) != 2 {
		t.Fatalf("桌面条目数量 = %d, want 2", len(desks.Items))
	}
	groupIDs := make([]string, 0, len(desks.Items))
	for _, item := range desks.Items {
		if item.Type != types.SessionDeskItemGroup || item.Group == nil {
			t.Fatalf("桌面条目 = %#v", item)
		}
		groupIDs = append(groupIDs, item.Group.ID)
	}
	wantGroups := []string{"td-b001-desk-current", "td-b001-desk-archive"}
	if !reflect.DeepEqual(groupIDs, wantGroups) {
		t.Fatalf("桌面分组 = %v, want %v", groupIDs, wantGroups)
	}
}
