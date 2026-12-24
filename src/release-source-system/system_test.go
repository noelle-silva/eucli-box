package releasesourcesystem

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/installsource"
	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

func TestListInstallationsReadsToolsAndPlugins(t *testing.T) {
	system := newTestSystem(t, testOptions{
		tools: []types.ToolSummary{
			{ID: "context7", Version: "0.1.2", Status: types.ToolAvailabilityActive, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
			{ID: "unavailable", Version: "0.1.0", Status: types.ToolAvailabilityUnavailable, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
		plugins: []types.SystemPluginSummary{
			{ID: "time-plugin", Version: "0.1.0", Installed: true, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
			{ID: "not-installed", Version: "0.1.0", Installed: false, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
	})
	list, err := system.ListInstallations(context.Background())
	if err != nil {
		t.Fatalf("ListInstallations() error = %v", err)
	}
	context7 := findInstallation(t, list, types.ReleaseArtifactKindTool, "context7")
	if context7.Version != "0.1.2" || context7.Compatibility == nil {
		t.Fatalf("context7 = %#v", context7)
	}
	findInstallation(t, list, types.ReleaseArtifactKindPlugin, "time-plugin")
	for _, item := range list.Artifacts {
		if item.Artifact.ID == "unavailable" || item.Artifact.ID == "not-installed" || item.Artifact.Kind == types.ReleaseArtifactKindBox {
			t.Fatalf("list included non-active artifact: %#v", item)
		}
	}
}

func TestListInstallationsReadsFailuresAsFacts(t *testing.T) {
	system := newTestSystem(t, testOptions{toolErr: fmt.Errorf("tool store down")})
	list, err := system.ListInstallations(context.Background())
	if err != nil {
		t.Fatalf("ListInstallations() error = %v", err)
	}
	tool := findInstallation(t, list, types.ReleaseArtifactKindTool, types.ReleaseArtifactKindTool)
	if tool.FailureReason == "" {
		t.Fatalf("tool failure = %#v", tool)
	}
}

func TestListCandidatesComparesInstalledFacts(t *testing.T) {
	system := newTestSystem(t, testOptions{
		tools: []types.ToolSummary{
			{ID: "context7", Version: "0.1.0", Status: types.ToolAvailabilityActive, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
			{ID: "web_search", Version: "0.1.9", Status: types.ToolAvailabilityActive, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
		candidates: map[string][]releasecheck.CandidateRecord{
			types.ReleaseArtifactKindTool: {
				{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"}, Candidate: candidate(types.ReleaseArtifactKindTool, "context7", "0.1.2")},
				{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "web_search"}, Candidate: candidate(types.ReleaseArtifactKindTool, "web_search", "0.1.9")},
				{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "web_fetch"}, FailureReason: "官方索引没有该发布物的正式版本"},
			},
		},
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if list.SourceKind != installsource.OfficialSource {
		t.Fatalf("source kind = %q", list.SourceKind)
	}
	context7 := findCandidate(t, list, types.ReleaseArtifactKindTool, "context7")
	if !context7.Installed || context7.CurrentVersion != "0.1.0" || context7.LatestVersion != "0.1.2" || !context7.UpdateAvailable {
		t.Fatalf("context7 = %#v", context7)
	}
	webSearch := findCandidate(t, list, types.ReleaseArtifactKindTool, "web_search")
	if webSearch.UpdateAvailable {
		t.Fatalf("web_search = %#v", webSearch)
	}
	webFetch := findCandidate(t, list, types.ReleaseArtifactKindTool, "web_fetch")
	if webFetch.Status != types.ReleaseCandidateStatusFailed || webFetch.FailureReason == "" {
		t.Fatalf("webFetch = %#v", webFetch)
	}
}

func TestListCandidatesMarksInstalledArtifactMissingFromSource(t *testing.T) {
	system := newTestSystem(t, testOptions{
		tools: []types.ToolSummary{
			{ID: "legacy_tool", Version: "0.1.0", Status: types.ToolAvailabilityActive, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
		candidates: map[string][]releasecheck.CandidateRecord{
			types.ReleaseArtifactKindTool: {
				{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "legacy_tool"}, FailureReason: "官方索引没有该发布物的正式版本"},
			},
		},
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	legacy := findCandidate(t, list, types.ReleaseArtifactKindTool, "legacy_tool")
	if !legacy.Installed || legacy.CurrentVersion != "0.1.0" || legacy.Status != types.ReleaseCandidateStatusFailed {
		t.Fatalf("legacy = %#v", legacy)
	}
}

func TestListCandidatesReportsIndexReadFailure(t *testing.T) {
	system := newTestSystem(t, testOptions{
		candidateErr: map[string]error{types.ReleaseArtifactKindTool: fmt.Errorf("index 503")},
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(list.Candidates) != 1 || list.Candidates[0].Status != types.ReleaseCandidateStatusFailed || list.Candidates[0].FailureReason == "" {
		t.Fatalf("candidates = %#v", list.Candidates)
	}
}

func TestListCandidatesRejectsUnknownKind(t *testing.T) {
	system := newTestSystem(t, testOptions{})
	if _, err := system.ListCandidates(context.Background(), "unknown"); err == nil {
		t.Fatal("ListCandidates() unknown kind error = nil")
	}
}

func TestLocalCandidatesReadShelfWithoutOfficialIndex(t *testing.T) {
	shelfRoot := t.TempDir()
	writeShelfEntry(t, shelfRoot, types.ReleaseArtifactKindTool, "context7", "0.1.2")
	system := newTestSystem(t, testOptions{
		currentSource: "甲",
		shelves:       []installsource.Shelf{{Name: "甲", Path: shelfRoot}},
		tools: []types.ToolSummary{
			{ID: "context7", Version: "0.1.0", Status: types.ToolAvailabilityActive, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if list.SourceKind != "甲" {
		t.Fatalf("source kind = %q", list.SourceKind)
	}
	context7 := findCandidate(t, list, types.ReleaseArtifactKindTool, "context7")
	if !context7.Installed || context7.LatestVersion != "0.1.2" || !context7.UpdateAvailable {
		t.Fatalf("context7 = %#v", context7)
	}
	if _, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindBox); err == nil {
		t.Fatal("local box candidate error = nil")
	}
}

func TestLocalCandidatesReportUnavailableShelf(t *testing.T) {
	system := newTestSystem(t, testOptions{
		currentSource: "甲",
		shelves:       []installsource.Shelf{{Name: "甲", Path: filepath.Join(t.TempDir(), "missing")}},
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(list.Candidates) != 1 || !strings.Contains(list.Candidates[0].FailureReason, "货架 \"甲\" 不可用") {
		t.Fatalf("candidates = %#v", list.Candidates)
	}
}

func TestLocalCandidatesReportUnknownShelf(t *testing.T) {
	system := newTestSystem(t, testOptions{currentSource: "失踪"})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(list.Candidates) != 1 || !strings.Contains(list.Candidates[0].FailureReason, "不是已注册来源") {
		t.Fatalf("candidates = %#v", list.Candidates)
	}
}

func TestListCandidatesReportUnavailableSourceConfig(t *testing.T) {
	system := newTestSystem(t, testOptions{sourceProblem: "旧格式无法识别"})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(list.Candidates) != 1 || !strings.Contains(list.Candidates[0].FailureReason, "安装来源配置不可用：旧格式无法识别") {
		t.Fatalf("candidates = %#v", list.Candidates)
	}
}

// TestCategoriesReadTheirOwnSourceState 验证工具与插件各自读取各自的来源与货架，互不干扰。
func TestCategoriesReadTheirOwnSourceState(t *testing.T) {
	toolShelf := t.TempDir()
	pluginShelf := t.TempDir()
	writeShelfEntry(t, toolShelf, types.ReleaseArtifactKindTool, "context7", "0.1.2")
	writeShelfEntry(t, pluginShelf, types.ReleaseArtifactKindPlugin, "time-plugin", "0.1.5")
	system := newTestSystem(t, testOptions{
		currentSource:       "工具架",
		shelves:             []installsource.Shelf{{Name: "工具架", Path: toolShelf}},
		pluginCurrentSource: "插件架",
		pluginShelves:       []installsource.Shelf{{Name: "插件架", Path: pluginShelf}},
	})
	toolList, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates(tool) error = %v", err)
	}
	if toolList.SourceKind != "工具架" {
		t.Fatalf("tool source kind = %q", toolList.SourceKind)
	}
	context7 := findCandidate(t, toolList, types.ReleaseArtifactKindTool, "context7")
	if context7.LatestVersion != "0.1.2" {
		t.Fatalf("context7 = %#v", context7)
	}
	pluginList, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindPlugin)
	if err != nil {
		t.Fatalf("ListCandidates(plugin) error = %v", err)
	}
	if pluginList.SourceKind != "插件架" {
		t.Fatalf("plugin source kind = %q", pluginList.SourceKind)
	}
	timePlugin := findCandidate(t, pluginList, types.ReleaseArtifactKindPlugin, "time-plugin")
	if timePlugin.LatestVersion != "0.1.5" {
		t.Fatalf("time-plugin = %#v", timePlugin)
	}
}

func TestListCandidatesRejectsBoxKind(t *testing.T) {
	system := newTestSystem(t, testOptions{})
	if _, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindBox); err == nil {
		t.Fatal("ListCandidates() box kind error = nil")
	}
}

type testOptions struct {
	boxVersion                  string
	currentSource               string
	sourceProblem               string
	pluginCurrentSource         string
	providerPluginCurrentSource string
	tools                       []types.ToolSummary
	plugins                     []types.SystemPluginSummary
	providerPlugins             []types.ProviderPluginSummary
	toolErr                     error
	candidates                  map[string][]releasecheck.CandidateRecord
	candidateErr                map[string]error
	shelves                     []installsource.Shelf
	pluginShelves               []installsource.Shelf
	providerPluginShelves       []installsource.Shelf
	sources                     []installsource.Source
	remoteClient                releasecheck.HTTPDoer
}

// fakeSourceState 是某类别来源状态的测试替身。
type fakeSourceState struct {
	source  string
	problem string
	shelves []installsource.Shelf
	sources []installsource.Source
}

func (f fakeSourceState) CurrentSource() string { return f.source }
func (f fakeSourceState) Problem() string       { return f.problem }
func (f fakeSourceState) Source(name string) (installsource.Source, bool) {
	for _, source := range f.sources {
		if source.Name == name {
			return source, true
		}
	}
	for _, shelf := range f.shelves {
		if shelf.Name == name {
			return installsource.Source{Name: shelf.Name, Kind: installsource.SourceKindShelf, Path: shelf.Path}, true
		}
	}
	return installsource.Source{}, false
}

func newTestSystem(t *testing.T, options testOptions) System {
	t.Helper()
	boxVersion := options.boxVersion
	if boxVersion == "" {
		boxVersion = "0.1.0"
	}
	currentSource := options.currentSource
	if currentSource == "" {
		currentSource = installsource.OfficialSource
	}
	states := map[string]SourceState{
		types.ReleaseArtifactKindTool: fakeSourceState{source: currentSource, problem: options.sourceProblem, shelves: options.shelves, sources: options.sources},
	}
	if options.pluginCurrentSource != "" || len(options.pluginShelves) > 0 {
		pluginSource := options.pluginCurrentSource
		if pluginSource == "" {
			pluginSource = installsource.OfficialSource
		}
		states[types.ReleaseArtifactKindPlugin] = fakeSourceState{source: pluginSource, shelves: options.pluginShelves}
	}
	if options.providerPluginCurrentSource != "" || len(options.providerPluginShelves) > 0 {
		providerPluginSource := options.providerPluginCurrentSource
		if providerPluginSource == "" {
			providerPluginSource = installsource.OfficialSource
		}
		states[types.ReleaseArtifactKindProviderPlugin] = fakeSourceState{source: providerPluginSource, shelves: options.providerPluginShelves}
	}
	checker := &fakeCandidateLister{candidates: options.candidates, errors: options.candidateErr}
	system, err := NewSystemWithChecker(
		Config{
			BoxVersion:      boxVersion,
			RemoteClient:    options.remoteClient,
			States:          states,
			ProviderPlugins: &fakeProviderPluginSystem{plugins: options.providerPlugins},
		},
		checker,
		&fakeToolSystem{tools: options.tools, err: options.toolErr},
		&fakePluginSystem{plugins: options.plugins},
	)
	if err != nil {
		t.Fatalf("NewSystemWithChecker() error = %v", err)
	}
	return system
}

type fakeCandidateLister struct {
	candidates map[string][]releasecheck.CandidateRecord
	errors     map[string]error
}

func (f *fakeCandidateLister) ListCandidates(_ context.Context, kind string) ([]releasecheck.CandidateRecord, error) {
	if err, ok := f.errors[kind]; ok {
		return nil, err
	}
	records := f.candidates[kind]
	if records == nil {
		records = []releasecheck.CandidateRecord{}
	}
	return records, nil
}

type fakeToolSystem struct {
	tools []types.ToolSummary
	err   error
}

func (f *fakeToolSystem) ListTools(context.Context) ([]types.ToolSummary, error) {
	return f.tools, f.err
}

type fakePluginSystem struct {
	plugins []types.SystemPluginSummary
}

func (f *fakePluginSystem) ListPlugins(context.Context) ([]types.SystemPluginSummary, error) {
	return f.plugins, nil
}

type fakeProviderPluginSystem struct {
	plugins []types.ProviderPluginSummary
}

func (f *fakeProviderPluginSystem) ListPlugins(context.Context) ([]types.ProviderPluginSummary, error) {
	return f.plugins, nil
}

func TestListInstallationsAndCandidatesSupportProviderPlugins(t *testing.T) {
	shelfRoot := t.TempDir()
	writeShelfEntry(t, shelfRoot, types.ReleaseArtifactKindProviderPlugin, "opencode-zen-free", "0.2.0")
	system := newTestSystem(t, testOptions{
		providerPluginCurrentSource: "供应商货架",
		providerPluginShelves:       []installsource.Shelf{{Name: "供应商货架", Path: shelfRoot}},
		providerPlugins: []types.ProviderPluginSummary{
			{ID: "opencode-zen-free", Version: "0.1.0", Installed: true, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
			{ID: "not-installed-pp", Version: "0.1.0", Installed: false, EucliBoxCompatibility: compatibility("0.1.0", "0.2.0")},
		},
	})
	installations, err := system.ListInstallations(context.Background())
	if err != nil {
		t.Fatalf("ListInstallations() error = %v", err)
	}
	installed := findInstallation(t, installations, types.ReleaseArtifactKindProviderPlugin, "opencode-zen-free")
	if installed.Version != "0.1.0" {
		t.Fatalf("installed provider plugin = %#v", installed)
	}
	for _, item := range installations.Artifacts {
		if item.Artifact.ID == "not-installed-pp" {
			t.Fatalf("unexpected non-installed provider plugin: %#v", item)
		}
	}
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindProviderPlugin)
	if err != nil {
		t.Fatalf("ListCandidates(provider-plugin) error = %v", err)
	}
	if list.SourceKind != "供应商货架" {
		t.Fatalf("source kind = %q", list.SourceKind)
	}
	cand := findCandidate(t, list, types.ReleaseArtifactKindProviderPlugin, "opencode-zen-free")
	if !cand.Installed || cand.CurrentVersion != "0.1.0" || cand.LatestVersion != "0.2.0" || !cand.UpdateAvailable {
		t.Fatalf("provider plugin candidate = %#v", cand)
	}
}

func candidate(kind string, id string, version string) *releasecheck.ReleaseCandidate {
	return &releasecheck.ReleaseCandidate{
		Artifact:       types.ReleaseArtifactIdentity{Kind: kind, ID: id},
		Version:        version,
		PublishedAt:    time.Date(2026, 7, 31, 8, 0, 0, 0, time.UTC),
		SourceRevision: "0123456789abcdef0123456789abcdef01234567",
		Compatibility:  compatibilityPtr("0.1.0", "0.2.0"),
		ReleaseNotes:   "发行说明 " + version,
		ReleaseURL:     "https://example.com/releases/tag/" + id + "/v" + version,
		ArchiveURL:     "https://example.com/releases/download/" + id + "/v" + version + "/" + id + ".zip",
		SizeBytes:      123,
		SHA256:         release.SHA256([]byte("archive")),
	}
}

func compatibility(minimum string, maximum string) types.EucliBoxCompatibility {
	return types.EucliBoxCompatibility{MinimumVersion: minimum, MaximumVersionExclusive: maximum}
}

func compatibilityPtr(minimum string, maximum string) *types.EucliBoxCompatibility {
	result := compatibility(minimum, maximum)
	return &result
}

func findInstallation(t *testing.T, list types.ArtifactInstallationList, kind string, id string) types.ArtifactInstallation {
	t.Helper()
	for _, item := range list.Artifacts {
		if item.Artifact.Kind == kind && item.Artifact.ID == id {
			return item
		}
	}
	t.Fatalf("missing installation %s:%s in %#v", kind, id, list)
	return types.ArtifactInstallation{}
}

func findCandidate(t *testing.T, list types.ArtifactCandidateList, kind string, id string) types.ArtifactReleaseCandidate {
	t.Helper()
	for _, item := range list.Candidates {
		if item.Artifact.Kind == kind && item.Artifact.ID == id {
			return item
		}
	}
	t.Fatalf("missing candidate %s:%s in %#v", kind, id, list)
	return types.ArtifactReleaseCandidate{}
}

// remoteIndexPayload 是一份可由普通文件服务器托管的最小版本 2 清单。
func remoteIndexPayload(downloadBase string) string {
	return fmt.Sprintf(`{
		"schemaVersion": 2,
		"updatedAt": "2026-01-01T00:00:00Z",
		"downloadBase": %q,
		"artifacts": [{
			"kind": "tool",
			"id": "remote-demo",
			"versions": [{
				"version": "0.2.0",
				"publishedAt": "2026-01-01T00:00:00Z",
				"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.3.0"},
				"packages": [{
					"platform": "windows-x64",
					"fileName": "tool-remote-demo_0.2.0_windows-x64.zip",
					"sizeBytes": 12,
					"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
				}]
			}]
		}]
	}`, downloadBase)
}

func TestListCandidatesReadsRemoteSource(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(remoteIndexPayload(server.URL + "/files")))
	}))
	defer server.Close()
	system := newTestSystem(t, testOptions{
		currentSource: "社区商店",
		sources:       []installsource.Source{{Name: "社区商店", Kind: installsource.SourceKindRemote, IndexURL: server.URL + "/store/index.json"}},
		remoteClient:  server.Client(),
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if list.SourceKind != "社区商店" || len(list.Candidates) != 1 {
		t.Fatalf("list = %#v", list)
	}
	candidate := list.Candidates[0]
	if candidate.Status != types.ReleaseCandidateStatusCompleted || candidate.LatestVersion != "0.2.0" {
		t.Fatalf("candidate = %#v", candidate)
	}
	if candidate.Source.Name != "社区商店" || candidate.Source.Kind != types.ReleaseSourceKindRemote {
		t.Fatalf("source = %#v", candidate.Source)
	}
	if candidate.UpdateAvailable != true || candidate.Installed {
		t.Fatalf("comparison = %#v", candidate)
	}
}

func TestRemoteSourceFailureDoesNotFallBack(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer server.Close()
	system := newTestSystem(t, testOptions{
		currentSource: "社区商店",
		sources:       []installsource.Source{{Name: "社区商店", Kind: installsource.SourceKindRemote, IndexURL: server.URL + "/store/index.json"}},
		remoteClient:  server.Client(),
	})
	list, err := system.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(list.Candidates) != 1 || list.Candidates[0].Status != types.ReleaseCandidateStatusFailed {
		t.Fatalf("candidates = %#v", list.Candidates)
	}
	if !strings.Contains(list.Candidates[0].FailureReason, "读取网络来源") {
		t.Fatalf("failure = %q", list.Candidates[0].FailureReason)
	}
}
