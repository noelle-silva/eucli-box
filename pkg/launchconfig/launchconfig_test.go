package launchconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromDirMissingReturnsEmpty(t *testing.T) {
	cfg, err := LoadFromDir(t.TempDir())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Instance != "" || cfg.DataDir != "" || cfg.Port != nil {
		t.Fatalf("expected empty config, got %+v", cfg)
	}
}

func TestLoadFromDirValidConfig(t *testing.T) {
	dir := t.TempDir()
	dataRoot := filepath.Join(dir, "inst-a")
	payload, err := json.Marshal(map[string]any{
		"instance": "012-fix",
		"dataDir":  dataRoot,
		"port":     20865,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Instance != "012-fix" || cfg.DataDir != filepath.Clean(dataRoot) || cfg.Port == nil || *cfg.Port != 20865 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParseRejectsInvalidValues(t *testing.T) {
	cases := []string{
		`{"instance":""}`,
		`{"instance":"../prod"}`,
		`{"dataDir":"relative/path"}`,
		`{"port":0}`,
		`{"port":70000}`,
		`{"unknown":1}`,
		`not json`,
	}
	for _, tc := range cases {
		if _, err := Parse([]byte(tc)); err == nil {
			t.Fatalf("expected error for %s", tc)
		}
	}
}
