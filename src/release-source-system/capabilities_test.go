package releasesourcesystem

import (
	"context"
	"testing"
	"time"

	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

type stubCandidateLister struct {
	records []releasecheck.CandidateRecord
}

func (s stubCandidateLister) ListCandidates(_ context.Context, _ string) ([]releasecheck.CandidateRecord, error) {
	return s.records, nil
}

type stubToolSystem struct{}

func (stubToolSystem) ListTools(_ context.Context) ([]types.ToolSummary, error) { return nil, nil }

type stubPluginSystem struct{}

func (stubPluginSystem) ListPlugins(_ context.Context) ([]types.SystemPluginSummary, error) {
	return nil, nil
}

func TestListCandidatesPropagatesDecoratedToolCapabilitiesAndLegacyState(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	compat := &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"}
	lister := stubCandidateLister{
		records: []releasecheck.CandidateRecord{
			{
				Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "ai-image"},
				Candidate: &releasecheck.ReleaseCandidate{
					Artifact:             types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "ai-image"},
					Version:              "0.2.0",
					PublishedAt:          now,
					Compatibility:        compat,
					CapabilitiesDeclared: true,
					Capabilities: types.DecorateToolCapabilities([]types.ToolCapability{
						{ID: types.ToolCapabilitySessionAttachments, Access: types.ToolCapabilityAccessWrite, Name: "写入会话图片"},
					}),
				},
			},
			{
				Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
				Candidate: &releasecheck.ReleaseCandidate{
					Artifact:             types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
					Version:              "0.2.0",
					PublishedAt:          now,
					Compatibility:        compat,
					CapabilitiesDeclared: true,
					Capabilities:         []types.ToolCapability{},
				},
			},
			{
				Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "legacy-tool"},
				Candidate: &releasecheck.ReleaseCandidate{
					Artifact:             types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "legacy-tool"},
					Version:              "0.1.0",
					PublishedAt:          now,
					Compatibility:        compat,
					CapabilitiesDeclared: false,
				},
			},
		},
	}

	sys, err := NewSystemWithChecker(Config{BoxVersion: "0.1.37"}, lister, stubToolSystem{}, stubPluginSystem{})
	if err != nil {
		t.Fatalf("NewSystemWithChecker() error = %v", err)
	}
	list, err := sys.ListCandidates(context.Background(), types.ReleaseArtifactKindTool)
	if err != nil {
		t.Fatalf("ListCandidates() error = %v", err)
	}
	byID := map[string]types.ArtifactReleaseCandidate{}
	for _, item := range list.Candidates {
		byID[item.Artifact.ID] = item
	}

	ai := byID["ai-image"]
	if !ai.CapabilitiesDeclared || len(ai.Capabilities) != 1 || !ai.Capabilities[0].GrantRequired || ai.Capabilities[0].Domain != types.ToolCapabilityDomainSessionAttachments {
		t.Fatalf("ai-image candidate = %#v", ai)
	}
	c7 := byID["context7"]
	if !c7.CapabilitiesDeclared || len(c7.Capabilities) != 0 {
		t.Fatalf("context7 candidate = %#v", c7)
	}
	legacy := byID["legacy-tool"]
	if legacy.CapabilitiesDeclared || len(legacy.Capabilities) != 0 {
		t.Fatalf("legacy candidate = %#v", legacy)
	}
}
