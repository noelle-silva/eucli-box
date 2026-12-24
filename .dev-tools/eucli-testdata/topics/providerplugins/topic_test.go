package providerplugins_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/base"
	"devtools/eucli-testdata/topics/providerplugins"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

func TestTopicContractAndInitRegistration(t *testing.T) {
	topic := providerplugins.New()
	if topic.Name() != "provider-plugins" {
		t.Fatalf("Name() = %q, want provider-plugins", topic.Name())
	}
	if topic.Category() != engine.CategoryCurated {
		t.Fatalf("Category() = %q, want curated", topic.Category())
	}
	if topic.StandaloneRaw() {
		t.Fatal("StandaloneRaw() = true, want false")
	}
	found := false
	for _, registered := range engine.DefaultRegistry.ListTopics() {
		if registered.Name() == "provider-plugins" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("init() 未向默认注册表登记 provider-plugins")
	}
}

func TestGenerateValidV140DualModeProvidersAndPluginRegistry(t *testing.T) {
	repoRoot := findRepoRoot(t)
	outDir := filepath.Join(t.TempDir(), "out")
	reg := newTestRegistry()

	result, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Seed:     20261211,
		Topics:   []string{"provider-plugins"},
	})
	if err != nil {
		t.Fatalf("GenerateWithRegistry() error = %v", err)
	}
	if result.DataVersion != "1.4.0" {
		t.Fatalf("DataVersion = %q, want 1.4.0", result.DataVersion)
	}

	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: outDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	providers, err := storage.ListProviders(context.Background())
	if err != nil {
		t.Fatalf("ListProviders() error = %v", err)
	}

	apiCount := 0
	pluginCount := 0
	for _, summary := range providers {
		switch summary.ConnectionMode {
		case types.ProviderConnectionModeAPI:
			apiCount++
		case types.ProviderConnectionModePlugin:
			pluginCount++
		default:
			t.Fatalf("provider %s has invalid connectionMode %q", summary.ID, summary.ConnectionMode)
		}
	}
	if apiCount < 2 {
		t.Fatalf("api provider count = %d, want >= 2 (base + dual api)", apiCount)
	}
	if pluginCount != 2 {
		t.Fatalf("plugin provider count = %d, want 2", pluginCount)
	}

	// 核验多协议插件供应商完整字段
	dual, err := storage.LoadProvider(context.Background(), "td-b001-provider-plugin-dual")
	if err != nil {
		t.Fatalf("LoadProvider(dual) error = %v", err)
	}
	if dual.ConnectionMode != types.ProviderConnectionModePlugin || dual.PluginID != "td-plugin-dual" {
		t.Fatalf("unexpected dual plugin provider: %#v", dual)
	}
	if len(dual.RegisteredModels) != 2 {
		t.Fatalf("dual registered models = %d, want 2", len(dual.RegisteredModels))
	}
	protocols := map[types.ProviderProtocol]bool{}
	for _, m := range dual.RegisteredModels {
		protocols[m.Protocol] = true
	}
	if !protocols[types.ProviderProtocolOpenAI] || !protocols[types.ProviderProtocolAnthropicLatest] {
		t.Fatalf("dual provider must cover openai + anthropic_latest, got %#v", protocols)
	}

	// 核验双模混合兜底模型组
	groups, err := storage.LoadModelGroups(context.Background())
	if err != nil {
		t.Fatalf("LoadModelGroups() error = %v", err)
	}
	foundDualGroup := false
	for _, g := range groups {
		if g.ID == "td-b001-model-group-dual-mode" {
			foundDualGroup = true
			if len(g.Models) != 1 || len(g.Models[0].Members) != 2 {
				t.Fatalf("unexpected dual model group: %#v", g)
			}
		}
	}
	if !foundDualGroup {
		t.Fatal("missing td-b001-model-group-dual-mode in model groups")
	}

	// 核验 provider-plugins-data 下的插件状态、清单与实例目录
	pluginsDataDir := datapaths.ProviderPluginsDataDir(outDir)
	assertPluginState(t, filepath.Join(pluginsDataDir, "td-plugin-zen", "state.json"), true)
	assertPluginState(t, filepath.Join(pluginsDataDir, "td-plugin-dual", "state.json"), true)
	assertPluginState(t, filepath.Join(pluginsDataDir, "td-plugin-disabled", "state.json"), false)

	var manifest types.ProviderPluginManifest
	rawManifest, err := os.ReadFile(filepath.Join(pluginsDataDir, "td-plugin-dual", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if manifest.ID != "td-plugin-dual" || manifest.ProtocolVersion != 1 || len(manifest.AuthMethods) == 0 {
		t.Fatalf("unexpected plugin manifest: %#v", manifest)
	}

	instanceProfile := filepath.Join(pluginsDataDir, "td-plugin-dual", "instances", "td-b001-provider-plugin-dual", "profile.json")
	if _, err := os.Stat(instanceProfile); err != nil {
		t.Fatalf("missing instance profile %s: %v", instanceProfile, err)
	}
}

func TestAppendGeneratesDistinctBatchProviders(t *testing.T) {
	repoRoot := findRepoRoot(t)
	outDir := filepath.Join(t.TempDir(), "out")
	reg := newTestRegistry()

	if _, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Seed:     101,
		Topics:   []string{"provider-plugins"},
	}); err != nil {
		t.Fatalf("fresh generate error = %v", err)
	}
	if _, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Seed:     101,
		Mode:     engine.WriteModeAppend,
		Topics:   []string{"provider-plugins"},
	}); err != nil {
		t.Fatalf("append generate error = %v", err)
	}

	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: outDir})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if _, err := storage.LoadProvider(context.Background(), "td-b001-provider-plugin-zen"); err != nil {
		t.Fatalf("batch 1 provider missing: %v", err)
	}
	if _, err := storage.LoadProvider(context.Background(), "td-b002-provider-plugin-zen"); err != nil {
		t.Fatalf("batch 2 provider missing: %v", err)
	}
}

func TestDeterministicPluginRegistryOutput(t *testing.T) {
	repoRoot := findRepoRoot(t)
	dir1 := filepath.Join(t.TempDir(), "d1")
	dir2 := filepath.Join(t.TempDir(), "d2")

	for _, dir := range []string{dir1, dir2} {
		if _, err := engine.GenerateWithRegistry(context.Background(), newTestRegistry(), engine.GenerateRequest{
			OutDir:   dir,
			RepoRoot: repoRoot,
			Seed:     999,
			Topics:   []string{"provider-plugins"},
		}); err != nil {
			t.Fatalf("generate(%s) error = %v", dir, err)
		}
	}

	b1, err := os.ReadFile(filepath.Join(datapaths.ProviderPluginsDataDir(dir1), "td-plugin-dual", "manifest.json"))
	if err != nil {
		t.Fatalf("read dir1 manifest: %v", err)
	}
	b2, err := os.ReadFile(filepath.Join(datapaths.ProviderPluginsDataDir(dir2), "td-plugin-dual", "manifest.json"))
	if err != nil {
		t.Fatalf("read dir2 manifest: %v", err)
	}
	if !reflect.DeepEqual(b1, b2) {
		t.Fatal("provider-plugins manifest output is not deterministic")
	}
}

func assertPluginState(t *testing.T, path string, wantEnabled bool) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var state struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	if state.Enabled != wantEnabled {
		t.Fatalf("%s enabled = %v, want %v", path, state.Enabled, wantEnabled)
	}
}

func newTestRegistry() *engine.Registry {
	reg := engine.NewRegistry()
	reg.RegisterTopic(base.New())
	reg.RegisterTopic(providerplugins.New())
	return reg
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := engine.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	return root
}
