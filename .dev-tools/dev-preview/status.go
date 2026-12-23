package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devtools/eucli-testdata/presets"
)

const (
	// AppName 是当前被预览应用的名称。
	AppName = "eucli-box"
	// DefaultPreset 是零参数启动时使用的默认测试数据预设。
	DefaultPreset = presets.StudioShowcase
	// PresetNone 表示不预灌测试数据、以空库启动。
	PresetNone = "none"
)

// supportedPresets 声明 dev-preview 支持的全部测试数据预设名称。
var supportedPresets = []string{
	presets.StudioShowcase,
	presets.DevRich,
	presets.Stress,
	PresetNone,
}

// ReadyStatus 是服务就绪且鉴权探活通过后输出的扁平单行 JSON 状态对象。
type ReadyStatus struct {
	App       string `json:"app"`
	Branch    string `json:"branch"`
	Instance  string `json:"instance"`
	PID       int    `json:"pid"`
	DataDir   string `json:"dataDir"`
	URL       string `json:"url"`
	Port      int    `json:"port"`
	AccessKey string `json:"accessKey"`
	Preset    string `json:"preset"`
}

// MarshalStatusCompact 将就绪状态编码为不含换行与 HTML 转义的单行紧凑 JSON。
func MarshalStatusCompact(status ReadyStatus) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(status); err != nil {
		return nil, fmt.Errorf("编码就绪状态失败：%w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\r\n"), nil
}

// WriteReadyFileAtomic 将就绪状态 JSON 原子写入目标路径。
func WriteReadyFileAtomic(targetPath string, status ReadyStatus) error {
	cleanPath := filepath.Clean(strings.TrimSpace(targetPath))
	if cleanPath == "" || cleanPath == "." {
		return fmt.Errorf("ready-file 路径无效：%q", targetPath)
	}
	parentDir := filepath.Dir(cleanPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return fmt.Errorf("创建 ready-file 目录 %s 失败：%w", parentDir, err)
	}
	payload, err := MarshalStatusCompact(status)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(parentDir, ".dev-preview-ready-*.tmp")
	if err != nil {
		return fmt.Errorf("创建 ready-file 临时文件失败：%w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("写入 ready-file 临时文件失败：%w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("刷盘 ready-file 临时文件失败：%w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("关闭 ready-file 临时文件失败：%w", err)
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return fmt.Errorf("原子替换 ready-file %s 失败：%w", cleanPath, err)
	}
	cleanupTmp = false
	return nil
}
