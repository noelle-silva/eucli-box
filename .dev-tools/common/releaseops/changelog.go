package releaseops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"eucli-box/pkg/release"
)

const (
	ChangelogFileName      = "changelog.json"
	ChangelogSchemaVersion = 1
	ChangelogUnreleased    = "unreleased"
)

// Changelog 是随发布单元保存的结构化版本更迭信息，用于版本校验、版本推进与对外发行说明渲染。
type Changelog struct {
	SchemaVersion int              `json:"schemaVersion"`
	Entries       []ChangelogEntry `json:"entries"`
}

// ChangelogEntry 记录单个版本（或历史未发布阶段）的更迭条目。
type ChangelogEntry struct {
	Version string   `json:"version"`
	Date    string   `json:"date,omitempty"`
	Changes []string `json:"changes"`
}

// LoadChangelog 读取并严格校验 changelog.json 的结构、版本格式与中文变更正文。
func LoadChangelog(path string) (Changelog, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return Changelog{}, fmt.Errorf("读取 %s 失败：%w", ChangelogFileName, err)
	}
	var doc Changelog
	if err := decodeStrictJSON(payload, &doc); err != nil {
		return Changelog{}, fmt.Errorf("%s 格式无效：%w", ChangelogFileName, err)
	}
	if err := validateChangelog(doc); err != nil {
		return Changelog{}, err
	}
	return doc, nil
}

// EncodeChangelog 将结构化更迭记录编码为统一缩进、不转义 HTML 符号的 JSON。
func EncodeChangelog(doc Changelog) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return nil, fmt.Errorf("编码 %s 失败：%w", ChangelogFileName, err)
	}
	return buf.Bytes(), nil
}

// FindVersion 按精确版本号查找对应更迭条目。
func (c Changelog) FindVersion(version string) (ChangelogEntry, bool) {
	version = strings.TrimSpace(version)
	for _, entry := range c.Entries {
		if strings.TrimSpace(entry.Version) == version {
			return entry, true
		}
	}
	return ChangelogEntry{}, false
}

// HasVersion 报告更迭记录中是否存在指定版本的条目。
func (c Changelog) HasVersion(version string) bool {
	_, ok := c.FindVersion(version)
	return ok
}

// FormatReleaseNotes 从 changelog.json 提取指定版本并渲染为对外发布的 Markdown 发行说明。
func FormatReleaseNotes(path string, version string, allowMissing bool) (string, error) {
	doc, err := LoadChangelog(path)
	if err != nil {
		return "", err
	}
	entry, ok := doc.FindVersion(version)
	if !ok {
		if allowMissing {
			return fmt.Sprintf("开发构建 %s：无独立发行说明。\n", version), nil
		}
		return "", fmt.Errorf("更新记录缺少版本 %s", version)
	}
	var builder strings.Builder
	if date := strings.TrimSpace(entry.Date); date != "" {
		fmt.Fprintf(&builder, "## %s - %s\n\n", entry.Version, date)
	} else {
		fmt.Fprintf(&builder, "## %s\n\n", entry.Version)
	}
	for _, item := range entry.Changes {
		fmt.Fprintf(&builder, "- %s\n", strings.TrimSpace(item))
	}
	return builder.String(), nil
}

func validateChangelog(doc Changelog) error {
	if doc.SchemaVersion != ChangelogSchemaVersion {
		return fmt.Errorf("%s 的 schemaVersion 必须为 %d", ChangelogFileName, ChangelogSchemaVersion)
	}
	if len(doc.Entries) == 0 {
		return fmt.Errorf("%s 至少需要包含一条版本记录", ChangelogFileName)
	}
	seenVersions := make(map[string]struct{}, len(doc.Entries))
	var combinedText strings.Builder
	for index, entry := range doc.Entries {
		version := strings.TrimSpace(entry.Version)
		if version == "" {
			return fmt.Errorf("%s 第 %d 条记录缺少 version", ChangelogFileName, index+1)
		}
		if version != ChangelogUnreleased {
			if err := release.ValidateFormalVersion(version); err != nil {
				return fmt.Errorf("%s 第 %d 条记录版本 %q 无效：%w", ChangelogFileName, index+1, version, err)
			}
			if _, exists := seenVersions[version]; exists {
				return fmt.Errorf("%s 包含重复版本 %s", ChangelogFileName, version)
			}
			seenVersions[version] = struct{}{}
		}
		if date := strings.TrimSpace(entry.Date); date != "" {
			if _, err := time.Parse("2006-01-02", date); err != nil {
				return fmt.Errorf("%s 版本 %s 的日期 %q 必须为 YYYY-MM-DD", ChangelogFileName, version, date)
			}
		}
		if len(entry.Changes) == 0 {
			return fmt.Errorf("%s 版本 %s 的 changes 不能为空", ChangelogFileName, version)
		}
		for itemIndex, item := range entry.Changes {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				return fmt.Errorf("%s 版本 %s 的第 %d 条变更说明不能为空", ChangelogFileName, version, itemIndex+1)
			}
			combinedText.WriteString(trimmed)
			combinedText.WriteByte('\n')
		}
	}
	return checkChineseText(combinedText.String(), ChangelogFileName)
}
