package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"eucli-box/pkg/types"
)

const (
	mockPluginID      = "mock-provider"
	mockPluginVersion = "1.0.0"
)

// buildMockPluginArchive 在隔离临时目录内现场编译确定性供应商插件二进制并打成标准导入 ZIP 包。
func buildMockPluginArchive(ctx context.Context, repoRoot string, workDir string) (string, error) {
	binName := mockPluginID
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	stageDir := filepath.Join(workDir, "mock-plugin-stage")
	binPath := filepath.Join(stageDir, "bin", binName)
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		return "", fmt.Errorf("创建模拟插件暂存目录失败：%w", err)
	}

	build := exec.CommandContext(
		ctx, "go", "build", "-trimpath", "-o", binPath,
		"./general-verification-tools/verify-provider-plugins/mockplugin",
	)
	build.Dir = filepath.Join(repoRoot, ".dev-tools")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	var buildOut bytes.Buffer
	build.Stdout = &buildOut
	build.Stderr = &buildOut
	if err := build.Run(); err != nil {
		return "", fmt.Errorf("编译模拟供应商插件失败：%w（%s）", err, strings.TrimSpace(buildOut.String()))
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(binPath, 0o755); err != nil {
			return "", fmt.Errorf("设置模拟插件可执行权限失败：%w", err)
		}
	}

	manifest := buildMockPluginManifest("bin/" + binName)
	if err := writeJSONFile(filepath.Join(stageDir, "manifest.json"), manifest); err != nil {
		return "", fmt.Errorf("写入模拟插件 manifest.json 失败：%w", err)
	}
	if err := writeJSONFile(filepath.Join(stageDir, "config.json"), map[string]any{"region": "cn"}); err != nil {
		return "", fmt.Errorf("写入模拟插件 config.json 失败：%w", err)
	}

	archivePath := filepath.Join(workDir, fmt.Sprintf("provider-plugin-%s_%s.zip", mockPluginID, mockPluginVersion))
	if err := packDirectoryZip(stageDir, archivePath); err != nil {
		return "", fmt.Errorf("打包模拟插件 ZIP 失败：%w", err)
	}
	return archivePath, nil
}

func buildMockPluginManifest(relBinaryPath string) types.ProviderPluginManifest {
	return types.ProviderPluginManifest{
		ProtocolVersion: 1,
		ID:              mockPluginID,
		Name:            "Mock Provider Plugin",
		Description:     "Deterministic single-binary mock provider plugin for real-instance verification",
		Version:         mockPluginVersion,
		EucliBoxCompatibility: types.EucliBoxCompatibility{
			MinimumVersion:          "0.1.0",
			MaximumVersionExclusive: "0.99.0",
		},
		Hosting: types.ProviderPluginHosting{
			Start:         types.ProviderPluginStartBoot,
			Resident:      true,
			Restart:       types.ProviderPluginRestartOnFailure,
			StopTimeoutMs: 3000,
		},
		Binaries: []types.ProviderPluginBinary{{
			GOOS:   runtime.GOOS,
			GOARCH: runtime.GOARCH,
			Path:   relBinaryPath,
		}},
		DefaultProtocol: types.ProviderProtocolOpenAI,
		ConfigSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"region": map[string]any{
					"type":        "string",
					"title":       "服务区域",
					"enum":        []string{"cn", "intl"},
					"description": "模拟供应商区域选择",
				},
			},
		},
		AuthMethods: []types.ProviderPluginAuthMethod{{
			ID:          "browser",
			Type:        types.ProviderPluginAuthTypeBrowser,
			Label:       "模拟浏览器登录",
			Description: "确定性模拟交互式认证流程",
		}},
	}
}

func writeJSONFile(target string, value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(payload, '\n'), 0o644)
}

func packDirectoryZip(sourceDir string, archivePath string) error {
	out, err := os.Create(archivePath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	walkErr := filepath.WalkDir(sourceDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		if strings.HasPrefix(header.Name, "bin/") {
			header.SetMode(0o755)
		}
		writer, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, in)
		closeErr := in.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	closeZipErr := zw.Close()
	closeOutErr := out.Close()
	if walkErr != nil {
		return walkErr
	}
	if closeZipErr != nil {
		return closeZipErr
	}
	return closeOutErr
}
