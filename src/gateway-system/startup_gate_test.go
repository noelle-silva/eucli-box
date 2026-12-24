package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func TestStartupGateBlocksBusinessWhileServingLiveProgressThenCutsOver(t *testing.T) {
	gate, err := StartStartupGate(StartupGateConfig{
		Addr:       "127.0.0.1:0",
		Key:        "gate-secret",
		BoxRelease: types.EucliBoxRelease{Version: "0.1.42", DataVersion: "1.3.0"},
	}, types.BoxStartupStatus{
		Phase:          types.StartupPhaseMigrating,
		Ready:          false,
		Stage:          types.StartupStageBackingUp,
		FromVersion:    "1.2.0",
		ToVersion:      "1.3.0",
		FilesCompleted: 1,
		FilesTotal:     4,
		Percent:        15,
		Message:        "正在备份迁移涉及的数据（1/4 个文件）…",
	})
	if err != nil {
		t.Fatalf("StartStartupGate() error = %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gate.Shutdown(ctx)
	}()

	client := &http.Client{Timeout: 3 * time.Second}
	doReq := func(method string, path string, key string, body string) *http.Response {
		req, err := http.NewRequest(method, gate.Endpoint()+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set(clientVersionHeader, "0.7.15")
		req.Header.Set(clientMinimumVersionHeader, "0.1.41")
		req.Header.Set(clientMaximumVersionHeader, "0.2.0")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	// 1. 鉴权失败仍返回 401
	unauth := doReq(http.MethodGet, "/api/release", "wrong-key", "")
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauth.StatusCode)
	}

	// 2. GET /api/release 返回 200 及实时迁移进度
	relResp := doReq(http.MethodGet, "/api/release", "gate-secret", "")
	defer func() { _ = relResp.Body.Close() }()
	if relResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/release status = %d, want 200", relResp.StatusCode)
	}
	var relEnvelope struct {
		Data types.EucliBoxReleaseInfo `json:"data"`
	}
	if err := json.NewDecoder(relResp.Body).Decode(&relEnvelope); err != nil {
		t.Fatalf("decode /api/release: %v", err)
	}
	if relEnvelope.Data.Startup == nil || relEnvelope.Data.Startup.Ready || relEnvelope.Data.Startup.Percent != 15 || relEnvelope.Data.Startup.Stage != types.StartupStageBackingUp {
		t.Fatalf("unexpected startup payload: %#v", relEnvelope.Data)
	}

	// 3. 迁移期间一切业务读写全部返回 503 gateway.box_migrating
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/providers"},
		{http.MethodPost, "/api/providers"},
		{http.MethodPost, "/api/runs"},
		{http.MethodPost, "/v1/chat/completions"},
	} {
		resp := doReq(tc.method, tc.path, "gate-secret", `{}`)
		var errEnv struct {
			Error types.ErrorPayload `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errEnv)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503", tc.method, tc.path, resp.StatusCode)
		}
		if errEnv.Error.Code != "gateway.box_migrating" {
			t.Fatalf("%s %s error code = %q, want gateway.box_migrating", tc.method, tc.path, errEnv.Error.Code)
		}
	}

	// 4. 更新进度后 /api/release 立刻反映最新进度
	gate.UpdateStatus(types.BoxStartupStatus{
		Phase:         types.StartupPhaseMigrating,
		Ready:         false,
		Stage:         types.StartupStageMigrating,
		FromVersion:   "1.2.0",
		ToVersion:     "1.3.0",
		CurrentStepID: "1.2.0-to-1.3.0",
		StepIndex:     1,
		StepTotal:     1,
		Percent:       70,
		Message:       "正在迁移数据 1.2.0 → 1.3.0（第 1/1 步）…",
	})
	relResp2 := doReq(http.MethodGet, "/api/release", "gate-secret", "")
	var relEnv2 struct {
		Data types.EucliBoxReleaseInfo `json:"data"`
	}
	_ = json.NewDecoder(relResp2.Body).Decode(&relEnv2)
	_ = relResp2.Body.Close()
	if relEnv2.Data.Startup == nil || relEnv2.Data.Startup.Percent != 70 || relEnv2.Data.Startup.Stage != types.StartupStageMigrating {
		t.Fatalf("updated startup payload = %#v", relEnv2.Data.Startup)
	}

	// 5. Activate 后同一端口无缝切到真实业务路由
	realMux := http.NewServeMux()
	realMux.HandleFunc("GET /api/providers", func(w http.ResponseWriter, _ *http.Request) {
		writeData(w, http.StatusOK, []string{"p1"})
	})
	gate.Activate(realMux)

	provResp := doReq(http.MethodGet, "/api/providers", "gate-secret", "")
	_ = provResp.Body.Close()
	if provResp.StatusCode != http.StatusOK {
		t.Fatalf("after Activate GET /api/providers status = %d, want 200", provResp.StatusCode)
	}
}
