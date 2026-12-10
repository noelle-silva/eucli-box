package engine

import (
	"reflect"
	"testing"
)

func TestManifestRoundTrip(t *testing.T) {
	outDir := t.TempDir()
	original := Manifest{
		Tool:          ToolName,
		SchemaVersion: manifestSchema,
		DataVersion:   "1.0.0",
		Batches: []ManifestBatch{{
			BatchIndex:  1,
			BatchPrefix: "b001",
			Mode:        string(WriteModeFresh),
			Seed:        20261211,
			Preset:      "minimal",
			Topics:      []string{"base"},
			Counts:      map[string]int{"providers": 1},
		}},
		BaseEntities: BaseEntities{
			ProviderID:   "p",
			ModelID:      "m",
			ModelGroupID: "g",
			RoleID:       "r",
			AccessKeyID:  "k",
		},
	}
	if err := WriteManifest(outDir, original); err != nil {
		t.Fatalf("WriteManifest() error = %v", err)
	}
	loaded, found, err := ReadManifest(outDir)
	if err != nil {
		t.Fatalf("ReadManifest() error = %v", err)
	}
	if !found {
		t.Fatal("批次清单未找到")
	}
	if !reflect.DeepEqual(loaded, original) {
		t.Fatalf("loaded = %#v, want %#v", loaded, original)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestReadManifestMissingIsNotError(t *testing.T) {
	_, found, err := ReadManifest(t.TempDir())
	if err != nil {
		t.Fatalf("ReadManifest() error = %v", err)
	}
	if found {
		t.Fatal("空目录不应找到批次清单")
	}
}

func TestManifestValidateRejectsForeignTool(t *testing.T) {
	manifest := Manifest{
		Tool:          "other",
		SchemaVersion: manifestSchema,
		DataVersion:   "1.0.0",
		Batches:       []ManifestBatch{{BatchIndex: 1}},
	}
	if err := manifest.Validate(); err == nil {
		t.Fatal("外来 tool 期望校验失败")
	}
}
