package legacymigration_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/topics/legacymigration"
	"devtools/eucli-testdata/topics/unrelatedblobs"
	datastorage "eucli-box/src/data-storage-system"
)

func TestV130CleanVariantGeneratesValidPreMigrationData(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out")
	result := runGenerate(t, engine.GenerateRequest{
		OutDir:     outDir,
		Topics:     []string{testTopicName},
		CustomJSON: `{"variant":"v130-clean"}`,
	})
	if len(result.Reports) != 1 || result.Reports[0].Counts["variants"] != 1 {
		t.Fatalf("unexpected reports: %#v", result.Reports)
	}

	dataDir := filepath.Join(outDir, "v130-clean")
	version, exists, err := datastorage.ReadStorageVersion(context.Background(), dataDir)
	if err != nil || !exists || version.Version != "1.3.0" {
		t.Fatalf("v130-clean version = %#v, exists = %v, err = %v", version, exists, err)
	}
	for _, providerID := range []string{"td-legacy-openai", "td-legacy-anthropic"} {
		doc := readJSONObject(t, filepath.Join(dataDir, "providers", providerID, "data.json"))
		if _, hasMode := doc["connectionMode"]; hasMode {
			t.Fatalf("legacy provider %s must omit connectionMode before migration", providerID)
		}
	}
}

func TestHeavyV130TopicGeneratesBootableV130AndUnrelatedFiles(t *testing.T) {
	reg := engine.NewRegistry()
	reg.RegisterTopic(legacymigration.NewHeavyV130())

	outDir := filepath.Join(t.TempDir(), "heavy")
	result, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
		OutDir:     outDir,
		RepoRoot:   testRepoRoot(t),
		Seed:       20261211,
		Topics:     []string{"legacy-v130-heavy"},
		CustomJSON: `{"smallFiles":90,"blobCount":2,"blobSizeBytes":65536,"extraProviders":3,"modelsPerProvider":5}`,
	})
	if err != nil {
		t.Fatalf("GenerateWithRegistry(legacy-v130-heavy) error = %v", err)
	}
	if len(result.Reports) != 1 {
		t.Fatalf("len(Reports) = %d, want 1", len(result.Reports))
	}
	counts := result.Reports[0].Counts
	if counts["legacyProviders"] != 5 || counts["smallFiles"] != 90 || counts["blobs"] != 2 || counts["unrelatedFiles"] != 92 {
		t.Fatalf("unexpected counts: %#v", counts)
	}

	version, exists, err := datastorage.ReadStorageVersion(context.Background(), outDir)
	if err != nil || !exists || version.Version != "1.3.0" {
		t.Fatalf("heavy outDir version = %#v, exists = %v, err = %v", version, exists, err)
	}
	for _, providerID := range []string{"td-legacy-openai", "td-legacy-anthropic", "td-legacy-bulk-001", "td-legacy-bulk-002", "td-legacy-bulk-003"} {
		doc := readJSONObject(t, filepath.Join(outDir, "providers", providerID, "data.json"))
		if _, hasMode := doc["connectionMode"]; hasMode {
			t.Fatalf("legacy provider %s must omit connectionMode", providerID)
		}
	}
	for _, dir := range unrelatedblobs.DefaultDirectories() {
		full := filepath.Join(outDir, filepath.FromSlash(dir))
		if _, err := os.Stat(full); err != nil {
			t.Fatalf("missing unrelated directory %s: %v", dir, err)
		}
	}
}

func TestHeavyV130TopicIsDeterministic(t *testing.T) {
	reg := engine.NewRegistry()
	reg.RegisterTopic(legacymigration.NewHeavyV130())

	dir1 := filepath.Join(t.TempDir(), "first")
	dir2 := filepath.Join(t.TempDir(), "second")
	custom := `{"smallFiles":30,"blobCount":1,"blobSizeBytes":16384}`

	for _, dir := range []string{dir1, dir2} {
		if _, err := engine.GenerateWithRegistry(context.Background(), reg, engine.GenerateRequest{
			OutDir:     dir,
			RepoRoot:   testRepoRoot(t),
			Seed:       8888,
			Topics:     []string{"legacy-v130-heavy"},
			CustomJSON: custom,
		}); err != nil {
			t.Fatalf("generate(%s) error = %v", dir, err)
		}
	}
	if !reflect.DeepEqual(treeContents(t, filepath.Join(dir1, "providers")), treeContents(t, filepath.Join(dir2, "providers"))) {
		t.Fatal("providers output is not deterministic")
	}
	if !reflect.DeepEqual(treeContents(t, filepath.Join(dir1, "uploads")), treeContents(t, filepath.Join(dir2, "uploads"))) {
		t.Fatal("uploads output is not deterministic")
	}
}
