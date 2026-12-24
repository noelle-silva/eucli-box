package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"eucli-box/pkg/types"
)

type fakeGatewayProviderPlugins struct {
	list        []types.ProviderPluginSummary
	detail      types.ProviderPluginView
	reordered   []string
	authStarted types.ProviderPluginAuthStartRequest
	authPolled  types.ProviderPluginAuthPollRequest
	loggedOut   bool
}

func (f *fakeGatewayProviderPlugins) ListPlugins(_ context.Context) ([]types.ProviderPluginSummary, error) {
	return f.list, nil
}

func (f *fakeGatewayProviderPlugins) ReorderPlugins(_ context.Context, pluginIDs []string) error {
	f.reordered = append([]string(nil), pluginIDs...)
	return nil
}

func (f *fakeGatewayProviderPlugins) LoadPlugin(_ context.Context, _ string) (types.ProviderPluginView, error) {
	return f.detail, nil
}

func (f *fakeGatewayProviderPlugins) EnablePlugin(_ context.Context, _ string) (types.ProviderPluginView, error) {
	f.detail.Enabled = true
	return f.detail, nil
}

func (f *fakeGatewayProviderPlugins) DisablePlugin(_ context.Context, _ string) (types.ProviderPluginView, error) {
	f.detail.Enabled = false
	return f.detail, nil
}

func (f *fakeGatewayProviderPlugins) StartAuth(_ context.Context, _ string, _ string, _ map[string]any, req types.ProviderPluginAuthStartRequest) (types.ProviderPluginAuthResult, error) {
	f.authStarted = req
	return types.ProviderPluginAuthResult{
		Status:          types.ProviderPluginAuthStatePending,
		AuthSessionID:   "auth-1",
		VerificationURL: "https://example.test/auth",
	}, nil
}

func (f *fakeGatewayProviderPlugins) PollAuth(_ context.Context, _ string, _ string, _ map[string]any, req types.ProviderPluginAuthPollRequest) (types.ProviderPluginAuthResult, error) {
	f.authPolled = req
	return types.ProviderPluginAuthResult{
		Status:        types.ProviderPluginAuthStateCompleted,
		AuthSessionID: req.AuthSessionID,
		Authenticated: true,
		AccountLabel:  "user@workbuddy",
	}, nil
}

func (f *fakeGatewayProviderPlugins) AuthStatus(_ context.Context, _ string, _ string, _ map[string]any) (types.ProviderPluginAuthStatus, error) {
	return types.ProviderPluginAuthStatus{Authenticated: !f.loggedOut, AccountLabel: "user@workbuddy"}, nil
}

func (f *fakeGatewayProviderPlugins) LogoutAuth(_ context.Context, _ string, _ string, _ map[string]any) error {
	f.loggedOut = true
	return nil
}

func (f *fakeGatewayProviderPlugins) InstallPlugin(_ context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}, Status: types.ArtifactStatusDownloading}, nil
}

func (f *fakeGatewayProviderPlugins) ImportPluginPackage(_ context.Context, _ string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: "workbuddy"}, Status: types.ArtifactStatusPreparing}, nil
}

func (f *fakeGatewayProviderPlugins) UpdatePlugin(_ context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}, Status: types.ArtifactStatusDownloading}, nil
}

func (f *fakeGatewayProviderPlugins) PluginInstallState(_ context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}, Status: types.ArtifactStatusActive, Installed: true}, nil
}

func (f *fakeGatewayProviderPlugins) CancelPluginOperation(_ context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}, Status: types.ArtifactStatusCancelled}, nil
}

func (f *fakeGatewayProviderPlugins) ListPluginOperations(_ context.Context) ([]types.ArtifactInstallState, error) {
	return []types.ArtifactInstallState{{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: "workbuddy"}, Status: types.ArtifactStatusDownloading}}, nil
}

func (f *fakeGatewayProviderPlugins) PluginActivity(_ context.Context, pluginID string) (types.ArtifactActivityState, error) {
	return types.ArtifactActivityState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}}, nil
}

func TestProviderPluginGatewayRoutesAndAuthFlow(t *testing.T) {
	fakes := newGatewayFakes()
	fakes.providers.providers["wb-1"] = types.Provider{
		ID:             "wb-1",
		Name:           "WorkBuddy 1",
		ConnectionMode: types.ProviderConnectionModePlugin,
		PluginID:       "workbuddy",
		PluginConfig:   map[string]any{"edition": "china"},
	}
	fakes.providers.providers["api-1"] = types.Provider{
		ID:             "api-1",
		Name:           "API 1",
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        "https://api.example.com/v1",
		Protocol:       types.ProviderProtocolOpenAI,
	}
	pplugins := &fakeGatewayProviderPlugins{
		list:   []types.ProviderPluginSummary{{ID: "workbuddy", Name: "WorkBuddy", Status: types.ProviderPluginStatusActive, Enabled: true}},
		detail: types.ProviderPluginView{ID: "workbuddy", Name: "WorkBuddy", Status: types.ProviderPluginStatusActive, Enabled: true},
	}

	gw := newTestGatewayWithConfig(t, fakes, Config{
		Addr:            "127.0.0.1:0",
		Key:             "test-key",
		BoxVersion:      "0.1.39",
		ProviderPlugins: pplugins,
		SessionChanges:  fakes.sessionChanges,
	})

	doReq := func(method string, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer test-key")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		return rec
	}

	if rec := doReq(http.MethodGet, "/api/provider-plugins", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/provider-plugins status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/provider-plugins/workbuddy", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/provider-plugins/workbuddy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/provider-plugins/workbuddy/disable", nil); rec.Code != http.StatusOK || pplugins.detail.Enabled {
		t.Fatalf("disable status=%d enabled=%v", rec.Code, pplugins.detail.Enabled)
	}
	if rec := doReq(http.MethodPut, "/api/provider-plugins/workbuddy/enable", nil); rec.Code != http.StatusOK || !pplugins.detail.Enabled {
		t.Fatalf("enable status=%d enabled=%v", rec.Code, pplugins.detail.Enabled)
	}
	// API 模式供应商禁止调用插件认证路由
	if rec := doReq(http.MethodGet, "/api/providers/api-1/plugin-auth/status", nil); rec.Code == http.StatusOK {
		t.Fatalf("expected non-plugin provider auth status to fail, got 200")
	}
	// 插件模式供应商完整认证流程
	if rec := doReq(http.MethodPost, "/api/providers/wb-1/plugin-auth/start", types.ProviderPluginAuthStartRequest{MethodID: "browser"}); rec.Code != http.StatusOK {
		t.Fatalf("auth start status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/providers/wb-1/plugin-auth/poll", types.ProviderPluginAuthPollRequest{AuthSessionID: "auth-1"}); rec.Code != http.StatusOK {
		t.Fatalf("auth poll status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/providers/wb-1/plugin-auth/status", nil); rec.Code != http.StatusOK {
		t.Fatalf("auth status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/providers/wb-1/plugin-auth/logout", map[string]any{}); rec.Code != http.StatusOK || !pplugins.loggedOut {
		t.Fatalf("auth logout status=%d loggedOut=%v", rec.Code, pplugins.loggedOut)
	}
	// 统一操作列表包含供应商插件任务
	if rec := doReq(http.MethodGet, "/api/artifact-operations", nil); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"provider-plugin"`)) {
		t.Fatalf("artifact-operations status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSaveProviderGatewayDualModeValidation(t *testing.T) {
	fakes := newGatewayFakes()
	gw := newTestGatewayWithConfig(t, fakes, Config{
		Addr:           "127.0.0.1:0",
		Key:            "test-key",
		BoxVersion:     "0.1.39",
		SessionChanges: fakes.sessionChanges,
	})

	postProvider := func(body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(body)
		req := httptest.NewRequest(http.MethodPost, "/api/providers", &buf)
		req.Header.Set("Authorization", "Bearer test-key")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 插件模式不填 baseUrl 与 protocol 应允许保存
	if rec := postProvider(map[string]any{
		"id":             "zen-1",
		"name":           "Zen Free",
		"connectionMode": "provider_plugin",
		"pluginId":       "opencode-zen-free",
		"pluginConfig":   map[string]any{},
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("plugin provider save status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 插件模式缺少 pluginId 必须拒绝
	if rec := postProvider(map[string]any{
		"id":             "zen-missing-plugin",
		"name":           "Broken Plugin Provider",
		"connectionMode": "provider_plugin",
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when pluginId missing, got %d body=%s", rec.Code, rec.Body.String())
	}

	// API 模式缺少 baseUrl 必须拒绝
	if rec := postProvider(map[string]any{
		"id":             "api-missing-url",
		"name":           "Broken API Provider",
		"connectionMode": "api",
		"protocol":       "openai",
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when api baseUrl missing, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 缺少或非法 connectionMode 必须快速失败
	for _, rawMode := range []string{"", "legacy"} {
		if rec := postProvider(map[string]any{
			"id":             "bad-mode",
			"name":           "Bad Mode",
			"connectionMode": rawMode,
			"baseUrl":        "https://api.example.com/v1",
			"protocol":       "openai",
		}); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for connectionMode=%q, got %d body=%s", rawMode, rec.Code, rec.Body.String())
		}
	}
}
