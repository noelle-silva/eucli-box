package releasesourcesystem

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecatalog"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

type releaseFixture struct {
	t             *testing.T
	server        *httptest.Server
	index         releasecatalog.Index
	indexRequests int
}

func newReleaseFixture(t *testing.T) *releaseFixture {
	t.Helper()
	fixture := &releaseFixture{t: t}
	fixture.server = httptest.NewServer(http.HandlerFunc(fixture.serveHTTP))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *releaseFixture) checker(t *testing.T) *releasecheck.Checker {
	t.Helper()
	checker, err := releasecheck.New(releasecheck.Config{Client: f.server.Client(), IndexBase: f.server.URL})
	if err != nil {
		t.Fatalf("releasecheck.New() error = %v", err)
	}
	return checker
}

func (f *releaseFixture) addIndexVersion(identity types.ReleaseArtifactIdentity, version string) {
	f.t.Helper()
	now := time.Date(2026, 7, 31, 8, 0, 0, 0, time.UTC)
	if f.index.SchemaVersion == 0 {
		f.index = releasecatalog.Index{SchemaVersion: releasecatalog.IndexSchemaVersionStatic, UpdatedAt: now}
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
			SourceRepository: "https://github.com/eucli-projects/eucli-" + identity.Kind + "-" + identity.ID,
		})
		artifactIndex = len(f.index.Artifacts) - 1
	}
	tag := "v" + version
	fileName, err := releasecatalog.ArchiveName(identity, version)
	if err != nil {
		f.t.Fatalf("ArchiveName() error = %v", err)
	}
	compatibility := &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"}
	f.index.Artifacts[artifactIndex].Versions = append(f.index.Artifacts[artifactIndex].Versions, releasecatalog.IndexVersion{
		Version:        version,
		PublishedAt:    now,
		SourceRevision: "0123456789abcdef0123456789abcdef01234567",
		Compatibility:  compatibility,
		ReleaseNotes:   "发行说明 " + version,
		ReleaseURL:     "https://github.com/eucli-projects/eucli-" + identity.Kind + "-" + identity.ID + "/releases/tag/" + tag,
		Packages: []releasecatalog.IndexPackage{{
			Platform:   types.ReleasePlatformWindowsX64,
			ReleaseTag: tag,
			FileName:   fileName,
			SizeBytes:  123,
			SHA256:     release.SHA256([]byte("archive")),
			URL:        "https://github.com/eucli-projects/eucli-" + identity.Kind + "-" + identity.ID + "/releases/download/" + tag + "/" + fileName,
		}},
	})
}

func (f *releaseFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.URL.Path, "/eucli-projects/eucli-box-series-release/") {
		http.NotFound(w, r)
		return
	}
	f.indexRequests++
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f.index)
}

// writeShelfEntry 在货架根下按「发布物/版本」摆放一份最小可用成品（zip + 清单）。
func writeShelfEntry(t *testing.T, root string, kind string, id string, version string) {
	t.Helper()
	versionDir := filepath.Join(root, id, version)
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir shelf version dir: %v", err)
	}
	archiveName := kind + "-" + id + "_" + version + "_windows-x64.zip"
	archivePath := filepath.Join(versionDir, archiveName)
	writeDemoArchive(t, archivePath)
	size, sha256, err := release.RecordForFile(archivePath)
	if err != nil {
		t.Fatalf("RecordForFile() error = %v", err)
	}
	productPayload := []byte(`{"demo":true}`)
	manifest := types.ReleaseManifest{
		SchemaVersion:  release.ReleaseManifestSchemaVersion,
		Artifact:       types.ReleaseArtifactIdentity{Kind: kind, ID: id},
		Version:        version,
		Platform:       types.ReleasePlatformWindowsX64,
		OfficialSource: "https://github.com/eucli-projects/eucli-box-series-release",
		Compatibility:  &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"},
		Source:         types.ReleaseSourceRecord{Repository: "https://github.com/eucli-projects/eucli-box", Commit: "0123456789abcdef0123456789abcdef01234567", Recorded: true},
		TagName:        "v" + version,
		Archive:        types.ReleaseFileRecord{Name: archiveName, Size: size, SHA256: sha256},
		Files:          []types.ReleaseFileRecord{{Name: "release-product.json", Size: int64(len(productPayload)), SHA256: release.SHA256(productPayload)}},
	}
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal shelf manifest: %v", err)
	}
	manifestPath := filepath.Join(versionDir, strings.TrimSuffix(archiveName, ".zip")+".manifest.json")
	if err := os.WriteFile(manifestPath, payload, 0o644); err != nil {
		t.Fatalf("write shelf manifest: %v", err)
	}
}

func writeDemoArchive(t *testing.T, target string) {
	t.Helper()
	output, err := os.Create(target)
	if err != nil {
		t.Fatalf("create shelf archive: %v", err)
	}
	defer output.Close()
	writer := zip.NewWriter(output)
	entry, err := writer.Create("release-product.json")
	if err != nil {
		t.Fatalf("zip create entry: %v", err)
	}
	if _, err := entry.Write([]byte(`{"demo":true}`)); err != nil {
		t.Fatalf("zip write entry: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
}
