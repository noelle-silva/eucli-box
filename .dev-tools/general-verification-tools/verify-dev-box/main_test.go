package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestBuildRunArgs(t *testing.T) {
	root := filepath.Join("tmp", "repo")
	boxExe := filepath.Join(root, "eucli-box.exe")
	base := []string{
		"run",
		"--repo", root,
		"--profile", "verify",
		"--var", "box_exe=" + boxExe,
		"--var", "key=" + defaultKey,
		"--",
		"go", "-C", filepath.Join(root, ".dev-tools"),
		"test",
		"-tags", "eucli_devbox",
		"-run", "^TestDevBox$",
		"-count=1",
		"-v",
		"./general-verification-tools/verify-dev-box/devboxverify",
	}
	if got := buildRunArgs(options{root: root, key: defaultKey}, boxExe); !reflect.DeepEqual(got, base) {
		t.Fatalf("buildRunArgs() = %q, want %q", got, base)
	}
	withJSON := append([]string{"--json"}, base...)
	if got := buildRunArgs(options{root: root, key: defaultKey, json: true}, boxExe); !reflect.DeepEqual(got, withJSON) {
		t.Fatalf("buildRunArgs(json) = %q, want %q", got, withJSON)
	}
}
