package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"eucli-box/pkg/types"
)

func TestToolParallelLimitRoutesDefaultsSaveAndValidation(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	// 1. 默认读取应返回 14。
	getReq := httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil)
	getRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET default status = %d body=%s", getRec.Code, getRec.Body.String())
	}
	var loaded struct {
		Data types.ToolParallelLimitConfig `json:"data"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &loaded); err != nil {
		t.Fatalf("decode GET default body=%s err=%v", getRec.Body.String(), err)
	}
	if loaded.Data.MaxParallelTools != types.ToolParallelLimitDefault {
		t.Fatalf("GET default maxParallelTools = %d, want %d", loaded.Data.MaxParallelTools, types.ToolParallelLimitDefault)
	}

	// 2. 合法正整数（1 / 14 / 32 / 1000000，无最大封顶）均可保存并往返一致。
	for _, valid := range []int{1, 14, 32, 1000000} {
		body := `{"maxParallelTools":` + itoa(valid) + `}`
		putReq := httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(body))
		putRec := httptest.NewRecorder()
		system.Handler().ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK {
			t.Fatalf("PUT(%d) status = %d body=%s", valid, putRec.Code, putRec.Body.String())
		}
		var saved struct {
			Data types.ToolParallelLimitConfig `json:"data"`
		}
		if err := json.Unmarshal(putRec.Body.Bytes(), &saved); err != nil {
			t.Fatalf("decode PUT(%d) err=%v", valid, err)
		}
		if saved.Data.MaxParallelTools != valid {
			t.Fatalf("PUT(%d) returned %d", valid, saved.Data.MaxParallelTools)
		}

		verifyRec := httptest.NewRecorder()
		system.Handler().ServeHTTP(verifyRec, httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil))
		var verified struct {
			Data types.ToolParallelLimitConfig `json:"data"`
		}
		if err := json.Unmarshal(verifyRec.Body.Bytes(), &verified); err != nil {
			t.Fatalf("decode verify GET(%d) err=%v", valid, err)
		}
		if verified.Data.MaxParallelTools != valid {
			t.Fatalf("verify GET(%d) = %d", valid, verified.Data.MaxParallelTools)
		}
	}

	// 先钉住一个已知值 22，再验证所有非法输入全部 400 且绝不覆盖旧值。
	seedRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(seedRec, httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(`{"maxParallelTools":22}`)))
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed PUT(22) status = %d body=%s", seedRec.Code, seedRec.Body.String())
	}

	invalidPayloads := []struct {
		name string
		body string
	}{
		{name: "zero", body: `{"maxParallelTools":0}`},
		{name: "negative", body: `{"maxParallelTools":-3}`},
		{name: "empty object", body: `{}`},
		{name: "float", body: `{"maxParallelTools":14.5}`},
		{name: "string", body: `{"maxParallelTools":"14"}`},
		{name: "unknown field", body: `{"maxParallelTools":14,"extra":1}`},
		{name: "malformed json", body: `{bad`},
	}
	for _, tc := range invalidPayloads {
		rec := httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT invalid(%s) status = %d body=%s, want 400", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 确认旧值 22 毫发无损。
	checkRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(checkRec, httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil))
	var after struct {
		Data types.ToolParallelLimitConfig `json:"data"`
	}
	if err := json.Unmarshal(checkRec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode check GET err=%v", err)
	}
	if after.Data.MaxParallelTools != 22 {
		t.Fatalf("config after invalid PUTs = %d, want 22", after.Data.MaxParallelTools)
	}
}

func TestToolParallelLimitRoutesRequireAuth(t *testing.T) {
	fakes := newGatewayFakes()
	access := &fakeGatewayAccess{}
	system := newAccessTestGateway(t, fakes, access)

	getRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(getRec, accessRequest(http.MethodGet, "/api/tools/parallel-limit/config", ""))
	if getRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without key status = %d body=%s, want 401", getRec.Code, getRec.Body.String())
	}

	putRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(putRec, accessRequestWithBody(http.MethodPut, "/api/tools/parallel-limit/config", "", `{"maxParallelTools":20}`))
	if putRec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT without key status = %d body=%s, want 401", putRec.Code, putRec.Body.String())
	}
}

func itoa(n int) string {
	data, _ := json.Marshal(n)
	return string(data)
}
