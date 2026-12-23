package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
	"eucli-box/pkg/workspace"
)

func copyFile(source string, target string) error {
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("读取文件 %s 失败：%w", source, err)
	}
	if info.IsDir() {
		return fmt.Errorf("文件 %s 实际是目录", source)
	}
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("打开文件 %s 失败：%w", source, err)
	}
	defer func() { _ = input.Close() }()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("建立文件目录失败：%w", err)
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("创建文件 %s 失败：%w", target, err)
	}
	if _, copyErr := io.Copy(output, input); copyErr != nil {
		_ = output.Close()
		return fmt.Errorf("复制文件失败：%w", copyErr)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("关闭文件 %s 失败：%w", target, err)
	}
	return nil
}

func recordsForDirectory(root string) ([]types.ReleaseFileRecord, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	records := make([]types.ReleaseFileRecord, 0)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("成品目录不能包含符号链接：%s", path)
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		record, err := recordForFile(path, filepath.ToSlash(relative))
		if err != nil {
			return err
		}
		records = append(records, record)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return release.SortedFileRecords(records), nil
}

func recordForFile(path string, name string) (types.ReleaseFileRecord, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return types.ReleaseFileRecord{}, fmt.Errorf("读取 %s 失败：%w", path, err)
	}
	digest := sha256.Sum256(payload)
	return types.ReleaseFileRecord{Name: filepath.ToSlash(name), Size: int64(len(payload)), SHA256: hex.EncodeToString(digest[:])}, nil
}

func createZip(sourceDir string, target string) error {
	files, err := recordsForDirectory(sourceDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	output, err := os.Create(target)
	if err != nil {
		return fmt.Errorf("创建压缩包失败：%w", err)
	}
	archive := zip.NewWriter(output)
	for _, file := range files {
		name := filepath.ToSlash(file.Name)
		if !safeArchivePath(name) {
			_ = archive.Close()
			_ = output.Close()
			return fmt.Errorf("压缩包文件路径无效：%s", name)
		}
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o644)
		writer, err := archive.CreateHeader(header)
		if err != nil {
			_ = archive.Close()
			_ = output.Close()
			return fmt.Errorf("创建压缩包条目失败：%w", err)
		}
		payload, err := os.ReadFile(filepath.Join(sourceDir, filepath.FromSlash(name)))
		if err != nil {
			_ = archive.Close()
			_ = output.Close()
			return err
		}
		if _, err := writer.Write(payload); err != nil {
			_ = archive.Close()
			_ = output.Close()
			return fmt.Errorf("写入压缩包条目失败：%w", err)
		}
	}
	if err := archive.Close(); err != nil {
		_ = output.Close()
		return fmt.Errorf("关闭压缩包失败：%w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("关闭压缩包文件失败：%w", err)
	}
	return nil
}

func validatePackageFiles(directory string) error {
	files, err := recordsForDirectory(directory)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("成品目录为空")
	}
	for _, file := range files {
		name := filepath.ToSlash(file.Name)
		if !safeArchivePath(name) {
			return fmt.Errorf("成品包含越界路径：%s", name)
		}
		if forbiddenPackagePath(name) {
			return fmt.Errorf("成品包含禁止内容：%s", name)
		}
	}
	return nil
}

func requireRegularFile(root string, name string) error {
	if !safeArchivePath(filepath.ToSlash(name)) {
		return fmt.Errorf("文件路径无效：%s", name)
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("缺少必需文件 %s：%w", name, err)
	}
	if info.IsDir() {
		return fmt.Errorf("必需文件 %s 实际是目录", name)
	}
	return nil
}

func forbiddenPackagePath(name string) bool {
	parts := strings.Split(strings.ToLower(filepath.ToSlash(name)), "/")
	for _, part := range parts {
		switch part {
		case ".git", workspace.WorkspaceDirectory, "data", "cache", "sessions", "settings", "secrets", "credentials":
			return true
		}
		if strings.HasPrefix(part, ".env") || strings.HasSuffix(part, ".key") {
			return true
		}
	}
	return false
}

func safeArchivePath(name string) bool {
	name = filepath.ToSlash(strings.TrimSpace(name))
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func publishOutputDirectory(outputDir string, sources []string) error {
	if info, err := os.Stat(outputDir); err == nil {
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
		return "", "", fmt.Errorf("制作工作根不能为空")
	}
	outputRoot := strings.TrimSpace(outputRootValue)
	if outputRoot == "" {
		return "", "", fmt.Errorf("成品输出根不能为空")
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

func pathWithin(base string, child string) bool {
	relative, err := filepath.Rel(filepath.Clean(base), filepath.Clean(child))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func samePath(left string, right string) bool {
	left, _ = filepath.Abs(left)
	right, _ = filepath.Abs(right)
	return filepath.Clean(left) == filepath.Clean(right)
}
