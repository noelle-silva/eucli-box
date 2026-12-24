package toolcalling

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

func (f *toolOperationFixture) makeToolCandidateWithCapabilities(
	id string,
	version string,
	packageCapabilities []types.ToolCapability,
	indexDeclared bool,
	indexCapabilities []types.ToolCapability,
) {
	f.t.Helper()
	exe := buildTool(f.t, probeToolSource)
	binaryPayload, err := os.ReadFile(exe)
	if err != nil {
		f.t.Fatalf("read binary: %v", err)
	}
	contentDir := f.t.TempDir()
	binaryName := id
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.ToSlash(filepath.Join("binary", runtime.GOOS+"-"+runtime.GOARCH, binaryName))
	definition := types.ToolDefinition{
		ID:                    id,
		Name:                  "Demo " + id,
		Description:           "demo tool",
		Version:               version,
		EucliBoxCompatibility: types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"},
		DefaultInvocationMode: types.ToolInvocationModeSync,
		Type:                  "local",
		Capabilities:          packageCapabilities,
		BodyDirectory:         ".",
		Binaries:              []types.ToolBinary{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Path: binaryPath}},
	}
	definitionPayload, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		f.t.Fatalf("marshal definition: %v", err)
	}
	files := map[string][]byte{
		"definition.json": definitionPayload,
		binaryPath:        binaryPayload,
		"README.md":       []byte("# " + id + "\n"),
		"changelog.json":  []byte("{\"schemaVersion\":1,\"entries\":[{\"version\":\"" + version + "\",\"changes\":[\"测试版本。\"]}]}\n"),
	}
	for name, payload := range files {
		path := filepath.Join(contentDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, payload, 0o644); err != nil {
			f.t.Fatalf("write %s: %v", path, err)
		}
	}
	product := types.ReleaseProductRecord{
		SchemaVersion:  release.ReleaseManifestSchemaVersion,
		Artifact:       types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: id},
		Version:        version,
		Platform:       types.ReleasePlatformWindowsX64,
		OfficialSource: "https://github.com/eucli-projects/eucli-box-series-release",
		Compatibility:  &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"},
		Source:         types.ReleaseSourceRecord{Repository: "https://github.com/eucli-projects/eucli-box", Commit: "0123456789abcdef0123456789abcdef01234567", Recorded: true},
	}
	productPayload, err := json.MarshalIndent(product, "", "  ")
	if err != nil {
		f.t.Fatalf("marshal product: %v", err)
	}
	if err := os.WriteFile(filepath.Join(contentDir, "release-product.json"), productPayload, 0o644); err != nil {
		f.t.Fatalf("write product: %v", err)
	}
	archive := zipBytes(f.t, contentDir)
	f.mu.Lock()
	f.archives[id] = archive
	f.mu.Unlock()
	f.candidates.candidates[id] = &releasecheck.ReleaseCandidate{
		Artifact:             product.Artifact,
		Version:              product.Version,
		SourceRevision:       product.Source.Commit,
		SourceRepository:     product.Source.Repository,
		Compatibility:        product.Compatibility,
		CapabilitiesDeclared: indexDeclared,
		Capabilities:         indexCapabilities,
		ReleaseNotes:         "release notes " + version,
		Source:               types.ReleaseSourceRef{Name: types.ReleaseSourceOfficialName, Kind: types.ReleaseSourceKindGithub, Repository: product.OfficialSource},
		ArchiveURL:           f.server.URL + "/archive/" + id,
		SizeBytes:            int64(len(archive)),
		SHA256:               release.SHA256(archive),
	}
}

func TestInstallToolVerifiesIndexCapabilitiesAndDefaultsAllEnabled(t *testing.T) {
	fixture := newToolOperationFixture(t)
	caps := []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspace, Access: types.ToolCapabilityAccessRead, Name: "工作区路径"},
		{ID: types.ToolCapabilitySessionAttachments, Access: types.ToolCapabilityAccessWrite, Name: "写入会话图片"},
	}
	fixture.makeToolCandidateWithCapabilities("cap-demo", "0.1.0", caps, true, types.DecorateToolCapabilities(caps))

	state := fixture.installToolAndWait(t, "cap-demo")
	if state.Status != types.ArtifactStatusActive {
		t.Fatalf("install state = %#v, want active", state)
	}
	loaded := fixture.loadedTool(t, "cap-demo")
	wsKey := types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspace, types.ToolCapabilityAccessRead)
	attKey := types.ToolCapabilityGrantKey(types.ToolCapabilitySessionAttachments, types.ToolCapabilityAccessWrite)
	if !loaded.CapabilityGrants[wsKey] || !loaded.CapabilityGrants[attKey] {
		t.Fatalf("freshly installed tool must enable all declared capabilities by default, got %#v", loaded.CapabilityGrants)
	}
}

func TestInstallToolRejectsPackageCapabilitiesMismatchAgainstIndex(t *testing.T) {
	fixture := newToolOperationFixture(t)
	packageCaps := []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspace, Access: types.ToolCapabilityAccessRead, Name: "工作区路径"},
		{ID: types.ToolCapabilitySessionMessage, Access: types.ToolCapabilityAccessWrite, Name: "发送会话消息"},
	}
	indexCaps := []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspace, Access: types.ToolCapabilityAccessRead, Name: "工作区路径"},
	}
	fixture.makeToolCandidateWithCapabilities("tampered-cap", "0.1.0", packageCaps, true, types.DecorateToolCapabilities(indexCaps))

	state := fixture.installToolAndWait(t, "tampered-cap")
	if state.Status != types.ArtifactStatusFailed || state.Error.Code != types.ArtifactErrorPackageInvalid {
		t.Fatalf("tampered package must fail with ARTIFACT_PACKAGE_INVALID, got %#v", state)
	}
	if !strings.Contains(state.Error.Message, "能力") {
		t.Fatalf("error message should explain capability mismatch, got %q", state.Error.Message)
	}
	if _, err := fixture.system.LoadTool(context.Background(), "tampered-cap"); err == nil {
		t.Fatal("tampered tool must not be activated")
	}
}

func TestInstallToolAllowsLegacyIndexWithoutDeclaredCapabilities(t *testing.T) {
	fixture := newToolOperationFixture(t)
	packageCaps := []types.ToolCapability{
		{ID: types.ToolCapabilityWorkspace, Access: types.ToolCapabilityAccessRead, Name: "工作区路径"},
	}
	fixture.makeToolCandidateWithCapabilities("legacy-cap", "0.1.0", packageCaps, false, nil)

	state := fixture.installToolAndWait(t, "legacy-cap")
	if state.Status != types.ArtifactStatusActive {
		t.Fatalf("legacy index install state = %#v, want active", state)
	}
	loaded := fixture.loadedTool(t, "legacy-cap")
	wsKey := types.ToolCapabilityGrantKey(types.ToolCapabilityWorkspace, types.ToolCapabilityAccessRead)
	if !loaded.CapabilityGrants[wsKey] {
		t.Fatalf("legacy-installed tool must also default to enabled, got %#v", loaded.CapabilityGrants)
	}
}
