// Package launchconfig 负责读取程序本体旁边可选的 launch.local.json。
//
// 有这个文件就按里面的实例名、实例根目录与端口启动；没有就按默认方式启动。
// 读取只看程序本体所在目录，与从哪个工作目录启动无关。
package launchconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FileName 是启动配置文件名，固定位于程序本体所在目录。
const FileName = "launch.local.json"

const (
	portMinValue = 1
	portMaxValue = 65535
)

// Config 是通过校验的启动配置。
type Config struct {
	Instance string
	DataDir  string
	Port     *int
}

type document struct {
	Instance *string `json:"instance"`
	DataDir  *string `json:"dataDir"`
	Port     *int    `json:"port"`
}

// LoadFromDir 从指定目录读取 launch.local.json；文件不存在时返回空配置。
func LoadFromDir(dir string) (Config, error) {
	if strings.TrimSpace(dir) == "" {
		return Config{}, nil
	}
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("读取启动配置 %s 失败：%w", path, err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("启动配置 %s 不合法：%w", path, err)
	}
	return cfg, nil
}

// Parse 解析并校验启动配置 JSON 内容。
func Parse(data []byte) (Config, error) {
	clean := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.DisallowUnknownFields()

	var doc document
	if err := dec.Decode(&doc); err != nil {
		return Config{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Config{}, errors.New("JSON 内容后存在多余数据")
	}

	var out Config
	if doc.Instance != nil {
		val := strings.TrimSpace(*doc.Instance)
		if !isValidInstance(val) {
			return Config{}, fmt.Errorf("instance %q 不合法：只能以字母或数字开头，且只含字母、数字、点、下划线、连字符", *doc.Instance)
		}
		out.Instance = val
	}
	if doc.DataDir != nil {
		val := strings.TrimSpace(*doc.DataDir)
		if val == "" || !filepath.IsAbs(val) {
			return Config{}, fmt.Errorf("dataDir %q 必须是绝对路径", *doc.DataDir)
		}
		out.DataDir = filepath.Clean(val)
	}
	if doc.Port != nil {
		if *doc.Port < portMinValue || *doc.Port > portMaxValue {
			return Config{}, fmt.Errorf("port 必须在 %d-%d 之间，实际为 %d", portMinValue, portMaxValue, *doc.Port)
		}
		p := *doc.Port
		out.Port = &p
	}
	return out, nil
}

func isValidInstance(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if i == 0 {
			if !isAlphaNum {
				return false
			}
			continue
		}
		if !isAlphaNum && ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}
