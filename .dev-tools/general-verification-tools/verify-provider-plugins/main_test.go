package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devtools/common/localinst"
	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

func writeRepoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "fw-app.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("write fw-app.json: %v", err)
	}
	return root
}

func TestParseOptions(t *testing.T) {
	root := writeRepoFixture(t)
	opts, err := parseOptions([]string{"-root", root})
	if err != nil {
		t.Fatalf("parseOptions() error = %v", err)
	}
	if opts.root != root {
		t.Fatalf("root = %q, want %q", opts.root, root)
	}
	if _, err := parseOptions([]string{"-root", root, "extra"}); err == nil {
		t.Fatal("expected positional argument to fail")
	}
	if _, err := parseOptions([]string{"-root", t.TempDir()}); err == nil {
		t.Fatal("expected missing repo marker to fail")
	}
}

func TestParseSSEEvents(t *testing.T) {
	raw := []byte(
		"event: content_block_delta\ndata: {\"delta\":{\"text\":\"hello \"}}\n\n" +
			"event: content_block_delta\ndata: {\"delta\":{\"text\":\"world\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	)
	events, err := parseSSEEvents(raw)
	if err != nil {
		t.Fatalf("parseSSEEvents() error = %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("len(events) = %d, want 3", len(events))
	}
	if events[0].Name != "content_block_delta" || !strings.Contains(events[0].Data, "hello ") {
		t.Fatalf("unexpected first event: %#v", events[0])
	}
	if events[2].Name != "message_stop" {
		t.Fatalf("unexpected last event: %#v", events[2])
	}
	if _, err := parseSSEEvents([]byte("")); err == nil {
		t.Fatal("expected empty SSE stream to fail")
	}
}

func TestBuildMockPluginArchivePassesReleaseValidation(t *testing.T) {
	repoRoot, err := localinst.FindRepoRoot(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	workDir := t.TempDir()
	archivePath, err := buildMockPluginArchive(context.Background(), repoRoot, workDir)
	if err != nil {
		t.Fatalf("buildMockPluginArchive() error = %v", err)
	}

	extracted := filepath.Join(workDir, "extracted")
	if err := release.ExtractArchive(release.ExtractArchiveOptions{
		ArchivePath: archivePath,
		TargetDir:   extracted,
	}); err != nil {
		t.Fatalf("ExtractArchive() error = %v", err)
	}
	validated, err := release.ValidatePackageDirectory(release.ValidatePackageDirectoryOptions{
		Directory: extracted,
		Kind:      types.ReleaseArtifactKindProviderPlugin,
	})
	if err != nil {
		t.Fatalf("ValidatePackageDirectory() error = %v", err)
	}
	if validated.Artifact.ID != mockPluginID || validated.Version != mockPluginVersion {
		t.Fatalf("unexpected validated package: %#v", validated)
	}
}
