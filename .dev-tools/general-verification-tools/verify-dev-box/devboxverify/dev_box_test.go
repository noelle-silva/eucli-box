//go:build eucli_devbox

package devboxverify

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const defaultDevBoxKey = "devbox-verify-key"

type apiClient struct {
	baseURL string
	client  *http.Client
}

// newAPIClient 只依赖 eucli-inst run 注入的端口环境变量，进程与目录管理全部交给 eucli-inst。
func newAPIClient(t *testing.T) apiClient {
	t.Helper()
	rawPort := strings.TrimSpace(os.Getenv("EUCLI_INST_PORT_API"))
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("EUCLI_INST_PORT_API=%q 不是合法端口号，请通过 verify-dev-box / eucli-inst run 启动测试", rawPort)
	}
	return apiClient{
		baseURL: "http://127.0.0.1:" + strconv.Itoa(port),
		client:  &http.Client{Timeout: 30 * time.Second},
	}
}

func (c apiClient) get(t *testing.T, path string, key string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		t.Fatalf("构造请求 %s 失败：%v", path, err)
	}
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(request)
	if err != nil {
		t.Fatalf("请求 %s 失败：%v", path, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取 %s 响应失败：%v", path, err)
	}
	return response.StatusCode, payload
}

func (c apiClient) data(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("解析响应失败：%v，body=%s", err, payload)
	}
	if len(envelope.Data) == 0 {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		t.Fatalf("解析响应 data 失败：%v，body=%s", err, payload)
	}
	return data
}

// TestDevBox 验证开发态链路：eucli-inst 托管实例的业务端健康、安装来源按类别可读与错误 Key 鉴权。
func TestDevBox(t *testing.T) {
	box := newAPIClient(t)
	key := strings.TrimSpace(os.Getenv("EUCLI_DEV_BOX_KEY"))
	if key == "" {
		key = defaultDevBoxKey
	}

	t.Run("业务端健康与版本", func(t *testing.T) {
		status, payload := box.get(t, "/api/release", key)
		if status != http.StatusOK {
			t.Fatalf("release status = %d body=%s", status, payload)
		}
		data := box.data(t, payload)
		if data["version"] == nil || data["version"] == "" {
			t.Fatalf("release 缺少版本：%s", payload)
		}
	})

	t.Run("工具与插件安装来源按类别各自可读", func(t *testing.T) {
		status, payload := box.get(t, "/api/install-source/tool", key)
		if status != http.StatusOK {
			t.Fatalf("install-source status = %d body=%s", status, payload)
		}
		if data := box.data(t, payload); fmt.Sprint(data["source"]) != "official" {
			t.Fatalf("工具 install-source source = %v，期望 official", data["source"])
		}

		status, payload = box.get(t, "/api/install-source/plugin", key)
		if status != http.StatusOK {
			t.Fatalf("plugin install-source status = %d body=%s", status, payload)
		}
		if data := box.data(t, payload); fmt.Sprint(data["source"]) != "official" {
			t.Fatalf("插件 install-source source = %v，期望 official", data["source"])
		}
	})

	t.Run("错误 Key 鉴权失败", func(t *testing.T) {
		status, payload := box.get(t, "/api/release", "wrong-key")
		if status != http.StatusUnauthorized {
			t.Fatalf("错误 Key status = %d，期望 401 body=%s", status, payload)
		}
	})
}
