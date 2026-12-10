package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindRepoRootAndLoadDataVersion(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	releasePath := filepath.Join(repoRoot, filepath.FromSlash(releaseRelativePath))
	if _, err := os.Stat(releasePath); err != nil {
		t.Fatalf("release.json 不存在：%v", err)
	}
	dataVersion, err := LoadDataVersion(repoRoot)
	if err != nil {
		t.Fatalf("LoadDataVersion() error = %v", err)
	}
	if dataVersion == "" {
		t.Fatal("dataVersion 不能为空")
	}
}

func TestResolveSafeOutDirRejectsProtectedPaths(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir() error = %v", err)
	}
	volumeRoot := filepath.VolumeName(repoRoot) + string(filepath.Separator)
	cases := map[string]string{
		"仓库根":       repoRoot,
		"仓库产品目录":    filepath.Join(repoRoot, "data"),
		"当前工作目录":    cwd,
		"用户主目录":     home,
		"文件系统根":     volumeRoot,
		"仓库根上级目录":   filepath.Dir(repoRoot),
		"仓库更深层产品目录": filepath.Join(repoRoot, "src", "nested"),
	}
	for label, outDir := range cases {
		if _, err := ResolveSafeOutDir(outDir, repoRoot); err == nil {
			t.Fatalf("%s（%s）期望被拒绝", label, outDir)
		}
	}
}

func TestResolveSafeOutDirRejectsEmpty(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	if _, err := ResolveSafeOutDir("   ", repoRoot); err == nil {
		t.Fatal("空输出目录期望被拒绝")
	}
}

func TestResolveSafeOutDirAllowsTempSubdirectory(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	outDir := filepath.Join(t.TempDir(), "eucli-testdata-out")
	resolved, err := ResolveSafeOutDir(outDir, repoRoot)
	if err != nil {
		t.Fatalf("ResolveSafeOutDir() error = %v", err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("resolved = %s, want absolute", resolved)
	}
}
