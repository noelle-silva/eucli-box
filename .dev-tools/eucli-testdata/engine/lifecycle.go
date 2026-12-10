package engine

import (
	"errors"
	"fmt"
	"os"
)

// Clean 在目标目录存在合法生成器批次清单时安全删除整个目录。
// 清单缺失或 tool 标识不符时明确拒绝，绝不误删真实业务目录。
func Clean(request CleanRequest) (CleanResult, error) {
	repoRoot, err := ResolveRepoRoot(request.RepoRoot)
	if err != nil {
		return CleanResult{}, err
	}
	outDir, err := ResolveSafeOutDir(request.OutDir, repoRoot)
	if err != nil {
		return CleanResult{}, err
	}
	manifest, found, err := ReadManifest(outDir)
	if err != nil {
		return CleanResult{}, err
	}
	if !found {
		return CleanResult{}, errors.New("目标目录不存在 .testdata-manifest.json，拒绝删除")
	}
	if manifest.Tool != ToolName {
		return CleanResult{}, fmt.Errorf("批次清单 tool 字段为 %q，不是 %q，拒绝删除", manifest.Tool, ToolName)
	}
	if err := os.RemoveAll(outDir); err != nil {
		return CleanResult{}, fmt.Errorf("清理目标目录失败：%w", err)
	}
	return CleanResult{OK: true, OutDir: outDir, Removed: true}, nil
}

// prepareOutDir 按写入模式准备目标目录。
// 第二个返回值表示目录是否由本次调用创建（reset 重建也计入），
// 供生成失败时回滚本次新建的目录；append 返回既有清单。
func prepareOutDir(outDir string, mode WriteMode) (Manifest, bool, error) {
	info, statErr := os.Stat(outDir)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return Manifest{}, false, fmt.Errorf("检查目标目录失败：%w", statErr)
	}
	if exists && !info.IsDir() {
		return Manifest{}, false, fmt.Errorf("目标路径不是目录：%s", outDir)
	}
	switch mode {
	case WriteModeFresh:
		return prepareFreshDir(outDir, exists)
	case WriteModeReset:
		return prepareResetDir(outDir, exists)
	case WriteModeAppend:
		return prepareAppendDir(outDir, exists)
	default:
		return Manifest{}, false, fmt.Errorf("未知写入模式：%q", mode)
	}
}

func prepareFreshDir(outDir string, exists bool) (Manifest, bool, error) {
	if exists {
		empty, err := dirIsEmpty(outDir)
		if err != nil {
			return Manifest{}, false, fmt.Errorf("检查目标目录失败：%w", err)
		}
		if !empty {
			return Manifest{}, false, errors.New("目标目录非空，请指定 --reset 清空重建或 --append 增量追加")
		}
		return Manifest{}, false, nil
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return Manifest{}, false, fmt.Errorf("创建目标目录失败：%w", err)
	}
	return Manifest{}, true, nil
}

func prepareResetDir(outDir string, exists bool) (Manifest, bool, error) {
	if !exists {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return Manifest{}, false, fmt.Errorf("创建目标目录失败：%w", err)
		}
		return Manifest{}, true, nil
	}
	empty, err := dirIsEmpty(outDir)
	if err != nil {
		return Manifest{}, false, fmt.Errorf("检查目标目录失败：%w", err)
	}
	if empty {
		return Manifest{}, false, nil
	}
	manifest, found, err := ReadManifest(outDir)
	if err != nil {
		return Manifest{}, false, fmt.Errorf("目标目录非空且批次清单无效，拒绝清空：%w", err)
	}
	if !found {
		return Manifest{}, false, errors.New("目标目录非空且不存在 .testdata-manifest.json，拒绝清空；请先手动确认并移走非生成器目录")
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, false, fmt.Errorf("目标目录的批次清单不合法，拒绝清空：%w", err)
	}
	if err := os.RemoveAll(outDir); err != nil {
		return Manifest{}, false, fmt.Errorf("清空目标目录失败：%w", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return Manifest{}, false, fmt.Errorf("重建目标目录失败：%w", err)
	}
	return Manifest{}, true, nil
}

func prepareAppendDir(outDir string, exists bool) (Manifest, bool, error) {
	if !exists {
		return Manifest{}, false, errors.New("增量追加要求目标目录已存在且包含合法的 .testdata-manifest.json")
	}
	manifest, found, err := ReadManifest(outDir)
	if err != nil {
		return Manifest{}, false, fmt.Errorf("读取既有批次清单失败：%w", err)
	}
	if !found {
		return Manifest{}, false, errors.New("目标目录缺少 .testdata-manifest.json，无法增量追加；请先使用 fresh 生成")
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, false, fmt.Errorf("既有批次清单不合法，无法增量追加：%w", err)
	}
	return manifest, false, nil
}

func dirIsEmpty(outDir string) (bool, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}
