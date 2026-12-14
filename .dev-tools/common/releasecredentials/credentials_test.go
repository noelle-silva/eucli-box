package releasecredentials

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-box/pkg/types"
)

func TestLoadSelectsCredentialByReleaseKind(t *testing.T) {
	root := t.TempDir()
	writeCredentials(t, root, strings.Join([]string{
		"EUCLI_TOOLS_GITHUB_TOKEN=tool-token",
		"EUCLI_PLUGINS_GITHUB_TOKEN=plugin-token",
	}, "\n")+"\n")
	credentials, err := Load(root)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	tests := map[string]string{
		types.ReleaseArtifactKindTool:   "tool-token",
		types.ReleaseArtifactKindPlugin: "plugin-token",
	}
	for kind, want := range tests {
		got, err := credentials.TokenFor(kind)
		if err != nil || got != want {
			t.Fatalf("TokenFor(%q) = %q, %v; want %q", kind, got, err, want)
		}
	}
	if _, err := credentials.TokenFor(types.ReleaseArtifactKindBox); err == nil {
		t.Fatal("TokenFor(eucli-box) error = nil")
	}
}

func TestLoadRejectsUnknownAndDuplicateFields(t *testing.T) {
	for name, content := range map[string]string{
		"unknown":   "EUCLI_TOOLS_GITHUB_TOKEN=b\nEUCLI_PLUGINS_GITHUB_TOKEN=c\nEUCLI_BOX_GITHUB_TOKEN=x\n",
		"duplicate": "EUCLI_TOOLS_GITHUB_TOKEN=c\nEUCLI_TOOLS_GITHUB_TOKEN=d\nEUCLI_PLUGINS_GITHUB_TOKEN=e\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeCredentials(t, root, content)
			if _, err := Load(root); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestTokenForRejectsEmptyCredentialWithoutExposingOthers(t *testing.T) {
	root := t.TempDir()
	writeCredentials(t, root, "EUCLI_TOOLS_GITHUB_TOKEN=\nEUCLI_PLUGINS_GITHUB_TOKEN=private-plugin-token\n")
	credentials, err := Load(root)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	_, err = credentials.TokenFor(types.ReleaseArtifactKindTool)
	if err == nil || strings.Contains(err.Error(), "private-") {
		t.Fatalf("TokenFor() error = %v", err)
	}
}

func writeCredentials(t *testing.T, root string, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create credentials directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
}

func TestResolveModeDefaultEnvAndExplicitPrecedence(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	mode, err := ResolveMode("", emptyEnv)
	if err != nil || mode != AuthModeGH {
		t.Fatalf("default ResolveMode = %q, %v; want %q", mode, err, AuthModeGH)
	}

	envFileOnly := func(key string) string {
		if key == EnvAuthMode {
			return AuthModeEnvFile
		}
		return ""
	}
	mode, err = ResolveMode("", envFileOnly)
	if err != nil || mode != AuthModeEnvFile {
		t.Fatalf("env ResolveMode = %q, %v; want %q", mode, err, AuthModeEnvFile)
	}

	// Explicit option overrides environment variable.
	mode, err = ResolveMode(AuthModeGH, envFileOnly)
	if err != nil || mode != AuthModeGH {
		t.Fatalf("explicit override ResolveMode = %q, %v; want %q", mode, err, AuthModeGH)
	}

	if _, err := ResolveMode("unknown-mode", emptyEnv); err == nil {
		t.Fatal("expected error for unknown explicit auth mode")
	}
	badEnv := func(key string) string {
		if key == EnvAuthMode {
			return "bogus"
		}
		return ""
	}
	if _, err := ResolveMode("", badEnv); err == nil {
		t.Fatal("expected error for unknown env auth mode")
	}
}

func TestLoadWithOptionsUsesGHByDefaultAndValidatesKind(t *testing.T) {
	t.Setenv(EnvAuthMode, "")
	called := 0
	creds, err := loadWithDeps(context.Background(), Options{RepositoryRoot: t.TempDir()}, loadDeps{
		getenv: os.Getenv,
		runGHToken: func(_ context.Context, _ string) (string, error) {
			called++
			return "gho_example_token_123\r\n", nil
		},
	})
	if err != nil {
		t.Fatalf("loadWithDeps(gh default) error = %v", err)
	}
	if called != 1 {
		t.Fatalf("gh runner calls = %d, want 1", called)
	}
	for _, kind := range []string{types.ReleaseArtifactKindTool, types.ReleaseArtifactKindPlugin} {
		got, err := creds.TokenFor(kind)
		if err != nil || got != "gho_example_token_123" {
			t.Fatalf("TokenFor(%q) = %q, %v; want gho_example_token_123", kind, got, err)
		}
	}
	if _, err := creds.TokenFor(types.ReleaseArtifactKindBox); err == nil {
		t.Fatal("TokenFor(eucli-box) must still fail in gh mode")
	}
}

func TestLoadWithOptionsGHFailureDoesNotSilentlyFallbackToEnvFile(t *testing.T) {
	t.Setenv(EnvAuthMode, "")
	root := t.TempDir()
	// Even when github.env exists on disk, gh mode failure must surface clearly instead of silent fallback.
	writeCredentials(t, root, "EUCLI_TOOLS_GITHUB_TOKEN=file-tool-token\nEUCLI_PLUGINS_GITHUB_TOKEN=file-plugin-token\n")

	_, err := loadWithDeps(context.Background(), Options{RepositoryRoot: root, AuthMode: AuthModeGH}, loadDeps{
		getenv: os.Getenv,
		runGHToken: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("not logged into any GitHub hosts")
		},
	})
	if err == nil {
		t.Fatal("expected error when gh auth token fails")
	}
	if !strings.Contains(err.Error(), AuthModeEnvFile) {
		t.Fatalf("error should explain how to switch to %s, got: %v", AuthModeEnvFile, err)
	}
	if strings.Contains(err.Error(), "file-tool-token") {
		t.Fatalf("error leaked unrelated token: %v", err)
	}
}

func TestLoadWithOptionsGHRejectsEmptyOrMalformedToken(t *testing.T) {
	t.Setenv(EnvAuthMode, "")
	for _, raw := range []string{"", "   \n", "token with spaces\n"} {
		_, err := loadWithDeps(context.Background(), Options{RepositoryRoot: t.TempDir(), AuthMode: AuthModeGH}, loadDeps{
			getenv: os.Getenv,
			runGHToken: func(_ context.Context, _ string) (string, error) {
				return raw, nil
			},
		})
		if err == nil {
			t.Fatalf("expected error for malformed gh token %q", raw)
		}
	}
}

func TestLoadWithOptionsEnvFileModeSkipsGHAndReadsLocalFile(t *testing.T) {
	t.Setenv(EnvAuthMode, "")
	root := t.TempDir()
	writeCredentials(t, root, "EUCLI_TOOLS_GITHUB_TOKEN=tool-from-file\nEUCLI_PLUGINS_GITHUB_TOKEN=plugin-from-file\n")

	ghCalled := false
	creds, err := loadWithDeps(context.Background(), Options{RepositoryRoot: root, AuthMode: AuthModeEnvFile}, loadDeps{
		getenv: os.Getenv,
		runGHToken: func(_ context.Context, _ string) (string, error) {
			ghCalled = true
			return "should-not-be-called", nil
		},
	})
	if err != nil {
		t.Fatalf("env-file mode error = %v", err)
	}
	if ghCalled {
		t.Fatal("env-file mode must not invoke gh CLI")
	}
	got, err := creds.TokenFor(types.ReleaseArtifactKindTool)
	if err != nil || got != "tool-from-file" {
		t.Fatalf("TokenFor(tool) = %q, %v; want tool-from-file", got, err)
	}
}
