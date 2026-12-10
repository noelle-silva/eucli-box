package releaseasset

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"eucli-box/pkg/types"
)

// BindPackagedAssets verifies assembled external assets and records their package locations.
func BindPackagedAssets(packageRoot string, artifact types.ReleaseArtifactIdentity, declared []types.ReleaseExternalAsset) ([]types.ReleaseExternalAsset, error) {
	assets, err := inspectPackagedAssets(packageRoot, artifact, declared, false)
	if err != nil {
		return nil, err
	}
	return assets, nil
}

// ValidatePackagedAssets verifies external assets at the locations recorded in release metadata.
func ValidatePackagedAssets(packageRoot string, artifact types.ReleaseArtifactIdentity, declared []types.ReleaseExternalAsset) ([]string, error) {
	assets, err := inspectPackagedAssets(packageRoot, artifact, declared, true)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(assets))
	for _, asset := range assets {
		roots = append(roots, asset.PackagePath)
	}
	return roots, nil
}

func inspectPackagedAssets(packageRoot string, artifact types.ReleaseArtifactIdentity, declared []types.ReleaseExternalAsset, requireRecordedPath bool) ([]types.ReleaseExternalAsset, error) {
	packageRoot, err := existingDirectory(packageRoot)
	if err != nil {
		return nil, fmt.Errorf("读取成品目录失败：%w", err)
	}
	catalog, err := LoadCatalog()
	if err != nil {
		return nil, err
	}
	expected, err := expectedPackagedAssets(catalog, artifact, declared, requireRecordedPath)
	if err != nil {
		return nil, err
	}
	scanner := &packagedAssetScanner{
		packageRoot:         packageRoot,
		catalog:             catalog,
		expected:            expected,
		requireRecordedPath: requireRecordedPath,
		found:               make(map[string]types.ReleaseExternalAsset, len(expected)),
	}
	if err := filepath.WalkDir(packageRoot, scanner.walk); err != nil {
		return nil, err
	}
	if len(scanner.found) != len(expected) {
		return nil, fmt.Errorf("成品缺少外部附带内容：%s", strings.Join(missingAssetNames(expected, scanner.found), "、"))
	}
	return sortedPackagedAssets(scanner.found)
}

// expectedPackagedAssets 按固定配方核对成品声明并生成期望记录。
func expectedPackagedAssets(catalog Catalog, artifact types.ReleaseArtifactIdentity, declared []types.ReleaseExternalAsset, requireRecordedPath bool) (map[string]types.ReleaseExternalAsset, error) {
	recipes := catalog.RecipesForArtifact(artifact)
	if len(declared) != len(recipes) {
		return nil, fmt.Errorf("成品声明的外部附带内容与固定配方不一致")
	}
	expected := make(map[string]types.ReleaseExternalAsset, len(recipes))
	for index, recipe := range recipes {
		asset := declared[index]
		if asset.Name != recipe.Name || asset.Source != recipe.Source || asset.Version != recipe.Version {
			return nil, fmt.Errorf("成品声明的外部附带内容与固定配方不一致：%s", recipe.Name)
		}
		if requireRecordedPath && !safeRelativePath(asset.PackagePath) {
			return nil, fmt.Errorf("成品外部附带内容 %s 缺少有效成品位置", recipe.Name)
		}
		expected[recipe.Name] = asset
	}
	return expected, nil
}

// packagedAssetScanner 在成品目录中逐个核对外部附带内容的实际记录。
type packagedAssetScanner struct {
	packageRoot         string
	catalog             Catalog
	expected            map[string]types.ReleaseExternalAsset
	requireRecordedPath bool
	found               map[string]types.ReleaseExternalAsset
}

func (s *packagedAssetScanner) walk(path string, entry os.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.Type()&os.ModeSymlink != 0 {
		return fmt.Errorf("成品外部附带内容不能包含符号链接：%s", path)
	}
	if entry.IsDir() || entry.Name() != VendorManifestName {
		return nil
	}
	root := filepath.Dir(path)
	relativeRoot, err := filepath.Rel(s.packageRoot, root)
	if err != nil {
		return err
	}
	return s.scanManifest(root, filepath.ToSlash(relativeRoot))
}

// scanManifest 核对一个外部附带内容目录的清单与记录。
func (s *packagedAssetScanner) scanManifest(root string, relativeRoot string) error {
	if !safeRelativePath(relativeRoot) {
		return fmt.Errorf("成品外部附带内容目录无效：%s", relativeRoot)
	}
	manifest, err := readManifest(root)
	if err != nil {
		return err
	}
	recipe, err := s.catalog.Recipe(manifest.Name)
	if err != nil {
		return err
	}
	expectedAsset, ok := s.expected[recipe.Name]
	if !ok {
		return fmt.Errorf("成品包含不属于当前发布物的外部附带内容：%s", recipe.Name)
	}
	if previous, duplicate := s.found[recipe.Name]; duplicate {
		return fmt.Errorf("成品重复包含外部附带内容 %s：%s、%s", recipe.Name, previous.PackagePath, relativeRoot)
	}
	verified, err := inspectDirectory(root, recipe)
	if err != nil {
		return err
	}
	actual := externalAssetRecord(recipe, verified)
	actual.PackagePath = relativeRoot
	if err := s.checkAssetRecord(recipe, actual, expectedAsset); err != nil {
		return err
	}
	s.found[recipe.Name] = actual
	return nil
}

// checkAssetRecord 按调用场景核对实际记录与期望记录。
func (s *packagedAssetScanner) checkAssetRecord(recipe Recipe, actual types.ReleaseExternalAsset, expected types.ReleaseExternalAsset) error {
	if s.requireRecordedPath {
		if actual != expected {
			return fmt.Errorf("成品外部附带内容 %s 与成品身份资料不一致", recipe.Name)
		}
		return nil
	}
	if actual.Name != expected.Name || actual.Source != expected.Source || actual.Version != expected.Version || actual.FileCount != expected.FileCount || actual.TreeSHA256 != expected.TreeSHA256 {
		return fmt.Errorf("成品外部附带内容 %s 与准备结果不一致", recipe.Name)
	}
	return nil
}

// missingAssetNames 返回期望中存在而实际缺失的附带内容名称。
func missingAssetNames(expected map[string]types.ReleaseExternalAsset, found map[string]types.ReleaseExternalAsset) []string {
	missing := make([]string, 0, len(expected)-len(found))
	for name := range expected {
		if _, ok := found[name]; !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// sortedPackagedAssets 按名称排序并拒绝互相嵌套的附带内容目录。
func sortedPackagedAssets(found map[string]types.ReleaseExternalAsset) ([]types.ReleaseExternalAsset, error) {
	assets := make([]types.ReleaseExternalAsset, 0, len(found))
	for _, asset := range found {
		assets = append(assets, asset)
	}
	sort.Slice(assets, func(i int, j int) bool { return assets[i].Name < assets[j].Name })
	for index, asset := range assets {
		for _, other := range assets[index+1:] {
			if strings.HasPrefix(other.PackagePath, asset.PackagePath+"/") {
				return nil, fmt.Errorf("成品外部附带内容目录不能互相嵌套：%s、%s", asset.PackagePath, other.PackagePath)
			}
		}
	}
	return assets, nil
}

func externalAssetRecord(recipe Recipe, manifest VendorManifest) types.ReleaseExternalAsset {
	return types.ReleaseExternalAsset{
		Name:       recipe.Name,
		Source:     recipe.Source,
		Version:    recipe.Version,
		FileCount:  len(manifest.Files),
		TreeSHA256: manifest.TreeSHA256,
	}
}
