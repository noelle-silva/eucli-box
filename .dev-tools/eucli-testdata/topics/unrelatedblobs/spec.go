package unrelatedblobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	// defaultSmallFilesPerUnit 是 scale=1 时 unrelated-blobs 主题默认生成的小文件数。
	defaultSmallFilesPerUnit = 300
	// defaultBlobCount 是默认生成的多 MB 二进制大文件数量。
	defaultBlobCount = 2
	// defaultBlobSizeBytes 是常规模式下单个大文件的字节大小（1 MiB）。
	defaultBlobSizeBytes = 1 << 20

	// heavySmallFilesPerUnit 是重负载迁移压测预设在 scale=1 时生成的小文件数（> 2,000）。
	heavySmallFilesPerUnit = 2100
	// heavyBlobCount 是重负载迁移压测预设生成的多 MB 大文件数量。
	heavyBlobCount = 2
	// heavyBlobSizeBytes 是重负载迁移压测预设的单个大文件字节大小（2 MiB）。
	heavyBlobSizeBytes = 2 << 20

	maxSmallFiles    = 50_000
	maxBlobCount     = 32
	maxBlobSizeBytes = 64 << 20
)

// DefaultDirectories 是默认的非核心无关目录集合：
// 覆盖上传缓存、缓存区与位于 workspaces/ 下但不含实体 data.json 的无关散文件目录。
func DefaultDirectories() []string {
	return []string{
		"uploads",
		"workspaces/unrelated-blobs",
		"cache",
	}
}

// reservedCoreRoots 是禁止直接落盘覆盖的数据目录根；
// 若目标落在这些根的子目录下（如 workspaces/unrelated-blobs），则必须保证不污染核心实体文件。
var reservedCoreRoots = map[string]struct{}{
	".meta":               {},
	"providers":           {},
	"roles":               {},
	"sessions":            {},
	"workspaces":          {},
	"stickers":            {},
	"recycle":             {},
	"request-records":     {},
	"tool-data":           {},
	"tool-bodies":         {},
	"system-plugins-data": {},
}

// Spec 描述一次无关文件与大文件生成的完整可配置参数。
type Spec struct {
	SmallFiles    int      `json:"smallFiles"`
	BlobCount     int      `json:"blobCount"`
	BlobSizeBytes int      `json:"blobSizeBytes"`
	Directories   []string `json:"directories"`
}

// DefaultSpec 返回常规压测主题在指定 scale 下的默认规格。
func DefaultSpec(scale int) Spec {
	if scale < 1 {
		scale = 1
	}
	return Spec{
		SmallFiles:    defaultSmallFilesPerUnit * scale,
		BlobCount:     defaultBlobCount,
		BlobSizeBytes: defaultBlobSizeBytes,
		Directories:   DefaultDirectories(),
	}
}

// HeavyMigrationSpec 返回用于验证范围迁移备份排除与耗时红线的重负载规格：
// 默认包含 2,100 个跨目录小文件与 2 个 2 MiB 二进制大文件（总计 > 2,100 文件与 4 MiB+）。
func HeavyMigrationSpec(scale int) Spec {
	if scale < 1 {
		scale = 1
	}
	return Spec{
		SmallFiles:    heavySmallFilesPerUnit * scale,
		BlobCount:     heavyBlobCount,
		BlobSizeBytes: heavyBlobSizeBytes,
		Directories:   DefaultDirectories(),
	}
}

type customSpecOverride struct {
	SmallFiles    *int     `json:"smallFiles"`
	BlobCount     *int     `json:"blobCount"`
	BlobSizeBytes *int     `json:"blobSizeBytes"`
	Directories   []string `json:"directories"`
}

type customSpecEnvelope struct {
	UnrelatedBlobs *customSpecOverride `json:"unrelatedBlobs"`
	SmallFiles     *int                `json:"smallFiles"`
	BlobCount      *int                `json:"blobCount"`
	BlobSizeBytes  *int                `json:"blobSizeBytes"`
	Directories    []string            `json:"directories"`
}

// ParseSpec 将基础规格与可选 JSON 覆盖合并并做严格边界校验。
func ParseSpec(base Spec, raw []byte) (Spec, error) {
	spec := cloneSpec(base)
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 {
		var envelope customSpecEnvelope
		if err := json.Unmarshal(trimmed, &envelope); err != nil {
			return Spec{}, fmt.Errorf("解析 unrelated-blobs 定向参数失败：%w", err)
		}
		override := customSpecOverride{
			SmallFiles:    envelope.SmallFiles,
			BlobCount:     envelope.BlobCount,
			BlobSizeBytes: envelope.BlobSizeBytes,
			Directories:   envelope.Directories,
		}
		if envelope.UnrelatedBlobs != nil {
			override = *envelope.UnrelatedBlobs
		}
		applyOverride(&spec, override)
	}
	return ValidateSpec(spec)
}

func applyOverride(target *Spec, override customSpecOverride) {
	if override.SmallFiles != nil {
		target.SmallFiles = *override.SmallFiles
	}
	if override.BlobCount != nil {
		target.BlobCount = *override.BlobCount
	}
	if override.BlobSizeBytes != nil {
		target.BlobSizeBytes = *override.BlobSizeBytes
	}
	if len(override.Directories) > 0 {
		target.Directories = append([]string(nil), override.Directories...)
	}
}

func cloneSpec(source Spec) Spec {
	out := source
	out.Directories = append([]string(nil), source.Directories...)
	return out
}

// ValidateSpec 归一化目录并校验数量、大小与路径安全性。
func ValidateSpec(spec Spec) (Spec, error) {
	if spec.SmallFiles < 0 || spec.SmallFiles > maxSmallFiles {
		return Spec{}, fmt.Errorf("unrelated-blobs smallFiles=%d 超出允许范围 [0, %d]", spec.SmallFiles, maxSmallFiles)
	}
	if spec.BlobCount < 0 || spec.BlobCount > maxBlobCount {
		return Spec{}, fmt.Errorf("unrelated-blobs blobCount=%d 超出允许范围 [0, %d]", spec.BlobCount, maxBlobCount)
	}
	if spec.BlobSizeBytes < 0 || spec.BlobSizeBytes > maxBlobSizeBytes {
		return Spec{}, fmt.Errorf("unrelated-blobs blobSizeBytes=%d 超出允许范围 [0, %d]", spec.BlobSizeBytes, maxBlobSizeBytes)
	}
	if spec.BlobCount > 0 && spec.BlobSizeBytes == 0 {
		return Spec{}, errors.New("unrelated-blobs 声明 blobCount > 0 时 blobSizeBytes 必须大于 0")
	}
	if spec.SmallFiles == 0 && spec.BlobCount == 0 {
		return Spec{}, errors.New("unrelated-blobs 至少需要生成 1 个小文件或大文件")
	}
	dirs := spec.Directories
	if len(dirs) == 0 {
		dirs = DefaultDirectories()
	}
	normalized, err := normalizeDirectories(dirs)
	if err != nil {
		return Spec{}, err
	}
	spec.Directories = normalized
	return spec, nil
}

func normalizeDirectories(rawDirs []string) ([]string, error) {
	seen := make(map[string]struct{}, len(rawDirs))
	out := make([]string, 0, len(rawDirs))
	for _, raw := range rawDirs {
		cleaned, err := cleanRelativeDir(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	if len(out) == 0 {
		return nil, errors.New("unrelated-blobs 目录列表不能为空")
	}
	return out, nil
}

func cleanRelativeDir(raw string) (string, error) {
	slash := strings.Trim(filepath.ToSlash(strings.TrimSpace(raw)), "/")
	if slash == "" || slash == "." || strings.Contains(slash, "\\") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", fmt.Errorf("unrelated-blobs 目录路径无效：%q", raw)
	}
	parts := strings.Split(slash, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("unrelated-blobs 目录路径包含非法段：%q", raw)
		}
	}
	if _, forbidden := reservedCoreRoots[strings.ToLower(slash)]; forbidden {
		return "", fmt.Errorf("unrelated-blobs 不能直接写入核心数据根目录 %q，请使用子目录或无关目录", slash)
	}
	if strings.EqualFold(parts[0], ".meta") || strings.EqualFold(parts[0], "providers") {
		return "", fmt.Errorf("unrelated-blobs 禁止写入迁移作用域或元数据目录：%q", slash)
	}
	return slash, nil
}
