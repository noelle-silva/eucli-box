package localinst

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindRepoRoot(t *testing.T) {
	t.Parallel()

	if _, err := FindRepoRoot(t.TempDir()); err == nil {
		t.Fatal("缺少 go.mod/fw-app.json 时应报错")
	}

	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example\n"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "fw-app.json"), []byte("{}\n"), 0o600)
	got, err := FindRepoRoot(root)
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	want, _ := filepath.Abs(root)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseReadyEndpoint(t *testing.T) {
	t.Parallel()

	line := "2026/12/22 21:00:00 eucli-box v0.1.1 is ready — listening on http://127.0.0.1:43123\n"
	endpoint, ok := ParseReadyEndpoint(line)
	if !ok || endpoint != "http://127.0.0.1:43123" {
		t.Fatalf("ParseReadyEndpoint() = (%q, %t)", endpoint, ok)
	}
	port, ok := parsePortFromEndpoint(endpoint)
	if !ok || port != 43123 {
		t.Fatalf("parsePortFromEndpoint() = (%d, %t)", port, ok)
	}
}

func TestEnsureDirEmptyAndReservePort(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := EnsureDirEmpty(dir); err != nil {
		t.Fatalf("空目录应通过：%v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "leak"), []byte("x"), 0o600)
	if err := EnsureDirEmpty(dir); err == nil {
		t.Fatal("非空目录应报错")
	}

	port, err := ReservePort()
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("ReservePort() = (%d, %v)", port, err)
	}
}

func TestBuildIsolatedEnvAdditions(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	data := filepath.Join(t.TempDir(), "data")
	env := BuildIsolatedEnvAdditions(home, data, "http://127.0.0.1:9999", []string{"FOO=bar"})
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + home,
		"APPDATA=" + home,
		"EUCLI_BOX_DATA_DIR=" + data,
		"EUCLI_BOX_SECRET_KEY_PATH=" + filepath.Join(data, "secret.key"),
		"EUCLI_BOX_RELEASE_INDEX_BASE=http://127.0.0.1:9999",
		"FOO=bar",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("环境变量缺少 %q：\n%s", want, joined)
		}
	}
}
