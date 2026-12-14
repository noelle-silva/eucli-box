package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
	agentruntime "eucli-box/src/agent-runtime-system"
	datastorage "eucli-box/src/data-storage-system"
	gateway "eucli-box/src/gateway-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	requestrecord "eucli-box/src/request-record-system"
)

type parallelLimitE2EStubs struct {
	relayE2EUnusedSystems
}

func (parallelLimitE2EStubs) BuildContext(ctx context.Context, roleID string, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error) {
	return types.RoleContext{}, nil
}

func (parallelLimitE2EStubs) GetToolPolicy(ctx context.Context, roleID string) (types.ToolPolicy, error) {
	return types.ToolPolicy{}, nil
}

func (parallelLimitE2EStubs) Complete(ctx context.Context, request types.ModelRequest) (types.ModelResponse, error) {
	return types.ModelResponse{}, nil
}

func (parallelLimitE2EStubs) CompleteStream(ctx context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
	return types.ModelResponse{}, nil
}

func (parallelLimitE2EStubs) NormalizeIntent(ctx context.Context, intent types.ToolIntent) (types.ToolAction, error) {
	return types.ToolAction{}, nil
}

func (parallelLimitE2EStubs) Prepare(ctx context.Context, scope types.ToolRunScope, action types.ToolAction) (types.ToolRunPlan, error) {
	return types.ToolRunPlan{}, nil
}

func (parallelLimitE2EStubs) ApplyConfirmation(ctx context.Context, plan types.ToolRunPlan, confirmation types.ToolConfirmation) (types.ToolRunPlan, error) {
	return plan, nil
}

func (parallelLimitE2EStubs) Execute(ctx context.Context, plan types.ToolRunPlan) (types.ToolResult, error) {
	return types.ToolResult{}, nil
}

func (parallelLimitE2EStubs) ExecuteWithOutputUpdate(ctx context.Context, plan types.ToolRunPlan, onUpdate func(update types.ToolOutputUpdate)) (types.ToolResult, error) {
	return types.ToolResult{}, nil
}

func (parallelLimitE2EStubs) ResolvePromptMessages(ctx context.Context, messages []types.PromptMessage) ([]types.PromptMessage, error) {
	return messages, nil
}

func newParallelLimitE2EGateway(t *testing.T, root string) gateway.System {
	t.Helper()
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(context.Background(), root, datastorage.StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: root})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if err := storage.Initialize(context.Background()); err != nil {
		t.Fatalf("storage.Initialize() error = %v", err)
	}
	network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: time.Minute})
	if err != nil {
		t.Fatalf("networkrequest.NewSystem() error = %v", err)
	}
	records, err := requestrecord.NewSystem(network, storage)
	if err != nil {
		t.Fatalf("requestrecord.NewSystem() error = %v", err)
	}
	provider, err := modelprovider.NewSystem(modelprovider.Config{}, records, storage)
	if err != nil {
		t.Fatalf("modelprovider.NewSystem() error = %v", err)
	}
	stubs := parallelLimitE2EStubs{}
	runtime, err := agentruntime.NewSystem(agentruntime.Config{}, storage, stubs, stubs, stubs, stubs)
	if err != nil {
		t.Fatalf("agentruntime.NewSystem() error = %v", err)
	}
	gw, err := gateway.NewSystem(gateway.Config{
		Addr:           "127.0.0.1:0",
		SessionChanges: storage,
	}, runtime, storage, storage, storage, provider, stubs, storage, storage, storage, stubs, stubs, stubs, stubs, records, storage, storage, storage)
	if err != nil {
		t.Fatalf("gateway.NewSystem() error = %v", err)
	}
	return gw
}

// TestToolParallelLimitGatewayRuntimeStorageE2E 串联真实网关、运行时与落盘存储，
// 验证默认 14、合法修改落盘与跨重启读回、超大值无封顶以及非法值 400 不破坏旧值。
func TestToolParallelLimitGatewayRuntimeStorageE2E(t *testing.T) {
	root := t.TempDir()
	gw := newParallelLimitE2EGateway(t, root)

	decode := func(t *testing.T, rec *httptest.ResponseRecorder) types.ToolParallelLimitConfig {
		t.Helper()
		var payload struct {
			Data types.ToolParallelLimitConfig `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode body=%s err=%v", rec.Body.String(), err)
		}
		return payload.Data
	}

	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil))
	if rec.Code != http.StatusOK || decode(t, rec).MaxParallelTools != 14 {
		t.Fatalf("initial GET status=%d body=%s, want 200 with 14", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(`{"maxParallelTools":24}`)))
	if rec.Code != http.StatusOK || decode(t, rec).MaxParallelTools != 24 {
		t.Fatalf("PUT 24 status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 模拟进程重启：用同一数据目录新建全栈实例，确认 24 真实落盘保留。
	restarted := newParallelLimitE2EGateway(t, root)
	rec = httptest.NewRecorder()
	restarted.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil))
	if rec.Code != http.StatusOK || decode(t, rec).MaxParallelTools != 24 {
		t.Fatalf("restarted GET status=%d body=%s, want 24", rec.Code, rec.Body.String())
	}

	// 非法写入一律 400，且磁盘仍保持 24。
	for _, raw := range []string{`{"maxParallelTools":0}`, `{"maxParallelTools":-2}`, `{}`, `{"maxParallelTools":2.5}`} {
		rec = httptest.NewRecorder()
		restarted.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(raw)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s status=%d body=%s, want 400", raw, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	restarted.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tools/parallel-limit/config", nil))
	if rec.Code != http.StatusOK || decode(t, rec).MaxParallelTools != 24 {
		t.Fatalf("after invalid PUTs GET status=%d body=%s, want 24", rec.Code, rec.Body.String())
	}

	// 超大值不设限。
	rec = httptest.NewRecorder()
	restarted.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/tools/parallel-limit/config", strings.NewReader(`{"maxParallelTools":250000}`)))
	if rec.Code != http.StatusOK || decode(t, rec).MaxParallelTools != 250000 {
		t.Fatalf("PUT 250000 status=%d body=%s", rec.Code, rec.Body.String())
	}
}
