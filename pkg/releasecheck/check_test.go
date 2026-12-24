package releasecheck

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecatalog"
	"eucli-box/pkg/types"
)

func TestListCandidatesReadsOneIndexPerKind(t *testing.T) {
	fixture := newGitHubFixture(t)
	fixture.addIndexVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"}, "0.1.1")
	fixture.addIndexVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"}, "0.1.2")
	fixture.addIndexVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "web_search"}, "0.1.9")
	checker := fixture.checker(t)
	records, err := checker.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	context7 := findCandidateRecord(t, records, types.ReleaseArtifactKindTool, "context7")
	if context7.Candidate == nil || context7.Candidate.Version != "0.1.2" {
		t.Fatalf("context7 record = %#v", context7)
	}
	if context7.Candidate.PublishedAt.IsZero() || context7.Candidate.SizeBytes <= 0 {
		t.Fatalf("context7 candidate facts missing: %#v", context7.Candidate)
	}
	webSearch := findCandidateRecord(t, records, types.ReleaseArtifactKindTool, "web_search")
	if webSearch.Candidate == nil || webSearch.Candidate.Version != "0.1.9" {
		t.Fatalf("web_search record = %#v", webSearch)
	}
	if fixture.indexRequests != 1 {
		t.Fatalf("unified index requests = %d, want 1", fixture.indexRequests)
	}
	if fixture.repositoryRequests[fixture.repositoryFor(t, types.ReleaseArtifactKindTool)] != 1 {
		t.Fatalf("repository requests = %#v", fixture.repositoryRequests)
	}
	if len(fixture.repositoryRequests) != 1 {
		t.Fatalf("ListCandidates touched other repositories: %#v", fixture.repositoryRequests)
	}
}

func TestUnifiedIndexFiltersKindAndPropagatesCrossRepoMetadata(t *testing.T) {
	fixture := newGitHubFixture(t)
	fixture.addIndexVersionWithMeta(
		types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
		"0.2.0",
		"https://github.com/eucli-projects/eucli-tool-context7",
		"https://github.com/eucli-projects/eucli-tool-context7/releases/tag/v0.2.0",
		"v0.2.0",
		"https://github.com/eucli-projects/eucli-tool-context7/releases/download/v0.2.0/tool-context7_0.2.0_windows-x64.zip",
	)
	fixture.addIndexVersionWithMeta(
		types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: "time-plugin"},
		"0.1.0",
		"https://github.com/eucli-projects/eucli-plugin-time",
		"",
		"v0.1.0",
		"https://github.com/eucli-projects/eucli-plugin-time/releases/download/v0.1.0/plugin-time-plugin_0.1.0_windows-x64.zip",
	)
	fixture.addFutureArtifact("agent", "coder-agent", "1.0.0")

	checker := fixture.checker(t)
	tools, err := checker.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates(tool) error = %v", err)
	}
	if len(tools) != 1 || tools[0].Candidate == nil {
		t.Fatalf("tools = %#v", tools)
	}
	gotTool := tools[0].Candidate
	if gotTool.SourceRepository != "https://github.com/eucli-projects/eucli-tool-context7" {
		t.Fatalf("tool SourceRepository = %q", gotTool.SourceRepository)
	}
	if gotTool.ReleaseURL != "https://github.com/eucli-projects/eucli-tool-context7/releases/tag/v0.2.0" {
		t.Fatalf("tool ReleaseURL = %q", gotTool.ReleaseURL)
	}
	if gotTool.ArchiveURL != "https://github.com/eucli-projects/eucli-tool-context7/releases/download/v0.2.0/tool-context7_0.2.0_windows-x64.zip" {
		t.Fatalf("tool ArchiveURL = %q", gotTool.ArchiveURL)
	}

	plugin, err := checker.LatestCandidate(context.Background(), types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: "time-plugin"})
	if err != nil {
		t.Fatalf("LatestCandidate(plugin) error = %v", err)
	}
	if plugin.SourceRepository != "https://github.com/eucli-projects/eucli-plugin-time" {
		t.Fatalf("plugin SourceRepository = %q", plugin.SourceRepository)
	}
	wantDerivedReleaseURL := "https://github.com/eucli-projects/eucli-plugin-time/releases/tag/v0.1.0"
	if plugin.ReleaseURL != wantDerivedReleaseURL {
		t.Fatalf("plugin ReleaseURL = %q, want %q", plugin.ReleaseURL, wantDerivedReleaseURL)
	}
}

func TestDownloadBaseRewritesGitHubPackageURLForLocalMock(t *testing.T) {
	fixture := newGitHubFixture(t)
	fixture.addIndexVersionWithMeta(
		types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
		"0.2.0",
		"https://github.com/eucli-projects/eucli-tool-context7",
		"",
		"v0.2.0",
		"https://github.com/eucli-projects/eucli-tool-context7/releases/download/v0.2.0/tool-context7_0.2.0_windows-x64.zip",
	)
	checker, err := New(Config{
		Client:       fixture.server.Client(),
		IndexBase:    fixture.server.URL,
		DownloadBase: fixture.server.URL,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	candidate, err := checker.LatestCandidate(context.Background(), types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"})
	if err != nil {
		t.Fatalf("LatestCandidate() error = %v", err)
	}
	wantURL := fixture.server.URL + "/eucli-projects/eucli-tool-context7/releases/download/v0.2.0/tool-context7_0.2.0_windows-x64.zip"
	if candidate.ArchiveURL != wantURL {
		t.Fatalf("ArchiveURL = %q, want %q", candidate.ArchiveURL, wantURL)
	}
}

func TestListCandidatesReadsIndexContentWithoutRosterFilter(t *testing.T) {
	fixture := newGitHubFixture(t)
	fixture.addIndexVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"}, "0.1.1")
	// 索引里的发布物不在正式发布名册内：业务端不再按名册过滤，仍生成候选。
	fixture.addIndexVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "third_party_tool"}, "0.2.0")
	checker := fixture.checker(t)
	records, err := checker.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %#v", records)
	}
	thirdParty := findCandidateRecord(t, records, types.ReleaseArtifactKindTool, "third_party_tool")
	if thirdParty.Candidate == nil || thirdParty.Candidate.Version != "0.2.0" {
		t.Fatalf("third-party record = %#v", thirdParty)
	}
	fixture.brokenIndex = true
	if _, err := checker.ListCandidates(context.Background(), types.ReleaseArtifactKindTool); err == nil {
		t.Fatal("ListCandidates() with broken index error = nil")
	}
}

func TestLatestCandidateReadsIndexWithoutRoster(t *testing.T) {
	fixture := newGitHubFixture(t)
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "third_party_tool"}
	fixture.addIndexVersion(identity, "0.2.0")
	checker := fixture.checker(t)
	candidate, err := checker.LatestCandidate(context.Background(), identity)
	if err != nil {
		t.Fatalf("LatestCandidate() error = %v", err)
	}
	if candidate.Version != "0.2.0" {
		t.Fatalf("candidate = %#v", candidate)
	}
	missing := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "missing_tool"}
	if _, err := checker.LatestCandidate(context.Background(), missing); err == nil {
		t.Fatal("LatestCandidate() with missing index entry error = nil")
	}
}

func TestListCandidatesForUnknownKindIsEmpty(t *testing.T) {
	fixture := newGitHubFixture(t)
	checker := fixture.checker(t)
	records, err := checker.ListCandidates(context.Background(), "unknown")
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %#v", records)
	}
	if fixture.indexRequests != 0 {
		t.Fatalf("unexpected requests = %d", fixture.indexRequests)
	}
}

type githubFixture struct {
	t                  *testing.T
	server             *httptest.Server
	index              releasecatalog.Index
	brokenIndex        bool
	indexRequests      int
	repositoryRequests map[string]int
	now                time.Time
}

func newGitHubFixture(t *testing.T) *githubFixture {
	t.Helper()
	fixture := &githubFixture{
		t:                  t,
		repositoryRequests: map[string]int{},
		now:                time.Date(2026, 7, 31, 8, 0, 0, 0, time.UTC),
	}
	fixture.server = httptest.NewServer(http.HandlerFunc(fixture.serveHTTP))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *githubFixture) checker(t *testing.T) *Checker {
	t.Helper()
	checker, err := New(Config{Client: f.server.Client(), IndexBase: f.server.URL})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return checker
}

func (f *githubFixture) addIndexVersion(identity types.ReleaseArtifactIdentity, version string) {
	f.t.Helper()
	tag, err := releasecatalog.TagName(identity, version)
	if err != nil {
		f.t.Fatalf("TagName error = %v", err)
	}
	fileName, err := releasecatalog.ArchiveName(identity, version)
	if err != nil {
		f.t.Fatalf("ArchiveName error = %v", err)
	}
	packageURL := "https://github.com/eucli-projects/eucli-box-series-release/releases/download/" + url.PathEscape(tag) + "/" + fileName
	f.addIndexVersionWithMeta(identity, version, "", "", tag, packageURL)
}

func (f *githubFixture) addIndexVersionWithMeta(identity types.ReleaseArtifactIdentity, version string, sourceRepository string, releaseURL string, releaseTag string, packageURL string) {
	f.t.Helper()
	if f.index.SchemaVersion == 0 {
		f.index = releasecatalog.Index{SchemaVersion: releasecatalog.IndexSchemaVersionStatic, UpdatedAt: f.now}
	}
	artifactIndex := -1
	for at := range f.index.Artifacts {
		if f.index.Artifacts[at].Kind == identity.Kind && f.index.Artifacts[at].ID == identity.ID {
			artifactIndex = at
			break
		}
	}
	if artifactIndex < 0 {
		f.index.Artifacts = append(f.index.Artifacts, releasecatalog.IndexArtifact{
			Kind:             identity.Kind,
			ID:               identity.ID,
			SourceRepository: sourceRepository,
			Versions:         []releasecatalog.IndexVersion{},
		})
		artifactIndex = len(f.index.Artifacts) - 1
	}
	fileName, err := releasecatalog.ArchiveName(identity, version)
	if err != nil {
		f.t.Fatalf("ArchiveName error = %v", err)
	}
	compatibility := &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"}
	f.index.Artifacts[artifactIndex].Versions = append(f.index.Artifacts[artifactIndex].Versions, releasecatalog.IndexVersion{
		Version:        version,
		PublishedAt:    f.now,
		SourceRevision: "0123456789abcdef0123456789abcdef01234567",
		Compatibility:  compatibility,
		ReleaseNotes:   "发行说明 " + version,
		ReleaseURL:     releaseURL,
		Packages: []releasecatalog.IndexPackage{{
			Platform:   types.ReleasePlatformWindowsX64,
			ReleaseTag: releaseTag,
			FileName:   fileName,
			SizeBytes:  123,
			SHA256:     release.SHA256([]byte("archive")),
			URL:        packageURL,
		}},
	})
	if err := releasecatalog.ValidateIndex(f.index); err != nil {
		f.t.Fatalf("ValidateIndex error = %v", err)
	}
}

func (f *githubFixture) addFutureArtifact(kind string, id string, version string) {
	f.t.Helper()
	if f.index.SchemaVersion == 0 {
		f.index = releasecatalog.Index{SchemaVersion: releasecatalog.IndexSchemaVersionStatic, UpdatedAt: f.now}
	}
	f.index.Artifacts = append(f.index.Artifacts, releasecatalog.IndexArtifact{
		Kind:             kind,
		ID:               id,
		SourceRepository: "https://github.com/eucli-projects/eucli-" + kind + "-" + id,
		Versions: []releasecatalog.IndexVersion{{
			Version:        version,
			PublishedAt:    f.now,
			SourceRevision: "0123456789abcdef0123456789abcdef01234567",
			Packages: []releasecatalog.IndexPackage{{
				Platform:   "any",
				ReleaseTag: "v" + version,
				FileName:   id + "_" + version + ".tar.gz",
				SizeBytes:  64,
				SHA256:     release.SHA256([]byte("future-archive")),
				URL:        "https://github.com/eucli-projects/eucli-" + kind + "-" + id + "/releases/download/v" + version + "/" + id + "_" + version + ".tar.gz",
			}},
		}},
	})
	if err := releasecatalog.ValidateIndex(f.index); err != nil {
		f.t.Fatalf("ValidateIndex error = %v", err)
	}
}

func (f *githubFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	repo := repositoryForIndexPath(r.URL.Path)
	if repo == "" {
		http.NotFound(w, r)
		return
	}
	f.indexRequests++
	f.repositoryRequests[repo]++
	if f.brokenIndex {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f.index)
}

func repositoryForIndexPath(path string) string {
	if strings.Contains(path, "/eucli-projects/eucli-box-series-release/") {
		return "eucli-projects/eucli-box-series-release"
	}
	return ""
}

func (f *githubFixture) repositoryFor(t *testing.T, kind string) string {
	t.Helper()
	sources, err := releasecatalog.LoadSources()
	if err != nil {
		t.Fatalf("LoadSources error = %v", err)
	}
	source, err := sources.SourceFor(kind)
	if err != nil {
		t.Fatalf("SourceFor() error = %v", err)
	}
	parsed, err := url.Parse(source.Repository)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	return strings.Trim(parsed.Path, "/")
}

func findCandidateRecord(t *testing.T, records []CandidateRecord, kind string, id string) CandidateRecord {
	t.Helper()
	for _, record := range records {
		if record.Artifact.Kind == kind && record.Artifact.ID == id {
			return record
		}
	}
	t.Fatalf("missing candidate record %s:%s in %#v", kind, id, records)
	return CandidateRecord{}
}
