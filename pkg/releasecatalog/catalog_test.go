package releasecatalog

import (
	"testing"

	"eucli-box/pkg/types"
)

func TestLoadSourcesReturnsFixedOfficialSources(t *testing.T) {
	sources, err := LoadSources()
	if err != nil {
		t.Fatalf("LoadSources() error = %v", err)
	}
	if sources.Platform != types.ReleasePlatformWindowsX64 || len(sources.Sources) != 3 {
		t.Fatalf("sources = %#v", sources)
	}
	if sources.SourceRepository != "https://github.com/eucli-projects/eucli-box" {
		t.Fatalf("sourceRepository = %q", sources.SourceRepository)
	}
	for _, kind := range []string{types.ReleaseArtifactKindTool, types.ReleaseArtifactKindPlugin, types.ReleaseArtifactKindProviderPlugin} {
		source, err := sources.SourceFor(kind)
		if err != nil {
			t.Fatalf("SourceFor(%s) error = %v", kind, err)
		}
		if source.Repository != "https://github.com/eucli-projects/eucli-box-series-release" || source.Owner != "eucli-projects" || source.Name != "eucli-box-series-release" || source.Ref != "main" {
			t.Fatalf("source = %#v", source)
		}
	}
	recordRepository, err := sources.RecordRepository()
	if err != nil {
		t.Fatalf("RecordRepository() error = %v", err)
	}
	if recordRepository != sources.SourceRepository {
		t.Fatalf("RecordRepository() = %q", recordRepository)
	}
}

func TestDecodeIndexSchemaVersionTwoCrossRepoAndExtensibleKinds(t *testing.T) {
	payload := []byte(`{
		"schemaVersion": 2,
		"updatedAt": "2026-12-23T12:00:00Z",
		"artifacts": [
			{
				"kind": "tool",
				"id": "context7",
				"sourceRepository": "https://github.com/eucli-projects/eucli-tool-context7",
				"versions": [
					{
						"version": "0.1.0",
						"publishedAt": "2026-12-23T12:00:00Z",
						"sourceRevision": "0123456789abcdef0123456789abcdef01234567",
						"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
						"releaseUrl": "https://github.com/eucli-projects/eucli-tool-context7/releases/tag/v0.1.0",
						"packages": [
							{
								"platform": "windows-x64",
								"releaseTag": "v0.1.0",
								"fileName": "tool-context7_0.1.0_windows-x64.zip",
								"sizeBytes": 4096,
								"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
								"url": "https://github.com/eucli-projects/eucli-tool-context7/releases/download/v0.1.0/tool-context7_0.1.0_windows-x64.zip"
							}
						]
					}
				]
			},
			{
				"kind": "agent",
				"id": "coder-agent",
				"sourceRepository": "https://github.com/eucli-projects/eucli-agent-coder",
				"versions": [
					{
						"version": "1.0.0",
						"publishedAt": "2026-12-23T12:00:00Z",
						"sourceRevision": "fedcba9876543210fedcba9876543210fedcba98",
						"packages": [
							{
								"platform": "any",
								"releaseTag": "v1.0.0",
								"fileName": "coder-agent_1.0.0.tar.gz",
								"sizeBytes": 1024,
								"sha256": "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
								"url": "https://github.com/eucli-projects/eucli-agent-coder/releases/download/v1.0.0/coder-agent_1.0.0.tar.gz"
							}
						]
					}
				]
			}
		]
	}`)
	index, err := DecodeIndex(payload)
	if err != nil {
		t.Fatalf("DecodeIndex() error = %v", err)
	}
	tool, ok := index.ArtifactFor("tool", "context7")
	if !ok || tool.SourceRepository != "https://github.com/eucli-projects/eucli-tool-context7" {
		t.Fatalf("tool artifact = %#v, ok=%v", tool, ok)
	}
	if tool.Versions[0].ReleaseURL != "https://github.com/eucli-projects/eucli-tool-context7/releases/tag/v0.1.0" {
		t.Fatalf("releaseUrl = %q", tool.Versions[0].ReleaseURL)
	}
	agent, ok := index.ArtifactFor("agent", "coder-agent")
	if !ok || len(agent.Versions) != 1 {
		t.Fatalf("future agent artifact = %#v, ok=%v", agent, ok)
	}
}

func TestDecodeIndexRejectsInvalidKindAndStrictToolFacts(t *testing.T) {
	badKind := []byte(`{
		"schemaVersion": 2,
		"updatedAt": "2026-12-23T12:00:00Z",
		"artifacts": [{
			"kind": "../evil",
			"id": "demo",
			"versions": [{
				"version": "0.1.0",
				"publishedAt": "2026-12-23T12:00:00Z",
				"packages": [{
					"platform": "windows-x64",
					"fileName": "demo.zip",
					"sizeBytes": 10,
					"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					"url": "https://github.com/eucli-projects/demo/releases/download/v0.1.0/demo.zip"
				}]
			}]
		}]
	}`)
	if _, err := DecodeIndex(badKind); err == nil {
		t.Fatal("DecodeIndex() with unsafe kind error = nil")
	}

	toolMissingCompat := []byte(`{
		"schemaVersion": 2,
		"updatedAt": "2026-12-23T12:00:00Z",
		"artifacts": [{
			"kind": "tool",
			"id": "demo",
			"versions": [{
				"version": "0.1.0",
				"publishedAt": "2026-12-23T12:00:00Z",
				"packages": [{
					"platform": "windows-x64",
					"fileName": "tool-demo_0.1.0_windows-x64.zip",
					"sizeBytes": 10,
					"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					"url": "https://github.com/eucli-projects/demo/releases/download/v0.1.0/tool-demo_0.1.0_windows-x64.zip"
				}]
			}]
		}]
	}`)
	if _, err := DecodeIndex(toolMissingCompat); err == nil {
		t.Fatal("DecodeIndex() tool missing compatibility error = nil")
	}
}

func TestTagNameKeepsIndependentArtifactIdentity(t *testing.T) {
	tests := []struct {
		identity types.ReleaseArtifactIdentity
		want     string
	}{
		{identity: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"}, want: "context7/v0.1.0"},
		{identity: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: "time-plugin"}, want: "time-plugin/v0.1.0"},
	}
	for _, test := range tests {
		got, err := TagName(test.identity, "0.1.0")
		if err != nil {
			t.Fatalf("TagName(%#v) error = %v", test.identity, err)
		}
		if got != test.want {
			t.Fatalf("TagName(%#v) = %q, want %q", test.identity, got, test.want)
		}
	}
}
