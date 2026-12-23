package releaseops

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

type Kind string

const (
	KindBox Kind = "eucli-box"
)

type Artifact struct {
	Kind          Kind
	ID            string
	Directory     string
	MetadataPath  string
	Version       string
	DataVersion   string
	READMEPath    string
	ChangelogPath string
}

func Discover(root string) ([]Artifact, error) {
	artifact, err := Resolve(root, string(KindBox))
	if err != nil {
		return nil, err
	}
	return []Artifact{artifact}, nil
}

func Resolve(root string, target string) (Artifact, error) {
	root, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return Artifact{}, fmt.Errorf("确定仓库根目录失败：%w", err)
	}
	target = strings.TrimSpace(target)
	if target != string(KindBox) {
		return Artifact{}, invalidTargetError()
	}
	artifact := Artifact{
		Kind:         KindBox,
		ID:           string(KindBox),
		Directory:    root,
		MetadataPath: filepath.Join(root, "internal", "boxrelease", "release.json"),
	}
	if err := loadMetadata(&artifact); err != nil {
		return Artifact{}, err
	}
	artifact.READMEPath, err = findDocument(artifact.Directory, "README.md")
	if err != nil {
		return Artifact{}, fmt.Errorf("%s：%w", artifact.Target(), err)
	}
	artifact.ChangelogPath, err = findDocument(artifact.Directory, ChangelogFileName)
	if err != nil {
		return Artifact{}, fmt.Errorf("%s：%w", artifact.Target(), err)
	}
	return artifact, nil
}

func (a Artifact) Target() string {
	return string(a.Kind)
}

func loadMetadata(artifact *Artifact) error {
	payload, err := os.ReadFile(artifact.MetadataPath)
	if err != nil {
		return fmt.Errorf("读取 %s 发布资料失败：%w", artifact.Target(), err)
	}
	var info types.EucliBoxRelease
	if err := decodeStrictJSON(payload, &info); err != nil {
		return metadataError(*artifact, err)
	}
	artifact.Version = strings.TrimSpace(info.Version)
	artifact.DataVersion = strings.TrimSpace(info.DataVersion)
	if err := release.ValidateFormalVersion(artifact.Version); err != nil {
		return fmt.Errorf("%s 版本无效：%w", artifact.Target(), err)
	}
	if err := release.ValidateFormalVersion(artifact.DataVersion); err != nil {
		return fmt.Errorf("%s 数据版本无效：%w", artifact.Target(), err)
	}
	return nil
}

func decodeStrictJSON(payload []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("存在多余内容")
	}
	return nil
}

func findDocument(directory string, name string) (string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("读取发布物目录失败：%w", err)
	}
	matches := make([]string, 0, 1)
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), name) {
			matches = append(matches, filepath.Join(directory, entry.Name()))
		}
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("缺少 %s", name)
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("存在多份 %s", name)
	}
	return matches[0], nil
}

func invalidTargetError() error {
	return fmt.Errorf("目标必须是 eucli-box")
}

func metadataError(artifact Artifact, err error) error {
	return fmt.Errorf("%s 发布资料无效：%w", artifact.Target(), err)
}
