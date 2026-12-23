package main

import (
	"testing"

	"eucli-box/pkg/workspace"
)

func TestBoxArchiveName(t *testing.T) {
	got := boxArchiveName("0.1.2")
	want := "eucli-box_0.1.2_windows-x64.zip"
	if got != want {
		t.Fatalf("boxArchiveName() = %q, want %q", got, want)
	}
}

func TestForbiddenPackagePathRejectsSensitiveEntries(t *testing.T) {
	for _, name := range []string{
		".git/config",
		workspace.WorkspaceDirectory + "/state.json",
		".env.production",
		"private.key",
		"data/app.db",
		"cache/state.bin",
		"settings/config.json",
		"secrets/token.txt",
		"credentials/user.json",
	} {
		if !forbiddenPackagePath(name) {
			t.Fatalf("sensitive path was accepted: %s", name)
		}
	}
	for _, name := range []string{"eucli-box.exe", "README.md", "changelog.json"} {
		if forbiddenPackagePath(name) {
			t.Fatalf("valid file was rejected: %s", name)
		}
	}
}
