package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/release"
)

const releaseRelativePath = "internal/boxrelease/release.json"

// FindRepoRoot 从 start 目录向上查找包含 internal/boxrelease/release.json 的仓库根。
// start 为空时从当前工作目录开始。
func FindRepoRoot(start string) (string, error) {
	begin := strings.TrimSpace(start)
	if begin == "" {
		begin = "."
	}
	resolved, err := resolveExistingPath(begin)
	if err != nil {
		return "", fmt.Errorf("解析起始目录失败：%w", err)
	}
	if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
		resolved = filepath.Dir(resolved)
	}
	current := resolved
	for {
		releasePath := filepath.Join(current, filepath.FromSlash(releaseRelativePath))
		if info, statErr := os.Stat(releasePath); statErr == nil && !info.IsDir() {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return "", fmt.Errorf("未能从 %s 向上定位 eucli-box 仓库根（缺少 %s）", resolved, releaseRelativePath)
}

// ResolveRepoRoot 校验并解析显式指定的仓库根；为空时向上自动定位。
func ResolveRepoRoot(rawRoot string) (string, error) {
	root := strings.TrimSpace(rawRoot)
	if root == "" {
		return FindRepoRoot("")
	}
	resolved, err := resolveExistingPath(root)
	if err != nil {
		return "", fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("仓库根目录不可访问：%w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("仓库根目录不是目录：%s", resolved)
	}
	releasePath := filepath.Join(resolved, filepath.FromSlash(releaseRelativePath))
	if info, err := os.Stat(releasePath); err != nil || info.IsDir() {
		return "", fmt.Errorf("仓库根目录缺少 %s：%s", releaseRelativePath, resolved)
	}
	return resolved, nil
}

// LoadDataVersion 从仓库发布资料读取权威 dataVersion，绝不硬编码版本字符串。
func LoadDataVersion(repoRoot string) (string, error) {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return "", errors.New("仓库根目录不能为空")
	}
	releasePath := filepath.Join(root, filepath.FromSlash(releaseRelativePath))
	payload, err := os.ReadFile(releasePath)
	if err != nil {
		return "", fmt.Errorf("读取仓库发布资料失败：%w", err)
	}
	var info struct {
		DataVersion string `json:"dataVersion"`
	}
	if err := json.Unmarshal(payload, &info); err != nil {
		return "", fmt.Errorf("解析仓库发布资料失败：%w", err)
	}
	dataVersion := strings.TrimSpace(info.DataVersion)
	if dataVersion == "" {
		return "", fmt.Errorf("仓库发布资料缺少 dataVersion：%s", releasePath)
	}
	if err := release.ValidateVersion(dataVersion); err != nil {
		return "", fmt.Errorf("仓库发布资料的 dataVersion 无效：%w", err)
	}
	return dataVersion, nil
}

// ResolveSafeOutDir 把输出目录解析为清理后的绝对路径，并执行安全守卫。
// 受保护路径（文件系统根、用户主目录、当前工作目录、仓库根及其内部/上级目录）
// 一律返回明确错误；校验不通过时调用方不得写盘或删盘。
func ResolveSafeOutDir(rawOutDir string, repoRoot string) (string, error) {
	outDir := strings.TrimSpace(rawOutDir)
	if outDir == "" {
		return "", errors.New("输出目录不能为空")
	}
	resolved, err := resolveExistingPath(outDir)
	if err != nil {
		return "", fmt.Errorf("解析输出目录失败：%w", err)
	}
	if isFilesystemRoot(resolved) {
		return "", fmt.Errorf("拒绝使用文件系统根目录作为输出目录：%s", resolved)
	}
	if home, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(home) != "" {
		homeResolved, resolveErr := resolveExistingPath(home)
		if resolveErr == nil && samePath(resolved, homeResolved) {
			return "", fmt.Errorf("拒绝使用当前用户主目录作为输出目录：%s", resolved)
		}
	}
	if cwd, cwdErr := os.Getwd(); cwdErr == nil && strings.TrimSpace(cwd) != "" {
		cwdResolved, resolveErr := resolveExistingPath(cwd)
		if resolveErr == nil && samePath(resolved, cwdResolved) {
			return "", fmt.Errorf("拒绝使用当前工作目录作为输出目录：%s", resolved)
		}
	}
	root := strings.TrimSpace(repoRoot)
	if root != "" {
		rootResolved, resolveErr := resolveExistingPath(root)
		if resolveErr != nil {
			return "", fmt.Errorf("解析仓库根目录失败：%w", resolveErr)
		}
		if isWithin(resolved, rootResolved) {
			return "", fmt.Errorf("输出目录不能是 eucli-box 仓库根目录或其内部路径：%s", resolved)
		}
		if isWithin(rootResolved, resolved) {
			return "", fmt.Errorf("输出目录不能是 eucli-box 仓库根目录的上级目录：%s", resolved)
		}
	}
	return resolved, nil
}

// resolveExistingPath 解析为绝对路径，并解析已存在部分（含父目录）的符号链接。
// 目录尾部尚不存在的部分原样拼接，保证 fresh 模式可以安全地预先校验。
func resolveExistingPath(rawPath string) (string, error) {
	abs, err := filepath.Abs(rawPath)
	if err != nil {
		return "", err
	}
	return resolveSymlinks(filepath.Clean(abs))
}

func resolveSymlinks(absPath string) (string, error) {
	current := absPath
	suffix := make([]string, 0, 4)
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(absPath), nil
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func isFilesystemRoot(path string) bool {
	cleaned := filepath.Clean(path)
	return filepath.Dir(cleaned) == cleaned
}

func samePath(left string, right string) bool {
	relative, err := filepath.Rel(left, right)
	return err == nil && relative == "."
}

func isWithin(path string, parent string) bool {
	relative, err := filepath.Rel(parent, path)
	if err != nil {
		return false
	}
	if relative == "." {
		return true
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
