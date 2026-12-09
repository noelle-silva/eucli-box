//go:build eucli_background_access

package backgroundaccessverify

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

const defaultKey = "background-access-fixed-key"

// apiClient 只依赖 eucli-inst run 注入的端口与钥匙环境变量，
// 进程、端口与目录管理全部交给 eucli-inst。
type apiClient struct {
	apiBaseURL   string
	longTermPort int
	credential   string
	client       *http.Client
}

// newAPIClient 读取 eucli-inst 注入的网关端口、长期访问端口与测试钥匙。
func newAPIClient(t *testing.T) apiClient {
	t.Helper()
	apiPort := requiredPort(t, "EUCLI_INST_PORT_API")
	longTermPort := requiredPort(t, "EUCLI_INST_PORT_LONG_TERM")
	key := strings.TrimSpace(os.Getenv("EUCLI_BACKGROUND_ACCESS_KEY"))
	if key == "" {
		key = defaultKey
	}
	return apiClient{
		apiBaseURL:   "http://127.0.0.1:" + strconv.Itoa(apiPort),
		longTermPort: longTermPort,
		credential:   key,
		client:       &http.Client{Timeout: 30 * time.Second},
	}
}

// requiredPort 读取并校验 eucli-inst 注入的端口环境变量。
func requiredPort(t *testing.T, name string) int {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(name))
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("%s=%q 不是合法端口号，请通过 verify-background-access / eucli-inst run 启动测试", name, raw)
	}
	return port
}

func (c apiClient) call(method string, target string, body string, credential string) (int, []byte) {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		return 0, nil
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return 0, nil
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, payload
}

func (c apiClient) trustedCall(method string, path string, body string) (int, []byte) {
	return c.call(method, c.apiBaseURL+path, body, c.credential)
}

// longTermCall 通过长期端口发起请求（使用长期 Key 鉴权），
// 与网关直连入口的身份鉴权完全隔离。
func (c apiClient) longTermCall(method string, path string, body string, key string) (int, []byte) {
	target := fmt.Sprintf("http://127.0.0.1:%d%s", c.longTermPort, path)
	return c.call(method, target, body, key)
}

// dataJSON 解析响应信封中的 data 字段，格式异常时立即失败。
func (c apiClient) dataJSON(t *testing.T, status int, payload []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if status >= 200 && status < 300 {
		if err := json.Unmarshal(payload, &envelope); err != nil {
			t.Fatalf("解析响应信封失败：%v，body=%s", err, payload)
		}
	}
	if len(envelope.Data) == 0 {
		return map[string]any{}
	}
	var value map[string]any
	if err := json.Unmarshal(envelope.Data, &value); err != nil {
		t.Fatalf("解析响应 data 失败：%v，body=%s", err, payload)
	}
	return value
}

// TestBackgroundAccess 后台运行与访问设置默认验证：
// 长期端口、长期 Key、权限隔离与旧配置转换。
func TestBackgroundAccess(t *testing.T) {
	box := newAPIClient(t)

	t.Run("长期端口列表初始为空", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodGet, "/api/access/persistent-ports", "")
		if status != http.StatusOK {
			t.Fatalf("status = %d body=%s", status, payload)
		}
		if !strings.Contains(string(payload), `"ports"`) && !strings.Contains(string(payload), `[]`) {
			t.Fatalf("端口列表响应异常：%s", payload)
		}
	})

	var portID string
	var keyID string
	var plainKey string

	t.Run("没有有效 Key 时拒绝启用端口", func(t *testing.T) {
		request := fmt.Sprintf(`{"name":"测试端口","port":%d}`, box.longTermPort)
		status, payload := box.trustedCall(http.MethodPost, "/api/access/persistent-ports", request)
		if status != http.StatusCreated {
			t.Fatalf("创建端口 status = %d body=%s", status, payload)
		}
		data := box.dataJSON(t, status, payload)
		portID = fmt.Sprint(data["id"])
		status, payload = box.trustedCall(http.MethodPut, "/api/access/persistent-ports/"+portID+"/enable", "")
		if status != http.StatusBadRequest {
			t.Fatalf("无 Key 启用端口 status = %d body=%s", status, payload)
		}
		if !strings.Contains(string(payload), "没有有效的长期 Key") {
			t.Fatalf("错误信息不明确：%s", payload)
		}
	})

	t.Run("创建长期 Key 并返回明文", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodPost, "/api/access/persistent-keys", `{"name":"测试 Key","expiresAt":null}`)
		if status != http.StatusCreated {
			t.Fatalf("创建 Key status = %d body=%s", status, payload)
		}
		data := box.dataJSON(t, status, payload)
		keyID = fmt.Sprint(data["id"])
		plainKey = fmt.Sprint(data["plainKey"])
		if keyID == "" || plainKey == "" {
			t.Fatalf("创建 Key 响应缺少 id/plainKey：%s", payload)
		}
	})

	t.Run("启用端口成功并开放监听", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodPut, "/api/access/persistent-ports/"+portID+"/enable", "")
		if status != http.StatusOK {
			t.Fatalf("启用端口 status = %d body=%s", status, payload)
		}
		data := box.dataJSON(t, status, payload)
		if fmt.Sprint(data["actualState"]) != "running" {
			t.Fatalf("端口实际状态 = %v", data["actualState"])
		}
	})

	t.Run("长期 Key 鉴权通过", func(t *testing.T) {
		status, payload := box.longTermCall(http.MethodGet, "/api/release", "", plainKey)
		if status != http.StatusOK {
			t.Fatalf("长期端口 Key 访问 status = %d body=%s", status, payload)
		}
	})

	t.Run("错误 Key 鉴权失败", func(t *testing.T) {
		status, _ := box.longTermCall(http.MethodGet, "/api/release", "", "wrong-key")
		if status != http.StatusUnauthorized {
			t.Fatalf("错误 Key status = %d，期望 401", status)
		}
	})

	t.Run("长期 Key 无权管理访问设置", func(t *testing.T) {
		status, payload := box.longTermCall(http.MethodGet, "/api/access/persistent-keys", "", plainKey)
		if status != http.StatusForbidden {
			t.Fatalf("长期 Key 管理访问设置 status = %d body=%s", status, payload)
		}
		if !strings.Contains(string(payload), "长期 Key 无权管理访问设置") {
			t.Fatalf("错误信息不明确：%s", payload)
		}
	})

	t.Run("查看和复制完整 Key", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodGet, "/api/access/persistent-keys/"+keyID+"/reveal", "")
		if status != http.StatusOK {
			t.Fatalf("查看 Key status = %d body=%s", status, payload)
		}
		if !strings.Contains(string(payload), plainKey) {
			t.Fatalf("查看 Key 未返回明文：%s", payload)
		}
	})

	t.Run("停用 Key 后鉴权失败", func(t *testing.T) {
		status, _ := box.trustedCall(http.MethodPut, "/api/access/persistent-keys/"+keyID+"/disable", "")
		if status != http.StatusOK {
			t.Fatalf("停用 Key status = %d", status)
		}
		status, _ = box.longTermCall(http.MethodGet, "/api/release", "", plainKey)
		if status != http.StatusUnauthorized {
			t.Fatalf("停用后 status = %d，期望 401", status)
		}
	})

	t.Run("重新启用 Key 并设置有效期", func(t *testing.T) {
		status, _ := box.trustedCall(http.MethodPut, "/api/access/persistent-keys/"+keyID+"/enable", "")
		if status != http.StatusOK {
			t.Fatalf("启用 Key status = %d", status)
		}
		expired := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
		status, _ = box.trustedCall(http.MethodPut, "/api/access/persistent-keys/"+keyID+"/expiration", `{"expiresAt":"`+expired+`"}`)
		if status != http.StatusOK {
			t.Fatalf("设置有效期 status = %d", status)
		}
		status, _ = box.longTermCall(http.MethodGet, "/api/release", "", plainKey)
		if status != http.StatusUnauthorized {
			t.Fatalf("过期 Key status = %d，期望 401", status)
		}
	})

	t.Run("删除 Key 后鉴权失败", func(t *testing.T) {
		status, _ := box.trustedCall(http.MethodDelete, "/api/access/persistent-keys/"+keyID, "")
		if status != http.StatusNoContent {
			t.Fatalf("删除 Key status = %d", status)
		}
		status, _ = box.longTermCall(http.MethodGet, "/api/release", "", plainKey)
		if status != http.StatusUnauthorized {
			t.Fatalf("删除后 status = %d，期望 401", status)
		}
	})

	t.Run("停用和删除端口", func(t *testing.T) {
		status, _ := box.trustedCall(http.MethodPut, "/api/access/persistent-ports/"+portID+"/disable", "")
		if status != http.StatusOK {
			t.Fatalf("停用端口 status = %d", status)
		}
		status, _ = box.trustedCall(http.MethodDelete, "/api/access/persistent-ports/"+portID, "")
		if status != http.StatusNoContent {
			t.Fatalf("删除端口 status = %d", status)
		}
	})

	t.Run("业务端信息接口", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodGet, "/api/box/info", "")
		if status != http.StatusOK {
			t.Fatalf("box info status = %d body=%s", status, payload)
		}
		if !strings.Contains(string(payload), "version") {
			t.Fatalf("box info 缺少版本：%s", payload)
		}
	})

	t.Run("业务端关闭接口已随客户端解耦移除", func(t *testing.T) {
		status, _ := box.trustedCall(http.MethodPost, "/api/box/shutdown", `{}`)
		if status != http.StatusNotFound {
			t.Fatalf("关闭接口 status = %d，期望 404", status)
		}
	})
}

// TestBackgroundAccessExperience 后台访问体验准备：访问设置界面链路。
func TestBackgroundAccessExperience(t *testing.T) {
	box := newAPIClient(t)

	t.Run("创建 Key 并查看", func(t *testing.T) {
		status, payload := box.trustedCall(http.MethodPost, "/api/access/persistent-keys", `{"name":"体验 Key","expiresAt":null}`)
		if status != http.StatusCreated {
			t.Fatalf("创建 Key status = %d body=%s", status, payload)
		}
		data := box.dataJSON(t, status, payload)
		plainKey := fmt.Sprint(data["plainKey"])
		if plainKey == "" {
			t.Fatalf("创建 Key 未返回明文")
		}
		status, _ = box.trustedCall(http.MethodGet, "/api/access/persistent-keys/"+fmt.Sprint(data["id"])+"/reveal", "")
		if status != http.StatusOK {
			t.Fatalf("查看 Key status = %d", status)
		}
	})

	t.Run("创建端口并启用", func(t *testing.T) {
		request := fmt.Sprintf(`{"name":"体验端口","port":%d}`, box.longTermPort)
		status, payload := box.trustedCall(http.MethodPost, "/api/access/persistent-ports", request)
		if status != http.StatusCreated {
			t.Fatalf("创建端口 status = %d body=%s", status, payload)
		}
		data := box.dataJSON(t, status, payload)
		status, _ = box.trustedCall(http.MethodPut, "/api/access/persistent-ports/"+fmt.Sprint(data["id"])+"/enable", "")
		if status != http.StatusOK {
			t.Fatalf("启用端口 status = %d", status)
		}
	})
}
