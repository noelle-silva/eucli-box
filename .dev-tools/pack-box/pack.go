package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"devtools/common/releaseops"
	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

// PackBoxOptions 是业务端本体简版打包的输入事实：只给出仓库根与工作/输出区。
type PackBoxOptions struct {
	Root       string
	WorkRoot   string
	OutputRoot string
}

// PackResult 汇总本次本体打包产物路径与压缩包元信息，供 FastWindow 动作协议直接读取。
type PackResult struct {
	Manifest    types.ReleaseManifest
	ArchivePath string
	OutputDir   string
	WorkDir     string
}

// PackBox 把当前源码的业务端本体构建成一个可直接分发的压缩包：
// 编译可执行程序、随包中文文档，打成 ZIP 即完成。
func PackBox(ctx context.Context, options PackBoxOptions) (PackResult, error) {
	if ctx == nil {
		return PackResult{}, fmt.Errorf("打包上下文不能为空")
	}
	root, err := cleanExistingDirectory(options.Root, "仓库根目录")
	if err != nil {
		return PackResult{}, err
	}
	artifact, err := releaseops.Resolve(root, string(releaseops.KindBox))
	if err != nil {
		return PackResult{}, err
	}
	if err := releaseops.CheckDevelopment(artifact); err != nil {
		return PackResult{}, fmt.Errorf("本体打包检查失败：%w", err)
	}
	workRoot, outputRoot, err := resolveRoots(options.WorkRoot, options.OutputRoot)
	if err != nil {
		return PackResult{}, err
	}
	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return PackResult{}, fmt.Errorf("建立打包工作区失败：%w", err)
	}
	workDir, err := os.MkdirTemp(workRoot, "pack-")
	if err != nil {
		return PackResult{}, fmt.Errorf("建立本次打包目录失败：%w", err)
	}
	assembledDir := filepath.Join(workDir, "assembled")
	if err := os.MkdirAll(assembledDir, 0o755); err != nil {
		return PackResult{}, err
	}
	if err := buildGoBinary(ctx, root, workDir, "./cmd/eucli-box", filepath.Join(assembledDir, "eucli-box.exe")); err != nil {
		return PackResult{}, err
	}
	if err := copyFile(artifact.READMEPath, filepath.Join(assembledDir, "README.md")); err != nil {
		return PackResult{}, err
	}
	if err := copyFile(artifact.ChangelogPath, filepath.Join(assembledDir, releaseops.ChangelogFileName)); err != nil {
		return PackResult{}, err
	}
	if err := validatePackageFiles(assembledDir); err != nil {
		return PackResult{}, err
	}
	if err := requireRegularFile(assembledDir, "eucli-box.exe"); err != nil {
		return PackResult{}, err
	}
	archiveName := boxArchiveName(artifact.Version)
	archivePath := filepath.Join(workDir, archiveName)
	if err := createZip(assembledDir, archivePath); err != nil {
		return PackResult{}, err
	}
	archiveRecord, err := recordForFile(archivePath, archiveName)
	if err != nil {
		return PackResult{}, err
	}
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindBox, ID: types.ReleaseArtifactKindBox}
	outputDir := filepath.Join(outputRoot, identity.ID, artifact.Version)
	if err := publishOutputDirectory(outputDir, []string{archivePath}); err != nil {
		return PackResult{}, err
	}
	return PackResult{
		Manifest: types.ReleaseManifest{
			SchemaVersion: release.ReleaseManifestSchemaVersion,
			Artifact:      identity,
			Version:       artifact.Version,
			Platform:      types.ReleasePlatformWindowsX64,
			Archive:       archiveRecord,
		},
		ArchivePath: filepath.Join(outputDir, archiveName),
		OutputDir:   outputDir,
		WorkDir:     workDir,
	}, nil
}

// boxArchiveName 是业务端本体压缩包的固定命名。
func boxArchiveName(version string) string {
	return fmt.Sprintf("%s_%s_%s.zip", types.ReleaseArtifactKindBox, strings.TrimSpace(version), types.ReleasePlatformWindowsX64)
}

func buildGoBinary(ctx context.Context, root string, workDir string, packagePath string, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", target, packagePath)
	cmd.Dir = root
	cmd.Env = buildEnvironment(os.Environ(), filepath.Join(workDir, "go"))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("编译 %s 失败：%w\n%s", packagePath, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func buildEnvironment(base []string, root string) []string {
	values := map[string]string{
		"CGO_ENABLED": "0",
		"GOOS":        "windows",
		"GOARCH":      "amd64",
		"GOCACHE":     filepath.Join(root, "cache"),
		"GOTMPDIR":    filepath.Join(root, "temp"),
	}
	for _, path := range []string{values["GOCACHE"], values["GOTMPDIR"]} {
		_ = os.MkdirAll(path, 0o755)
	}
	result := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if ok {
			if _, replaced := values[strings.ToUpper(key)]; replaced {
				continue
			}
		}
		result = append(result, item)
	}
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}
