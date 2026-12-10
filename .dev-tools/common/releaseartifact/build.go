package releaseartifact

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"devtools/common/artifactdiscovery"
	"devtools/common/releaseasset"
	"devtools/common/releaseops"
	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecatalog"
	"eucli-box/pkg/types"
	"eucli-box/pkg/workspace"
)

type BuildOptions struct {
	Root         string
	Target       string
	WorkRoot     string
	OutputRoot   string
	EvidenceRoot string
	AssetRoot    string
	// VersionOverride 非空表示开发构建：按给定版本号（四段开发版本或三段版本）
	// 制作成品，允许源码未完全记录，同版本再次构建直接覆盖旧成品。
	VersionOverride string
	// ShelfLayout 为 true 时成品目录直接以发布物 ID 命名（货架形态）：
	// 输出根即某类货架根，成品落在 <输出根>/<id>/<版本>/。
	ShelfLayout bool
}

type BuildResult struct {
	Manifest     types.ReleaseManifest
	ArchivePath  string
	ManifestPath string
	NotesPath    string
	OutputDir    string
	WorkDir      string
}

func Build(ctx context.Context, options BuildOptions) (BuildResult, error) {
	if ctx == nil {
		return BuildResult{}, fmt.Errorf("制作上下文不能为空")
	}
	root, err := cleanExistingDirectory(options.Root, "仓库根目录")
	if err != nil {
		return BuildResult{}, err
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return BuildResult{}, fmt.Errorf("本期正式成品只能在 Windows x64 环境制作")
	}
	sources, err := releasecatalog.LoadSources()
	if err != nil {
		return BuildResult{}, err
	}
	target, err := resolveBuildTarget(ctx, root, sources, options)
	if err != nil {
		return BuildResult{}, err
	}
	session := &buildSession{root: root, options: options, target: target}
	if err := session.prepareWorkspace(ctx); err != nil {
		return session.result, err
	}
	artifacts, err := session.buildPackage(ctx)
	if err != nil {
		return session.result, err
	}
	outputDir, err := session.verifyAndPublish(ctx, artifacts)
	if err != nil {
		return session.result, err
	}
	return session.finish(artifacts, outputDir), nil
}

// buildTarget 汇总一次制作的目标身份、源码事实与归档命名，供各阶段共享。
type buildTarget struct {
	devBuild        bool
	identity        types.ReleaseArtifactIdentity
	artifact        releaseops.Artifact
	artifactVersion string
	officialSource  types.OfficialReleaseSource
	sourceState     sourceState
	tagName         string
	archiveName     string
}

// buildSession 携带一次成品制作的工作目录、输出根与外部附带内容准备结果。
type buildSession struct {
	root       string
	options    BuildOptions
	target     buildTarget
	workDir    string
	outputRoot string
	assetRoots map[string]string
	result     BuildResult
}

// packageArtifacts 记录成品包在本次制作目录内的产物与发行清单。
type packageArtifacts struct {
	archivePath  string
	manifestPath string
	notesPath    string
	manifest     types.ReleaseManifest
}

// resolveBuildTarget 解析制作目标与源码事实：能构建什么由仓库里存在的东西决定。
func resolveBuildTarget(ctx context.Context, root string, sources releasecatalog.Sources, options BuildOptions) (buildTarget, error) {
	devBuild := strings.TrimSpace(options.VersionOverride) != ""
	identity, err := resolveBuildIdentity(options.Target, devBuild)
	if err != nil {
		return buildTarget{}, err
	}
	artifact, err := releaseops.Resolve(root, releasecatalog.Target(identity))
	if err != nil {
		return buildTarget{}, err
	}
	if artifact.Kind == releaseops.KindBox {
		return buildTarget{}, fmt.Errorf("业务端本体已退出正式成品制作，请使用本体打包")
	}
	artifactVersion, err := resolveArtifactVersion(artifact, options.VersionOverride, devBuild)
	if err != nil {
		return buildTarget{}, err
	}
	officialSource, err := sources.SourceFor(identity.Kind)
	if err != nil {
		return buildTarget{}, err
	}
	sourceRepository, err := sources.RecordRepository()
	if err != nil {
		return buildTarget{}, err
	}
	sourceState, err := readSourceState(ctx, root, sourceRepository)
	if err != nil {
		return buildTarget{}, err
	}
	tagName, err := releasecatalog.TagName(identity, artifactVersion)
	if err != nil {
		return buildTarget{}, err
	}
	archiveName, err := releasecatalog.ArchiveName(identity, artifactVersion)
	if err != nil {
		return buildTarget{}, err
	}
	return buildTarget{
		devBuild:        devBuild,
		identity:        identity,
		artifact:        artifact,
		artifactVersion: artifactVersion,
		officialSource:  officialSource,
		sourceState:     sourceState,
		tagName:         tagName,
		archiveName:     archiveName,
	}, nil
}

// resolveArtifactVersion 解析成品版本并执行对应的完整性检查。
func resolveArtifactVersion(artifact releaseops.Artifact, override string, devBuild bool) (string, error) {
	artifactVersion := strings.TrimSpace(override)
	if artifactVersion == "" {
		artifactVersion = artifact.Version
	} else if err := release.ValidateVersion(artifactVersion); err != nil {
		return "", fmt.Errorf("开发构建版本无效：%w", err)
	}
	if devBuild {
		if err := validateDevelopmentBaseline(artifact.Version, artifactVersion); err != nil {
			return "", err
		}
		if err := releaseops.CheckDevelopment(artifact); err != nil {
			return "", fmt.Errorf("发布物开发构建检查失败：%w", err)
		}
		return artifactVersion, nil
	}
	if err := releaseops.Check(artifact); err != nil {
		return "", fmt.Errorf("发布物完整检查失败：%w", err)
	}
	return artifactVersion, nil
}

// prepareWorkspace 建立本次制作目录并准备外部附带内容。
func (s *buildSession) prepareWorkspace(ctx context.Context) error {
	workRoot, outputRoot, err := resolveRoots(s.options.WorkRoot, s.options.OutputRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return fmt.Errorf("建立制作工作区失败：%w", err)
	}
	workDir, err := os.MkdirTemp(workRoot, "build-")
	if err != nil {
		return fmt.Errorf("建立本次制作目录失败：%w", err)
	}
	s.workDir = workDir
	s.result.WorkDir = workDir
	s.outputRoot = outputRoot
	assetRoot := strings.TrimSpace(s.options.AssetRoot)
	if assetRoot == "" {
		assetRoot = workspace.AssetRoot(s.root)
	}
	s.assetRoots, err = releaseasset.PrepareRequired(ctx, releaseasset.PrepareOptions{
		RepositoryRoot: s.root,
		Artifact:       s.target.identity,
		OutputRoot:     filepath.Join(assetRoot, "prepared"),
		CacheRoot:      filepath.Join(assetRoot, "cache"),
		TempRoot:       filepath.Join(assetRoot, "temp"),
	})
	return err
}

// prepareExternalAssets 逐项核对已准备的外部附带内容并按名称排序。
func (s *buildSession) prepareExternalAssets(ctx context.Context) ([]types.ReleaseExternalAsset, error) {
	assetNames := make([]string, 0, len(s.assetRoots))
	for name := range s.assetRoots {
		assetNames = append(assetNames, name)
	}
	sort.Strings(assetNames)
	assets := make([]types.ReleaseExternalAsset, 0, len(assetNames))
	for _, name := range assetNames {
		asset, err := releaseasset.Inspect(ctx, s.assetRoots[name], name)
		if err != nil {
			return nil, err
		}
		assets = append(assets, asset)
	}
	return assets, nil
}

// buildPackage 组装成品目录、压缩包、发行清单与发行说明。
func (s *buildSession) buildPackage(ctx context.Context) (packageArtifacts, error) {
	externalAssets, err := s.prepareExternalAssets(ctx)
	if err != nil {
		return packageArtifacts{}, err
	}
	assembledDir := filepath.Join(s.workDir, "assembled")
	if err := os.MkdirAll(assembledDir, 0o755); err != nil {
		return packageArtifacts{}, err
	}
	if err := assemble(ctx, s.root, s.workDir, assembledDir, s.target.artifact, s.target.identity, s.assetRoots, s.target.sourceState.CommitTime, s.target.artifactVersion); err != nil {
		return packageArtifacts{}, err
	}
	externalAssets, err = releaseasset.BindPackagedAssets(assembledDir, s.target.identity, externalAssets)
	if err != nil {
		return packageArtifacts{}, err
	}
	product := s.productRecord(externalAssets)
	if err := release.ValidateReleaseProductRecord(product); err != nil {
		return packageArtifacts{}, err
	}
	if err := writePackageDocuments(assembledDir, s.target.artifact, product); err != nil {
		return packageArtifacts{}, err
	}
	fileRecords, err := recordsForDirectory(assembledDir)
	if err != nil {
		return packageArtifacts{}, err
	}
	archivePath := filepath.Join(s.workDir, s.target.archiveName)
	if err := createZip(assembledDir, archivePath); err != nil {
		return packageArtifacts{}, err
	}
	archiveRecord, err := recordForFile(archivePath, s.target.archiveName)
	if err != nil {
		return packageArtifacts{}, err
	}
	manifest := s.manifestRecord(archiveRecord, fileRecords, externalAssets)
	if err := release.ValidateReleaseManifest(manifest); err != nil {
		return packageArtifacts{}, err
	}
	manifestName := strings.TrimSuffix(s.target.archiveName, ".zip") + ".manifest.json"
	manifestPath := filepath.Join(s.workDir, manifestName)
	if err := writeJSON(manifestPath, manifest); err != nil {
		return packageArtifacts{}, err
	}
	notesPath, err := s.writeReleaseNotes()
	if err != nil {
		return packageArtifacts{}, err
	}
	return packageArtifacts{archivePath: archivePath, manifestPath: manifestPath, notesPath: notesPath, manifest: manifest}, nil
}

// productRecord 生成成品记录：身份、源码与外部附带内容的事实汇总。
func (s *buildSession) productRecord(externalAssets []types.ReleaseExternalAsset) types.ReleaseProductRecord {
	return types.ReleaseProductRecord{
		SchemaVersion:  release.ReleaseManifestSchemaVersion,
		Artifact:       s.target.identity,
		Version:        s.target.artifactVersion,
		Platform:       types.ReleasePlatformWindowsX64,
		OfficialSource: s.target.officialSource.Repository,
		Compatibility:  cloneCompatibility(s.target.artifact.Compatibility),
		Source:         s.target.sourceState.Record,
		DataVersion:    s.target.artifact.DataVersion,
		ExternalAssets: externalAssets,
	}
}

// manifestRecord 生成发行清单：在成品记录事实之上追加归档与逐文件记录。
func (s *buildSession) manifestRecord(archiveRecord types.ReleaseFileRecord, fileRecords []types.ReleaseFileRecord, externalAssets []types.ReleaseExternalAsset) types.ReleaseManifest {
	return types.ReleaseManifest{
		SchemaVersion:  release.ReleaseManifestSchemaVersion,
		Artifact:       s.target.identity,
		Version:        s.target.artifactVersion,
		Platform:       types.ReleasePlatformWindowsX64,
		TagName:        s.target.tagName,
		OfficialSource: s.target.officialSource.Repository,
		Compatibility:  cloneCompatibility(s.target.artifact.Compatibility),
		Source:         s.target.sourceState.Record,
		DataVersion:    s.target.artifact.DataVersion,
		ExternalAssets: externalAssets,
		Archive:        archiveRecord,
		Files:          fileRecords,
	}
}

// writePackageDocuments 把成品文档与身份记录写入组装目录并核对成品内容。
func writePackageDocuments(assembledDir string, artifact releaseops.Artifact, product types.ReleaseProductRecord) error {
	if err := copyFile(artifact.READMEPath, filepath.Join(assembledDir, "README.md")); err != nil {
		return err
	}
	if err := copyFile(artifact.ChangelogPath, filepath.Join(assembledDir, releaseops.ChangelogFileName)); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(assembledDir, "release-product.json"), product); err != nil {
		return err
	}
	return validatePackageBoundary(assembledDir, product.Artifact)
}

// writeReleaseNotes 生成并写入本次制作的发行说明。
func (s *buildSession) writeReleaseNotes() (string, error) {
	notes, err := releaseops.FormatReleaseNotes(s.target.artifact.ChangelogPath, s.target.artifactVersion, s.target.devBuild)
	if err != nil {
		return "", err
	}
	notesPath := filepath.Join(s.workDir, "release-notes.md")
	if err := os.WriteFile(notesPath, []byte(notes), 0o644); err != nil {
		return "", fmt.Errorf("写入发行说明失败：%w", err)
	}
	return notesPath, nil
}

// verifyAndPublish 完成成品验收、证据保存与成品输出。
func (s *buildSession) verifyAndPublish(ctx context.Context, artifacts packageArtifacts) (string, error) {
	verification, err := Verify(ctx, VerifyOptions{ArchivePath: artifacts.archivePath, ManifestPath: artifacts.manifestPath, Workspace: filepath.Join(s.workDir, "verification")})
	if err != nil {
		return "", fmt.Errorf("成品验收失败：%w", err)
	}
	if err := s.saveEvidence(verification.Evidence); err != nil {
		return "", err
	}
	outputDir := filepath.Join(s.outputRoot, outputDirectoryName(s.target.identity, s.options.ShelfLayout), s.target.artifactVersion)
	if err := publishOutputDirectory(outputDir, []string{artifacts.archivePath, artifacts.manifestPath, artifacts.notesPath}, s.target.devBuild); err != nil {
		return "", err
	}
	return outputDir, nil
}

// saveEvidence 按需把成品验收证据复制到调用方指定的证据根。
func (s *buildSession) saveEvidence(evidence string) error {
	evidenceRoot := strings.TrimSpace(s.options.EvidenceRoot)
	if evidenceRoot == "" {
		return nil
	}
	if err := os.RemoveAll(evidenceRoot); err != nil {
		return fmt.Errorf("清理成品验收证据失败：%w", err)
	}
	if err := copyDirectory(evidence, evidenceRoot); err != nil {
		return fmt.Errorf("保存成品验收证据失败：%w", err)
	}
	return nil
}

// finish 写回制作结果中的产物位置。
func (s *buildSession) finish(artifacts packageArtifacts, outputDir string) BuildResult {
	s.result.Manifest = artifacts.manifest
	s.result.OutputDir = outputDir
	s.result.ArchivePath = filepath.Join(outputDir, filepath.Base(artifacts.archivePath))
	s.result.ManifestPath = filepath.Join(outputDir, filepath.Base(artifacts.manifestPath))
	s.result.NotesPath = filepath.Join(outputDir, filepath.Base(artifacts.notesPath))
	return s.result
}

// resolveBuildIdentity 解析构建目标身份：开发构建与正式构建走同一套解析，
// 只校验 kind:id 形态与身份合法性——能构建什么由仓库里存在的东西决定。
// resolveBuildIdentity 解析构建目标身份：只校验 kind:id 形态与身份合法性，
// 开发构建与正式构建走同一套解析——能构建什么由仓库里存在的东西决定。
func resolveBuildIdentity(target string, devBuild bool) (types.ReleaseArtifactIdentity, error) {
	identity, err := artifactdiscovery.ParseTarget(target)
	if err != nil {
		if devBuild {
			return types.ReleaseArtifactIdentity{}, fmt.Errorf("开发构建目标必须是 tool:<id> 或 plugin:<id>：%w", err)
		}
		return types.ReleaseArtifactIdentity{}, err
	}
	return identity, nil
}

func assemble(ctx context.Context, root string, workDir string, assembledDir string, artifact releaseops.Artifact, identity types.ReleaseArtifactIdentity, assetRoots map[string]string, sourceTime time.Time, artifactVersion string) error {
	switch identity.Kind {
	case types.ReleaseArtifactKindTool:
		return assembleTool(ctx, root, workDir, assembledDir, artifact, assetRoots, sourceTime, artifactVersion)
	case types.ReleaseArtifactKindPlugin:
		packagePath := "./" + filepath.ToSlash(filepath.Join("system-plugins", identity.ID, "cmd", identity.ID))
		if err := buildGoBinary(ctx, root, workDir, packagePath, filepath.Join(assembledDir, "binary", identity.ID+".exe")); err != nil {
			return err
		}
		for _, name := range []string{"manifest.json", "config.json"} {
			if err := copyFile(filepath.Join(artifact.Directory, name), filepath.Join(assembledDir, name)); err != nil {
				return err
			}
		}
		return stampPluginManifestVersion(assembledDir, artifactVersion)
	default:
		return fmt.Errorf("不支持的发布物类别 %q", identity.Kind)
	}
}

func assembleTool(ctx context.Context, root string, workDir string, assembledDir string, artifact releaseops.Artifact, assetRoots map[string]string, sourceTime time.Time, artifactVersion string) error {
	dataDir := filepath.Join(workDir, "tool-build")
	args := []string{"run", "devtools/eucli-toolpack", "-tool", artifact.ID, "-data-dir", dataDir, "-build-time", sourceTime.UTC().Format(time.RFC3339Nano), "-version", artifactVersion}
	keys := make([]string, 0, len(assetRoots))
	for name := range assetRoots {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if name == "" || assetRoots[name] == "" {
			return fmt.Errorf("外部附带内容必须使用非空的名称和目录")
		}
		args = append(args, "-asset-root", name+"="+assetRoots[name])
	}
	for _, name := range keys {
		args = append(args, "-require-asset-root", name)
	}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = buildEnvironment(os.Environ(), filepath.Join(workDir, "go"))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("制作工具本体失败：%w\n%s", err, strings.TrimSpace(string(output)))
	}
	bodyDir := filepath.Join(dataDir, "tool-bodies", artifact.ID)
	if err := copyDirectory(bodyDir, assembledDir); err != nil {
		return fmt.Errorf("组装工具本体失败：%w", err)
	}
	return nil
}

// validateDevelopmentBaseline 要求四段开发版本建立在源码正式基线上；
// 三段显式版本保持原有语义，不加基线约束。
func validateDevelopmentBaseline(sourceVersion string, artifactVersion string) error {
	formality, err := release.Formality(artifactVersion)
	if err != nil {
		return fmt.Errorf("开发构建版本无效：%w", err)
	}
	if formality != release.FormalityDevelopment {
		return nil
	}
	if err := release.ValidateDevelopmentVersion(sourceVersion, artifactVersion); err != nil {
		return fmt.Errorf("开发构建版本必须建立在源码正式基线上：%w", err)
	}
	return nil
}

// stampPluginManifestVersion 把成品版本写入插件身份声明，使包内身份与成品版本一致。
func stampPluginManifestVersion(assembledDir string, version string) error {
	path := filepath.Join(assembledDir, "manifest.json")
	payload, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取插件身份声明失败：%w", err)
	}
	var manifest types.SystemPluginManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return fmt.Errorf("插件身份声明无效：%w", err)
	}
	manifest.Version = version
	return writeJSON(path, manifest)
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

// publishOutputDirectory 把本次产出的文件原子地放入成品输出目录；
// allowReplace 为假时同版本目录已存在即拒绝，为真时先清空再放入。
func publishOutputDirectory(outputDir string, sources []string, allowReplace bool) error {
	if info, err := os.Stat(outputDir); err == nil {
		if !allowReplace {
			return fmt.Errorf("本地成品目录已经存在，不能覆盖：%s", outputDir)
		}
		if !info.IsDir() {
			return fmt.Errorf("本地成品路径不是目录：%s", outputDir)
		}
		if err := os.RemoveAll(outputDir); err != nil {
			return fmt.Errorf("覆盖旧成品失败：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	stagingOutput := outputDir + ".staging"
	if err := os.RemoveAll(stagingOutput); err != nil {
		return err
	}
	if err := os.MkdirAll(stagingOutput, 0o755); err != nil {
		return fmt.Errorf("建立成品输出目录失败：%w", err)
	}
	for _, source := range sources {
		if err := copyFile(source, filepath.Join(stagingOutput, filepath.Base(source))); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(outputDir), 0o755); err != nil {
		return err
	}
	if err := os.Rename(stagingOutput, outputDir); err != nil {
		return fmt.Errorf("启用本地成品失败：%w", err)
	}
	return nil
}

func resolveRoots(workRootValue string, outputRootValue string) (string, string, error) {
	workRoot := strings.TrimSpace(workRootValue)
	if workRoot == "" {
		return "", "", fmt.Errorf("制作工作根不能为空：必须显式传入本轮工作现场（工具运行区 work\\build-<轮>）")
	}
	outputRoot := strings.TrimSpace(outputRootValue)
	if outputRoot == "" {
		return "", "", fmt.Errorf("成品输出根不能为空：必须显式传入工具运行区 output")
	}
	var err error
	workRoot, err = filepath.Abs(workRoot)
	if err != nil {
		return "", "", err
	}
	outputRoot, err = filepath.Abs(outputRoot)
	if err != nil {
		return "", "", err
	}
	if samePath(workRoot, outputRoot) || pathWithin(workRoot, outputRoot) || pathWithin(outputRoot, workRoot) {
		return "", "", fmt.Errorf("制作工作区和成品输出区必须彼此分开")
	}
	return workRoot, outputRoot, nil
}

func writeJSON(path string, value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("生成 %s 失败：%w", filepath.Base(path), err)
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败：%w", filepath.Base(path), err)
	}
	return nil
}

func cloneCompatibility(value *types.EucliBoxCompatibility) *types.EucliBoxCompatibility {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

// outputDirectoryName 返回成品在输出根下的目录名：
// 常规布局为 <kind>-<id>；本体与货架布局直接以发布物 ID 命名。
func outputDirectoryName(identity types.ReleaseArtifactIdentity, shelfLayout bool) string {
	if identity.Kind == types.ReleaseArtifactKindBox || shelfLayout {
		return identity.ID
	}
	return identity.Kind + "-" + identity.ID
}

func cleanExistingDirectory(value string, label string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "."
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("确定%s失败：%w", label, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("读取%s失败：%w", label, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s必须是目录", label)
	}
	return filepath.Clean(absolute), nil
}
