package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"eucli-box/internal/boxrelease"
	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/installsource"
	"eucli-box/pkg/types"
	"eucli-box/pkg/workspaceprompt"
)

func TestStartRunRoute(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","message":"hello"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.Message != "hello" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

// TestToolWorkDirectoryRoutes 验证工具默认工作目录配置的读取与保存路由。
func TestToolWorkDirectoryRoutes(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())

	getReq := httptest.NewRequest(http.MethodGet, "/api/tools/work-directory", nil)
	getRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d body=%s", getRec.Code, getRec.Body.String())
	}
	var loadResponse struct {
		Data types.ToolWorkDirectoryConfig `json:"data"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &loadResponse); err != nil {
		t.Fatalf("decode GET response error = %v", err)
	}
	if loadResponse.Data.Directory != types.DefaultToolWorkDirectory() {
		t.Fatalf("default directory = %q", loadResponse.Data.Directory)
	}

	wantDirectory := filepath.Join(t.TempDir(), "ai-tools")
	bodyPayload, err := json.Marshal(map[string]string{"directory": wantDirectory})
	if err != nil {
		t.Fatalf("marshal PUT payload error = %v", err)
	}
	putReq := httptest.NewRequest(http.MethodPut, "/api/tools/work-directory", strings.NewReader(string(bodyPayload)))
	putRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", putRec.Code, putRec.Body.String())
	}
	var saveResponse struct {
		Data types.ToolWorkDirectoryConfig `json:"data"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &saveResponse); err != nil {
		t.Fatalf("decode PUT response error = %v", err)
	}
	if saveResponse.Data.Directory != wantDirectory {
		t.Fatalf("saved directory = %q, want %q", saveResponse.Data.Directory, wantDirectory)
	}
}

func TestReleaseRouteReturnsVersionAndClientCompatibility(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodGet, "/api/release", nil)
	req.Header.Set(clientVersionHeader, "0.1.9")
	req.Header.Set(clientMinimumVersionHeader, "0.1.0")
	req.Header.Set(clientMaximumVersionHeader, "0.2.0")
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		Data types.EucliBoxReleaseInfo `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response error = %v", err)
	}
	expected, err := boxrelease.Load()
	if err != nil {
		t.Fatalf("boxrelease.Load() error = %v", err)
	}
	if response.Data.Version != expected.Version || response.Data.DataVersion != expected.DataVersion || response.Data.ClientCompatibility == nil || !response.Data.ClientCompatibility.Compatible {
		t.Fatalf("release response = %#v", response.Data)
	}
}

func TestReleaseSourceRoutesReadInstallationsAndCandidates(t *testing.T) {
	fakes := newGatewayFakes()
	fakes.releaseSource.installations = types.ArtifactInstallationList{Artifacts: []types.ArtifactInstallation{{
		Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
		Version:  "0.1.0",
	}}}
	fakes.releaseSource.candidates = types.ArtifactCandidateList{SourceKind: "official", Candidates: []types.ArtifactReleaseCandidate{{
		Artifact:      types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"},
		LatestVersion: "0.1.1",
		Status:        types.ReleaseCandidateStatusCompleted,
	}}}
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodGet, "/api/artifact-installations", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"0.1.0"`) {
		t.Fatalf("installations status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/release-candidates?kind=tool", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latestVersion":"0.1.1"`) {
		t.Fatalf("candidates status=%d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.releaseSource.lastKind != "tool" {
		t.Fatalf("last kind = %q", fakes.releaseSource.lastKind)
	}
}

func TestReleaseChecksSnapshotRoutesAreGone(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	for _, test := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/api/release-checks"},
		{method: http.MethodPost, path: "/api/release-checks/refresh"},
	} {
		req := httptest.NewRequest(test.method, test.path, nil)
		rec := httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d body=%s", test.method, test.path, rec.Code, rec.Body.String())
		}
	}
}

func TestBusinessRouteRejectsIncompatibleClient(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodGet, "/api/roles", nil)
	req.Header.Set(clientVersionHeader, "0.1.9")
	req.Header.Set(clientMinimumVersionHeader, "0.2.0")
	req.Header.Set(clientMaximumVersionHeader, "0.3.0")
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "gateway.incompatible_client") {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStartRunRouteAcceptsAttachmentsOnlyMessage(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","attachments":[{"kind":"image","name":"shot.png","dataUrl":"data:image/png;base64,iVBORw0KGgo="}]}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.Message != "" || len(fakes.runtime.started.Attachments) != 1 || fakes.runtime.started.Attachments[0].Name != "shot.png" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

func TestStartRunRouteAcceptsUserMessageID(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","sessionId":"session-1","userMessageId":"u1"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.UserMessageID != "u1" || fakes.runtime.started.Message != "" || fakes.runtime.started.SessionID != "session-1" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

func TestStartRunRouteAcceptsContextMessageID(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","sessionId":"session-1","contextMessageId":"a1"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.ContextMessageID != "a1" || fakes.runtime.started.Message != "" || fakes.runtime.started.SessionID != "session-1" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

func TestStartRunRouteAcceptsParentMessageID(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","sessionId":"session-1","message":"hello","parentMessageId":"a1"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.Message != "hello" || fakes.runtime.started.ParentMessageID != "a1" || fakes.runtime.started.UserMessageID != "" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

func TestStartRunRoutePreservesExplicitStreamPreference(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","message":"hello","stream":false}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.Stream == nil || *fakes.runtime.started.Stream {
		t.Fatalf("started stream = %#v", fakes.runtime.started.Stream)
	}
}

func TestStartRunRouteAcceptsModelOverride(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","message":"hello","modelOverride":{"kind":"provider","providerId":"anthropic-main","modelId":"claude-sonnet-4"}}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.runtime.started.ModelOverride == nil || fakes.runtime.started.ModelOverride.ProviderID != "anthropic-main" || fakes.runtime.started.ModelOverride.ModelID != "claude-sonnet-4" {
		t.Fatalf("started = %#v", fakes.runtime.started)
	}
}

func TestStartRunRouteRejectsAmbiguousRunTarget(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","sessionId":"session-1","message":"hello","userMessageId":"u1"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStartRunRouteRejectsInvalidModelOverride(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","message":"hello","modelOverride":{"kind":"provider","modelId":"claude-sonnet-4"}}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestLoadWorkspaceReturnsActualPrompt(t *testing.T) {
	fakes := newGatewayFakes()
	fakes.workspaces.workspaces["workspace-1"] = types.Workspace{ID: "workspace-1", Name: "项目工作区", Directories: []types.WorkspaceDirectory{{Path: `E:\project`, Alias: "主目录", Description: "项目代码"}}, Prompt: "遵守项目约定"}
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/workspace-1", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeResponseData[struct {
		ActualPrompt string `json:"actualPrompt"`
	}](t, rec.Body.String())
	if !strings.Contains(body.ActualPrompt, "当前工作区：项目工作区") || !strings.Contains(body.ActualPrompt, "工作区自定义提示词：\n遵守项目约定") {
		t.Fatalf("actual prompt = %q", body.ActualPrompt)
	}
}

func TestLoadWorkspaceReturnsDirectoryHealth(t *testing.T) {
	available := t.TempDir()
	missing := filepath.Join(available, "moved-away")
	fakes := newGatewayFakes()
	fakes.workspaces.workspaces["workspace-health"] = types.Workspace{
		ID:   "workspace-health",
		Name: "健康探测工作区",
		Directories: []types.WorkspaceDirectory{
			{Path: available, Alias: "可用"},
			{Path: missing, Alias: "已失联"},
		},
	}
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/workspace-health", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeResponseData[struct {
		Health types.WorkspaceHealth `json:"health"`
	}](t, rec.Body.String())
	if body.Health.Status != types.WorkspaceHealthDegraded {
		t.Fatalf("health status = %q, want %q", body.Health.Status, types.WorkspaceHealthDegraded)
	}
	if len(body.Health.Directories) != 2 {
		t.Fatalf("health directories = %#v", body.Health.Directories)
	}
	if body.Health.Directories[0].Status != types.WorkspaceDirectoryAvailable {
		t.Fatalf("available directory health = %#v", body.Health.Directories[0])
	}
	if body.Health.Directories[1].Status != types.WorkspaceDirectoryMissing {
		t.Fatalf("missing directory health = %#v", body.Health.Directories[1])
	}
}

// TestWorkspaceIconRoutes 验证工作区图标是独立资源：写入、读取、删除都不经过工作区配置保存。
func TestWorkspaceIconRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	fakes.workspaces.workspaces["workspace-icon"] = types.Workspace{ID: "workspace-icon", Name: "带图标的工作区"}
	system := newTestGateway(t, fakes)

	putReq := httptest.NewRequest(http.MethodPut, "/api/workspaces/workspace-icon/icon", strings.NewReader(`{"kind":"svg","svg":"<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0h1v1z\"/></svg>"}`))
	putRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d body=%s", putRec.Code, putRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/workspaces/workspace-icon/icon", nil)
	getRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d body=%s", getRec.Code, getRec.Body.String())
	}
	content := decodeResponseData[types.WorkspaceIconContent](t, getRec.Body.String())
	if content.Kind != types.WorkspaceIconKindSVG || content.SVG == "" {
		t.Fatalf("loaded icon = %#v", content)
	}

	deleteReq := httptest.NewRequest(http.MethodDelete, "/api/workspaces/workspace-icon/icon", nil)
	deleteRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(deleteRec, deleteReq)
	if deleteRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d body=%s", deleteRec.Code, deleteRec.Body.String())
	}

	missingRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(missingRec, httptest.NewRequest(http.MethodGet, "/api/workspaces/workspace-icon/icon", nil))
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("GET after delete status = %d body=%s", missingRec.Code, missingRec.Body.String())
	}
}

func TestPreviewWorkspacePromptReturnsActualPrompt(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/prompt-preview", strings.NewReader(`{"id":"workspace-1","name":"项目工作区","directories":[{"path":"E:\\project","alias":"主目录","description":"项目代码"}],"prompt":"遵守项目约定"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeResponseData[struct {
		ActualPrompt string `json:"actualPrompt"`
	}](t, rec.Body.String())
	if !strings.Contains(body.ActualPrompt, "当前工作区：项目工作区") || !strings.Contains(body.ActualPrompt, "工作区注册目录：") {
		t.Fatalf("actual prompt = %q", body.ActualPrompt)
	}
}

func TestCreateSessionRoute(t *testing.T) {
	fakes := newGatewayFakes()
	if err := fakes.roles.SaveRole(context.Background(), types.Role{ID: "developer", Name: "Developer"}); err != nil {
		t.Fatalf("SaveRole() error = %v", err)
	}
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/roles/developer/sessions/create", strings.NewReader(`{"title":"Fresh chat"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	session := decodeResponseData[types.Session](t, rec.Body.String())
	if session.ID == "" || session.RoleID != "developer" || session.Title != "Fresh chat" {
		t.Fatalf("session = %#v", session)
	}
	if _, ok := fakes.sessions.sessions["developer/"+session.ID]; !ok {
		t.Fatalf("session was not stored: %#v", fakes.sessions.sessions)
	}
}

func TestSessionMessageRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	now := time.Now().UTC()
	fakes.sessions.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Old title",
		Status:    string(types.RunStatusCreated),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "m1", Type: "user", Content: "hello", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "m2", Type: "assistant", Content: "hi", ParentMessageID: "m1", BranchID: "main", CreatedAt: now, UpdatedAt: now},
		},
		LastActive: now,
	}
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/title", strings.NewReader(`{"title":"New title"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("title status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := fakes.sessions.sessions["developer/session-1"].Title; got != "New title" {
		t.Fatalf("title = %q", got)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/messages/m1", strings.NewReader(`{"content":"updated"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("message status = %d body=%s", rec.Code, rec.Body.String())
	}
	updatedMessage := decodeResponseData[types.Message](t, rec.Body.String())
	if updatedMessage.ID != "m1" || updatedMessage.Content != "updated" {
		t.Fatalf("updated message = %#v", updatedMessage)
	}
	if got := fakes.sessions.sessions["developer/session-1"].Messages[0].Content; got != "updated" {
		t.Fatalf("message content = %q", got)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/messages/m2", strings.NewReader(`{"content":"hi","parts":[{"id":"part-tool-1","type":"tool","callId":"call-1","toolName":"shell_command","state":"completed","input":{"command":"pwd"},"display":{"hideResult":true},"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:06Z","decision":{"id":"decision-1","actionId":"call-1","toolName":"shell_command","status":"allowed","createdAt":"2026-01-02T03:04:05Z"},"result":{"id":"result-1","actionId":"call-1","toolName":"shell_command","status":"success","content":"ok","createdAt":"2026-01-02T03:04:06Z"}}]}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("parts message status = %d body=%s", rec.Code, rec.Body.String())
	}
	updatedMessage = decodeResponseData[types.Message](t, rec.Body.String())
	if updatedMessage.ID != "m2" || len(updatedMessage.Parts) != 1 || updatedMessage.Parts[0].Display["hideResult"] != true || updatedMessage.Parts[0].CreatedAt.IsZero() || updatedMessage.Parts[0].Result == nil || updatedMessage.Parts[0].Result.CreatedAt.IsZero() {
		t.Fatalf("updated message parts = %#v", updatedMessage)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/roles/developer/sessions/session-1/messages/m1", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(fakes.sessions.sessions["developer/session-1"].Messages) != 1 {
		t.Fatalf("messages = %#v", fakes.sessions.sessions["developer/session-1"].Messages)
	}
}

func TestSessionFavoritesRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPut, "/api/sessions/favorites", strings.NewReader(`{"folders":[{"id":"favf-1","name":"Important","parentId":"","createdAt":1,"updatedAt":1}],"chatRefsByFolderId":{"favf-1":[{"targetKind":"role","targetId":"developer","chatId":"session-1","addedAt":2}]}}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save favorites status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(fakes.sessions.favorites.Folders) != 1 || fakes.sessions.favorites.ChatRefsByFolderID["favf-1"][0].ChatID != "session-1" {
		t.Fatalf("favorites = %#v", fakes.sessions.favorites)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/sessions/favorites", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "favf-1") {
		t.Fatalf("load favorites status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSessionDesksRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPut, "/api/sessions/desks", strings.NewReader(`{"items":[{"type":"chat","chat":{"targetKind":"role","targetId":"developer","chatId":"session-1","addedAt":2}},{"type":"group","group":{"id":"deskg-1","name":"Important","color":"hsl(210, 28%, 88%)","collapsed":true,"chats":[],"createdAt":1,"updatedAt":1}}]}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save desks status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(fakes.sessions.desks.Items) != 2 || fakes.sessions.desks.Items[0].Chat == nil || fakes.sessions.desks.Items[0].Chat.ChatID != "session-1" {
		t.Fatalf("desks = %#v", fakes.sessions.desks)
	}
	if fakes.sessions.desks.Items[1].Group == nil || fakes.sessions.desks.Items[1].Group.Color != "hsl(210, 28%, 88%)" || !fakes.sessions.desks.Items[1].Group.Collapsed {
		t.Fatalf("desk group = %#v", fakes.sessions.desks.Items[1].Group)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/sessions/desks", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "deskg-1") {
		t.Fatalf("load desks status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHookPromptLibraryRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPut, "/api/hook-prompts", strings.NewReader(`{"presets":[{"id":"preset-1","name":"审查助手","messages":[{"id":"msg-1","role":"system","position":"session_top","content":"请严格审查","order":0}]}]}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save hook prompts status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(fakes.hooks.library.Presets) != 1 || fakes.hooks.library.Presets[0].ID != "preset-1" {
		t.Fatalf("hook library = %#v", fakes.hooks.library)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/hook-prompts", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "审查助手") {
		t.Fatalf("load hook prompts status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSessionHookPromptRoute(t *testing.T) {
	fakes := newGatewayFakes()
	now := time.Now().UTC()
	fakes.sessions.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Chat", Status: string(types.RunStatusCreated), CreatedAt: now, UpdatedAt: now, LastActive: now}
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/hook-prompt", strings.NewReader(`{"presetId":"preset-1"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("set hook prompt status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := fakes.sessions.sessions["developer/session-1"].Metadata[types.SessionMetadataHookPromptPresetID]; got != "preset-1" {
		t.Fatalf("metadata preset = %q", got)
	}
	if got := fakes.sessions.sessions["developer/session-1"].Metadata[types.SessionMetadataHookPromptMode]; got != types.HookPromptSelectionModePreset {
		t.Fatalf("metadata mode = %q", got)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/hook-prompt", strings.NewReader(`{"presetId":""}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear hook prompt status = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok := fakes.sessions.sessions["developer/session-1"].Metadata[types.SessionMetadataHookPromptPresetID]; ok {
		t.Fatalf("metadata was not cleared: %#v", fakes.sessions.sessions["developer/session-1"].Metadata)
	}
	if got := fakes.sessions.sessions["developer/session-1"].Metadata[types.SessionMetadataHookPromptMode]; got != types.HookPromptSelectionModeNone {
		t.Fatalf("metadata mode = %q", got)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/hook-prompt", strings.NewReader(`{"mode":"inherit"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inherit hook prompt status = %d body=%s", rec.Code, rec.Body.String())
	}
	if metadata := fakes.sessions.sessions["developer/session-1"].Metadata; len(metadata) != 0 {
		t.Fatalf("metadata was not reset to inherit: %#v", metadata)
	}
}

func TestSessionSettingsRoute(t *testing.T) {
	fakes := newGatewayFakes()
	now := time.Now().UTC()
	fakes.sessions.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Chat", Status: string(types.RunStatusCreated), CreatedAt: now, UpdatedAt: now, LastActive: now}
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/settings", strings.NewReader(`{"streamEnabled":false,"reasoningEffort":"high","modelOverride":{"kind":"provider","providerId":"p1","modelId":"m1"}}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("set settings status = %d body=%s", rec.Code, rec.Body.String())
	}
	metadata := fakes.sessions.sessions["developer/session-1"].Metadata
	if metadata[types.SessionMetadataStreamEnabled] != "false" {
		t.Fatalf("metadata streamEnabled = %q", metadata[types.SessionMetadataStreamEnabled])
	}
	if metadata[types.SessionMetadataReasoningEffort] != "high" {
		t.Fatalf("metadata reasoningEffort = %q", metadata[types.SessionMetadataReasoningEffort])
	}
	if metadata[types.SessionMetadataModelOverrideModelID] != "m1" || metadata[types.SessionMetadataModelOverrideProviderID] != "p1" {
		t.Fatalf("metadata modelOverride = %#v", metadata)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/settings", strings.NewReader(`{"streamEnabled":true,"reasoningEffort":"","modelOverride":{"modelId":""}}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear settings status = %d body=%s", rec.Code, rec.Body.String())
	}
	metadata = fakes.sessions.sessions["developer/session-1"].Metadata
	if _, ok := metadata[types.SessionMetadataStreamEnabled]; ok {
		t.Fatalf("streamEnabled was not cleared: %#v", metadata)
	}
	if _, ok := metadata[types.SessionMetadataReasoningEffort]; ok {
		t.Fatalf("reasoningEffort was not cleared: %#v", metadata)
	}
	if _, ok := metadata[types.SessionMetadataModelOverrideModelID]; ok {
		t.Fatalf("modelOverride was not cleared: %#v", metadata)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/settings", strings.NewReader(`{"modelOverride":{"kind":"provider","modelId":"m2"}}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("incomplete model override status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/roles/developer/sessions/session-1/settings", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty patch status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestGroupAndWorkspaceSessionSettingsRoutes(t *testing.T) {
	now := time.Now().UTC()
	for _, test := range []struct {
		name       string
		path       string
		storageKey string
		session    types.Session
	}{
		{
			name:       "group",
			path:       "/api/groups/group-1/sessions/session-1/settings",
			storageKey: "groups/group-1/session-1",
			session:    types.Session{ID: "session-1", GroupID: "group-1", Title: "Group chat", Status: string(types.RunStatusCreated), Metadata: map[string]string{"custom": "keep"}, CreatedAt: now, UpdatedAt: now, LastActive: now},
		},
		{
			name:       "workspace",
			path:       "/api/workspaces/workspace-1/roles/role-1/sessions/session-1/settings",
			storageKey: "workspaces/workspace-1/role-1/session-1",
			session:    types.Session{ID: "session-1", WorkspaceID: "workspace-1", RoleID: "role-1", Title: "Workspace chat", Status: string(types.RunStatusCreated), Metadata: map[string]string{"custom": "keep"}, CreatedAt: now, UpdatedAt: now, LastActive: now},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fakes := newGatewayFakes()
			fakes.sessions.sessions[test.storageKey] = test.session
			system := newTestGateway(t, fakes)

			req := httptest.NewRequest(http.MethodPatch, test.path, strings.NewReader(`{"streamEnabled":false}`))
			rec := httptest.NewRecorder()
			system.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("set settings status = %d body=%s", rec.Code, rec.Body.String())
			}
			updated := decodeResponseData[types.Session](t, rec.Body.String())
			if updated.ID != "session-1" || updated.Metadata[types.SessionMetadataStreamEnabled] != "false" || updated.Metadata["custom"] != "keep" {
				t.Fatalf("updated session = %#v", updated)
			}

			req = httptest.NewRequest(http.MethodPatch, test.path, strings.NewReader(`{"streamEnabled":true}`))
			rec = httptest.NewRecorder()
			system.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("clear settings status = %d body=%s", rec.Code, rec.Body.String())
			}
			updated = decodeResponseData[types.Session](t, rec.Body.String())
			if _, exists := updated.Metadata[types.SessionMetadataStreamEnabled]; exists || updated.Metadata["custom"] != "keep" {
				t.Fatalf("cleared session = %#v", updated)
			}
		})
	}
}

func TestRoleRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	req := httptest.NewRequest(http.MethodPost, "/api/roles", strings.NewReader(`{"id":"developer","name":"Developer"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/roles/developer", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Developer") {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestReorderRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	roleReq := httptest.NewRequest(http.MethodPut, "/api/roles/order", strings.NewReader(`{"ids":["role-b","role-a"]}`))
	roleRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(roleRec, roleReq)
	if roleRec.Code != http.StatusNoContent {
		t.Fatalf("role order status = %d body=%s", roleRec.Code, roleRec.Body.String())
	}
	if len(fakes.roles.order) != 2 || fakes.roles.order[0] != "role-b" || fakes.roles.order[1] != "role-a" {
		t.Fatalf("role order = %#v", fakes.roles.order)
	}

	workspaceReq := httptest.NewRequest(http.MethodPut, "/api/workspaces/order", strings.NewReader(`{"ids":["workspace-b","workspace-a"]}`))
	workspaceRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(workspaceRec, workspaceReq)
	if workspaceRec.Code != http.StatusNoContent {
		t.Fatalf("workspace order status = %d body=%s", workspaceRec.Code, workspaceRec.Body.String())
	}
	if len(fakes.workspaces.order) != 2 || fakes.workspaces.order[0] != "workspace-b" || fakes.workspaces.order[1] != "workspace-a" {
		t.Fatalf("workspace order = %#v", fakes.workspaces.order)
	}

	for _, test := range []struct {
		path  string
		body  string
		check func() bool
	}{
		{path: "/api/providers/order", body: `{"ids":["provider-b","provider-a"]}`, check: func() bool { return len(fakes.providers.order) == 2 && fakes.providers.order[0] == "provider-b" }},
		{path: "/api/tools/order", body: `{"ids":["tool-b","tool-a"]}`, check: func() bool { return len(fakes.tools.order) == 2 && fakes.tools.order[0] == "tool-b" }},
		{path: "/api/system-plugins/order", body: `{"ids":["plugin-b","plugin-a"]}`, check: func() bool { return len(fakes.systemPlugins.order) == 2 && fakes.systemPlugins.order[0] == "plugin-b" }},
		{path: "/api/stickers/categories/order", body: `{"ids":["cat-b","cat-a"]}`, check: func() bool {
			return len(fakes.stickers.categoryOrder) == 2 && fakes.stickers.categoryOrder[0] == "cat-b"
		}},
		{path: "/api/stickers/items/order", body: `{"categoryName":"cat-a","names":["b","a"]}`, check: func() bool {
			return len(fakes.stickers.itemOrders["cat-a"]) == 2 && fakes.stickers.itemOrders["cat-a"][0] == "b"
		}},
		{path: "/api/placeholders/order", body: `{"ids":["b","a"]}`, check: func() bool { return true }},
		{path: "/api/hook-prompts/order", body: `{"ids":["preset-b","preset-a"]}`, check: func() bool { return len(fakes.hooks.order) == 2 && fakes.hooks.order[0] == "preset-b" }},
	} {
		req := httptest.NewRequest(http.MethodPut, test.path, strings.NewReader(test.body))
		rec := httptest.NewRecorder()
		system.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", test.path, rec.Code, rec.Body.String())
		}
		if !test.check() {
			t.Fatalf("%s order was not applied", test.path)
		}
	}

	invalidReq := httptest.NewRequest(http.MethodPut, "/api/roles/order", strings.NewReader(`{"ids":[],"extra":true}`))
	invalidRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(invalidRec, invalidReq)
	if invalidRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid order status = %d body=%s", invalidRec.Code, invalidRec.Body.String())
	}
}

func TestInvalidJSONReturnsBadRequest(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","extra":true}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestProviderAndToolRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	providerReq := httptest.NewRequest(http.MethodPost, "/api/providers", strings.NewReader(`{"id":"openai-main","name":"OpenAI","baseUrl":"https://api.test/v1","key":"secret","protocol":"openai"}`))
	providerRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(providerRec, providerReq)
	if providerRec.Code != http.StatusNoContent {
		t.Fatalf("provider status = %d body=%s", providerRec.Code, providerRec.Body.String())
	}
	toolReq := httptest.NewRequest(http.MethodPost, "/api/tools", strings.NewReader(`{"id":"file-reader","name":"file-reader","description":"Read","type":"local"}`))
	toolRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(toolRec, toolReq)
	if toolRec.Code != http.StatusNoContent {
		t.Fatalf("tool status = %d body=%s", toolRec.Code, toolRec.Body.String())
	}
	refreshReq := httptest.NewRequest(http.MethodPost, "/api/providers/openai-main/models/refresh", nil)
	refreshRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(refreshRec, refreshReq)
	if refreshRec.Code != http.StatusOK || !strings.Contains(refreshRec.Body.String(), "gpt-4.1") {
		t.Fatalf("refresh status = %d body=%s", refreshRec.Code, refreshRec.Body.String())
	}
	configReq := httptest.NewRequest(http.MethodPut, "/api/tools/file-reader/user-config", strings.NewReader(`{"userConfig":{"limit":20},"promptDescriptionOverride":"Read files only when requested"}`))
	configRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(configRec, configReq)
	if configRec.Code != http.StatusOK || !strings.Contains(configRec.Body.String(), "\"limit\":20") || !strings.Contains(configRec.Body.String(), "Read files only when requested") {
		t.Fatalf("tool config status = %d body=%s", configRec.Code, configRec.Body.String())
	}

	// 配置区文件随保存请求提交，并在详情读取与保存响应中回执。
	configFilesReq := httptest.NewRequest(http.MethodPut, "/api/tools/file-reader/user-config", strings.NewReader(`{"userConfig":{"limit":20},"configFiles":[{"path":"providers.json","content":"{\"defaultProvider\":\"demo\"}"}]}`))
	configFilesRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(configFilesRec, configFilesReq)
	if configFilesRec.Code != http.StatusOK || !strings.Contains(configFilesRec.Body.String(), "providers.json") || !strings.Contains(configFilesRec.Body.String(), "defaultProvider") {
		t.Fatalf("tool config files save status = %d body=%s", configFilesRec.Code, configFilesRec.Body.String())
	}
	loadToolReq := httptest.NewRequest(http.MethodGet, "/api/tools/file-reader", nil)
	loadToolRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(loadToolRec, loadToolReq)
	if loadToolRec.Code != http.StatusOK || !strings.Contains(loadToolRec.Body.String(), "providers.json") {
		t.Fatalf("tool load must carry configFiles: status = %d body=%s", loadToolRec.Code, loadToolRec.Body.String())
	}

	modelRequestConfigReq := httptest.NewRequest(http.MethodPut, "/api/providers/model-request-config", strings.NewReader(`{"listModelsTimeoutMs":30000,"completionTimeoutMs":180000,"streamIdleTimeoutMs":90000}`))
	modelRequestConfigRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(modelRequestConfigRec, modelRequestConfigReq)
	if modelRequestConfigRec.Code != http.StatusOK || !strings.Contains(modelRequestConfigRec.Body.String(), "streamIdleTimeoutMs") {
		t.Fatalf("model request config save status = %d body=%s", modelRequestConfigRec.Code, modelRequestConfigRec.Body.String())
	}

	modelRequestConfigReq = httptest.NewRequest(http.MethodGet, "/api/providers/model-request-config", nil)
	modelRequestConfigRec = httptest.NewRecorder()
	system.Handler().ServeHTTP(modelRequestConfigRec, modelRequestConfigReq)
	if modelRequestConfigRec.Code != http.StatusOK || !strings.Contains(modelRequestConfigRec.Body.String(), "180000") {
		t.Fatalf("model request config load status = %d body=%s", modelRequestConfigRec.Code, modelRequestConfigRec.Body.String())
	}

	conversationImageReq := httptest.NewRequest(http.MethodGet, "/api/conversation-image/config", nil)
	conversationImageRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(conversationImageRec, conversationImageReq)
	if conversationImageRec.Code != http.StatusOK || !strings.Contains(conversationImageRec.Body.String(), "multiVersionEnabled") {
		t.Fatalf("conversation image config load status = %d body=%s", conversationImageRec.Code, conversationImageRec.Body.String())
	}

	conversationImageReq = httptest.NewRequest(http.MethodPut, "/api/conversation-image/config", strings.NewReader(`{"multiVersionEnabled":true,"originalBudgetEnabled":true,"originalBudgetCount":3,"historyBudgetEnabled":true,"historyBudgetCount":8}`))
	conversationImageRec = httptest.NewRecorder()
	system.Handler().ServeHTTP(conversationImageRec, conversationImageReq)
	if conversationImageRec.Code != http.StatusOK || !strings.Contains(conversationImageRec.Body.String(), `"historyBudgetCount":8`) {
		t.Fatalf("conversation image config save status = %d body=%s", conversationImageRec.Code, conversationImageRec.Body.String())
	}

	toolAutoAsyncReq := httptest.NewRequest(http.MethodGet, "/api/tools/auto-async/config", nil)
	toolAutoAsyncRec := httptest.NewRecorder()
	system.Handler().ServeHTTP(toolAutoAsyncRec, toolAutoAsyncReq)
	if toolAutoAsyncRec.Code != http.StatusOK || !strings.Contains(toolAutoAsyncRec.Body.String(), "timeoutMs") {
		t.Fatalf("tool auto async config load status = %d body=%s", toolAutoAsyncRec.Code, toolAutoAsyncRec.Body.String())
	}

	toolAutoAsyncReq = httptest.NewRequest(http.MethodPut, "/api/tools/auto-async/config", strings.NewReader(`{"enabled":true,"timeoutMs":20000}`))
	toolAutoAsyncRec = httptest.NewRecorder()
	system.Handler().ServeHTTP(toolAutoAsyncRec, toolAutoAsyncReq)
	if toolAutoAsyncRec.Code != http.StatusOK || !strings.Contains(toolAutoAsyncRec.Body.String(), `"timeoutMs":20000`) {
		t.Fatalf("tool auto async config save status = %d body=%s", toolAutoAsyncRec.Code, toolAutoAsyncRec.Body.String())
	}

	// 越界上限必须被拒绝，不能悄悄落成另一份值。
	toolAutoAsyncReq = httptest.NewRequest(http.MethodPut, "/api/tools/auto-async/config", strings.NewReader(`{"enabled":true,"timeoutMs":10}`))
	toolAutoAsyncRec = httptest.NewRecorder()
	system.Handler().ServeHTTP(toolAutoAsyncRec, toolAutoAsyncReq)
	if toolAutoAsyncRec.Code != http.StatusBadRequest {
		t.Fatalf("tool auto async config save(out of range) status = %d body=%s", toolAutoAsyncRec.Code, toolAutoAsyncRec.Body.String())
	}
}

func TestStickerRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodGet, "/api/assist/stickers/name/config", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "openai-main") {
		t.Fatalf("load config status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/assist/stickers/name/config", strings.NewReader(`{"enabled":true,"coordinate":{"providerId":"anthropic-main","modelId":"claude-3-5-sonnet"},"systemPrompt":"test"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "anthropic-main") {
		t.Fatalf("save config status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/stickers/categories", strings.NewReader(`{"categoryName":"通用"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create category status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/stickers/items", strings.NewReader(`{"categoryName":"通用","stickerName":"开心","dataUrl":"data:image/png;base64,ok"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add sticker status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/stickers", nil)
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "开心") {
		t.Fatalf("library status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/assist/stickers/name", strings.NewReader(`{"categoryName":"通用","stickerName":"开心"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "AI 命名") {
		t.Fatalf("assist status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAssistRoutes(t *testing.T) {
	fakes := newGatewayFakes()
	fakes.sessions.sessions["developer/session-1"] = types.Session{
		ID:         "session-1",
		RoleID:     "developer",
		Title:      "旧标题",
		Status:     string(types.RunStatusCreated),
		Messages:   []types.Message{{ID: "m1", Type: "assistant", Content: "```mermaid\ngraph TD\nA-->C\n```", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}},
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
		LastActive: time.Now().UTC(),
	}
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodGet, "/api/assist/mermaid-fix/config", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "openai-main") {
		t.Fatalf("mermaid config status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/assist/chat-title", strings.NewReader(`{"roleId":"developer","sessionId":"session-1"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "AI 标题") {
		t.Fatalf("chat title status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/assist/chat-title", strings.NewReader(`{"workspaceId":"workspace-1","roleId":"role-1","sessionId":"session-1"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "AI 标题") {
		t.Fatalf("workspace chat title status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.assist.lastChatTitle.WorkspaceID != "workspace-1" || fakes.assist.lastChatTitle.RoleID != "role-1" {
		t.Fatalf("workspace chat title request = %#v", fakes.assist.lastChatTitle)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/assist/mermaid-fix", strings.NewReader(`{"roleId":"developer","sessionId":"session-1","messageId":"m1","mermaidSource":"graph TD\nA-->C"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "graph TD") {
		t.Fatalf("mermaid fix status = %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/assist/mermaid-fix", strings.NewReader(`{"workspaceId":"workspace-1","roleId":"role-1","sessionId":"session-1","messageId":"m1","mermaidSource":"graph TD\nA-->C"}`))
	rec = httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "graph TD") {
		t.Fatalf("workspace mermaid fix status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fakes.assist.lastMermaid.WorkspaceID != "workspace-1" || fakes.assist.lastMermaid.RoleID != "role-1" {
		t.Fatalf("workspace mermaid fix request = %#v", fakes.assist.lastMermaid)
	}
}

func TestWebSocketForwardsRuntimeEvents(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)
	server := httptest.NewServer(system.Handler())
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/events"
	conn, response, err := websocket.DefaultDialer.Dial(url, nil)
	if response != nil {
		defer response.Body.Close()
	}
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()
	fakes.runtime.waitSubscribers(t, 1)
	fakes.runtime.publish(types.RunEvent{ID: "e1", RunID: "run-1", Type: "run_started", CreatedAt: time.Now().UTC()})
	var event types.RunEvent
	if err := conn.ReadJSON(&event); err != nil {
		t.Fatalf("ReadJSON() error = %v", err)
	}
	if event.Type != "run_started" {
		t.Fatalf("event = %#v", event)
	}
}

func TestWebSocketRejectsIncompatibleClient(t *testing.T) {
	system := newTestGateway(t, newGatewayFakes())
	server := httptest.NewServer(system.Handler())
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/events"
	header := http.Header{}
	header.Set(clientVersionHeader, "0.1.9")
	header.Set(clientMinimumVersionHeader, "0.2.0")
	header.Set(clientMaximumVersionHeader, "0.3.0")
	conn, response, err := websocket.DefaultDialer.Dial(url, header)
	if response != nil {
		defer response.Body.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || response == nil || response.StatusCode != http.StatusConflict {
		t.Fatalf("Dial() err=%v response=%v", err, response)
	}
}

func newTestGateway(t *testing.T, fakes *gatewayFakes) System {
	t.Helper()
	var sources map[string]InstallSourceSystem
	if fakes.installSource != nil {
		sources = map[string]InstallSourceSystem{types.ReleaseArtifactKindTool: fakes.installSource}
	}
	if fakes.installSourcePlugin != nil {
		if sources == nil {
			sources = map[string]InstallSourceSystem{}
		}
		sources[types.ReleaseArtifactKindPlugin] = fakes.installSourcePlugin
	}
	return newTestGatewayWithConfig(t, fakes, Config{Addr: "127.0.0.1:0", InstallSources: sources, SessionChanges: fakes.sessionChanges})
}

// newTestGatewayWithConfig 用给定配置装配网关：
// 需要特殊配置（例如固定 Key、安装来源）的用例走这里，其余用例仍用 newTestGateway 拿默认配置。
func newTestGatewayWithConfig(t *testing.T, fakes *gatewayFakes, config Config) System {
	t.Helper()
	system, err := NewSystem(config, fakes.runtime, fakes.roles, fakes.groups, fakes.workspaces, fakes.providers, fakes.tools, fakes.sessions, fakes.stickers, fakes.hooks, fakes.placeholders, fakes.systemPlugins, fakes.assist, fakes.releaseSource, fakes.requestRecords, fakes.promptLibraries, fakes.promptFolders, fakes.taskTrees)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	return system
}

type gatewayFakes struct {
	runtime             *fakeGatewayRuntime
	roles               *fakeGatewayRoles
	groups              *fakeGatewayGroups
	workspaces          *fakeGatewayWorkspaces
	providers           *fakeGatewayProviders
	tools               *fakeGatewayTools
	sessions            *fakeGatewaySessions
	stickers            *fakeGatewayStickers
	hooks               *fakeGatewayHooks
	placeholders        *fakeGatewayPlaceholders
	systemPlugins       *fakeGatewaySystemPlugins
	assist              *fakeGatewayAssist
	releaseSource       *fakeGatewayReleaseSource
	requestRecords      *fakeGatewayRequestRecords
	installSource       *fakeGatewayInstallSource
	installSourcePlugin *fakeGatewayInstallSource
	sessionChanges      *fakeGatewaySessionChanges

	promptLibraries *fakeGatewayPromptLibraries
	promptFolders   *fakeGatewayPromptFolders
	taskTrees       *fakeGatewayTaskTrees
}

func newGatewayFakes() *gatewayFakes {
	stickers := newFakeGatewayStickers()
	return &gatewayFakes{runtime: newFakeGatewayRuntime(), roles: newFakeGatewayRoles(), groups: newFakeGatewayGroups(), workspaces: newFakeGatewayWorkspaces(), providers: newFakeGatewayProviders(), tools: newFakeGatewayTools(), sessions: newFakeGatewaySessions(), stickers: stickers, hooks: &fakeGatewayHooks{}, placeholders: &fakeGatewayPlaceholders{}, systemPlugins: &fakeGatewaySystemPlugins{}, assist: &fakeGatewayAssist{stickers: stickers}, releaseSource: &fakeGatewayReleaseSource{}, requestRecords: newFakeGatewayRequestRecords(), promptLibraries: newFakeGatewayPromptLibraries(), promptFolders: newFakeGatewayPromptFolders(), taskTrees: newFakeGatewayTaskTrees(), installSource: newFakeGatewayInstallSource(), installSourcePlugin: newFakeGatewayInstallSource(), sessionChanges: newFakeGatewaySessionChanges()}
}

type fakeGatewayInstallSource struct {
	source  string
	problem string
	sources []installsource.Source
	setErr  error
	addErr  error
	updErr  error
	delErr  error
	sets    []string
}

func newFakeGatewayInstallSource() *fakeGatewayInstallSource {
	return &fakeGatewayInstallSource{source: installsource.OfficialSource, sources: []installsource.Source{}}
}

func (f *fakeGatewayInstallSource) CurrentSource() string {
	if f.problem != "" {
		return ""
	}
	return f.source
}

func (f *fakeGatewayInstallSource) Problem() string {
	return f.problem
}

func (f *fakeGatewayInstallSource) Sources() []installsource.Source {
	return append([]installsource.Source{}, f.sources...)
}

func (f *fakeGatewayInstallSource) Shelves() []installsource.Shelf {
	shelves := []installsource.Shelf{}
	for _, item := range f.sources {
		if item.Kind == installsource.SourceKindShelf {
			shelves = append(shelves, installsource.Shelf{Name: item.Name, Path: item.Path})
		}
	}
	return shelves
}

func (f *fakeGatewayInstallSource) SetSource(_ context.Context, source string) (string, error) {
	if f.setErr != nil {
		return f.source, f.setErr
	}
	if f.problem != "" {
		if source != installsource.OfficialSource {
			return f.source, errors.New("安装来源配置不可用")
		}
		f.sources = []installsource.Source{}
		f.problem = ""
	}
	f.sets = append(f.sets, source)
	f.source = source
	return source, nil
}

func (f *fakeGatewayInstallSource) AddSource(_ context.Context, source installsource.Source) ([]installsource.Source, error) {
	if f.addErr != nil {
		return f.Sources(), f.addErr
	}
	if source.Kind == installsource.SourceKindRemote && !strings.HasPrefix(source.IndexURL, "https://") {
		return f.Sources(), errors.New("网络来源的清单地址必须是 HTTPS")
	}
	if f.problem != "" {
		f.sources = []installsource.Source{}
		f.problem = ""
	}
	f.sources = append(f.sources, source)
	return f.Sources(), nil
}

func (f *fakeGatewayInstallSource) AddShelf(ctx context.Context, name string, path string) ([]installsource.Shelf, error) {
	_, err := f.AddSource(ctx, installsource.Source{Name: name, Kind: installsource.SourceKindShelf, Path: path})
	return f.Shelves(), err
}

func (f *fakeGatewayInstallSource) UpdateSource(_ context.Context, name string, patch installsource.SourcePatch) ([]installsource.Source, error) {
	if f.updErr != nil {
		return f.Sources(), f.updErr
	}
	if f.problem != "" {
		return f.Sources(), errors.New("安装来源配置不可用")
	}
	for index := range f.sources {
		item := &f.sources[index]
		if item.Name != name {
			continue
		}
		if patch.NewName != nil {
			if f.source == name {
				f.source = *patch.NewName
			}
			item.Name = *patch.NewName
		}
		if patch.NewKind != nil {
			item.Kind = *patch.NewKind
		}
		if patch.NewPath != nil {
			item.Path = *patch.NewPath
		}
		if patch.NewIndexURL != nil {
			item.IndexURL = *patch.NewIndexURL
		}
		return f.Sources(), nil
	}
	return f.Sources(), errors.New("来源不存在")
}

func (f *fakeGatewayInstallSource) UpdateShelf(ctx context.Context, name string, newName *string, newPath *string) ([]installsource.Shelf, error) {
	_, err := f.UpdateSource(ctx, name, installsource.SourcePatch{NewName: newName, NewPath: newPath})
	return f.Shelves(), err
}

func (f *fakeGatewayInstallSource) RemoveSource(_ context.Context, name string) ([]installsource.Source, error) {
	if f.delErr != nil {
		return f.Sources(), f.delErr
	}
	if f.problem != "" {
		return f.Sources(), errors.New("安装来源配置不可用")
	}
	kept := make([]installsource.Source, 0, len(f.sources))
	found := false
	for _, item := range f.sources {
		if item.Name == name {
			found = true
			continue
		}
		kept = append(kept, item)
	}
	if !found {
		return f.Sources(), errors.New("来源不存在")
	}
	f.sources = kept
	if f.source == name {
		f.source = installsource.OfficialSource
	}
	return f.Sources(), nil
}

func (f *fakeGatewayInstallSource) RemoveShelf(ctx context.Context, name string) ([]installsource.Shelf, error) {
	_, err := f.RemoveSource(ctx, name)
	return f.Shelves(), err
}

type fakeGatewayRequestRecords struct {
	config  types.RequestRecordConfig
	records []types.RequestRecord
}

func newFakeGatewayRequestRecords() *fakeGatewayRequestRecords {
	return &fakeGatewayRequestRecords{config: types.RequestRecordConfig{Limit: types.RequestRecordLimitDefault}}
}

func (f *fakeGatewayRequestRecords) LoadRequestRecordConfig(ctx context.Context) (types.RequestRecordConfig, error) {
	return f.config, nil
}

func (f *fakeGatewayRequestRecords) SaveRequestRecordConfig(ctx context.Context, config types.RequestRecordConfig) (types.RequestRecordConfig, error) {
	f.config = config
	return f.config, nil
}

func (f *fakeGatewayRequestRecords) ListRequestRecords(ctx context.Context) ([]types.RequestRecordSummary, error) {
	summaries := make([]types.RequestRecordSummary, 0, len(f.records))
	for _, record := range f.records {
		summaries = append(summaries, types.RequestRecordSummary{ID: record.ID, CreatedAt: record.CreatedAt, Method: record.Method, URL: record.URL, Status: record.ResponseStatus, DurationMs: record.DurationMs, Error: record.Error})
	}
	return summaries, nil
}

func (f *fakeGatewayRequestRecords) LoadRequestRecord(ctx context.Context, recordID string) (types.RequestRecord, error) {
	for _, record := range f.records {
		if record.ID == recordID {
			return record, nil
		}
	}
	return types.RequestRecord{}, errors.New("request record was not found")
}

type fakeGatewayReleaseSource struct {
	installations types.ArtifactInstallationList
	candidates    types.ArtifactCandidateList
	lastKind      string
}

func (f *fakeGatewayReleaseSource) ListInstallations(context.Context) (types.ArtifactInstallationList, error) {
	return f.installations, nil
}

func (f *fakeGatewayReleaseSource) ListCandidates(_ context.Context, kind string) (types.ArtifactCandidateList, error) {
	f.lastKind = kind
	return f.candidates, nil
}

type fakeGatewayHooks struct {
	library types.HookPromptLibrary
	order   []string
}

func (f *fakeGatewayHooks) LoadHookPromptLibrary(ctx context.Context) (types.HookPromptLibrary, error) {
	return f.library, nil
}

func (f *fakeGatewayHooks) SaveHookPromptLibrary(ctx context.Context, library types.HookPromptLibrary) (types.HookPromptLibrary, error) {
	f.library = library
	return f.library, nil
}

func (f *fakeGatewayHooks) ReorderHookPromptPresets(ctx context.Context, presetIDs []string) (types.HookPromptLibrary, error) {
	f.order = append([]string(nil), presetIDs...)
	return f.library, nil
}

type fakeGatewayPlaceholders struct {
	library types.PlaceholderLibrary
}

func (f *fakeGatewayPlaceholders) LoadPlaceholderLibrary(ctx context.Context) (types.PlaceholderLibrary, error) {
	return f.library, nil
}

func (f *fakeGatewayPlaceholders) SavePlaceholderLibrary(ctx context.Context, library types.PlaceholderLibrary) (types.PlaceholderLibrary, error) {
	f.library = library
	return f.library, nil
}

func (f *fakeGatewayPlaceholders) ReorderPlaceholders(ctx context.Context, names []string) (types.PlaceholderLibrary, error) {
	return f.library, nil
}

func (f *fakeGatewayPlaceholders) ResolveText(ctx context.Context, text string) (types.PlaceholderResolveResult, error) {
	return types.PlaceholderResolveResult{Text: text}, nil
}

func (f *fakeGatewayPlaceholders) Problems(ctx context.Context) ([]types.PlaceholderProblem, error) {
	return nil, nil
}

func (f *fakeGatewayPlaceholders) DependencyTree(ctx context.Context, name string) (types.PlaceholderDependencyNode, error) {
	return types.PlaceholderDependencyNode{Name: name}, nil
}

type fakeGatewaySystemPlugins struct {
	plugins         []types.SystemPluginSummary
	views           map[string]types.SystemPluginView
	lastImportBytes []byte
	order           []string
}

func (f *fakeGatewaySystemPlugins) ListPlugins(ctx context.Context) ([]types.SystemPluginSummary, error) {
	return f.plugins, nil
}

func (f *fakeGatewaySystemPlugins) ReorderPlugins(ctx context.Context, pluginIDs []string) error {
	f.order = append([]string(nil), pluginIDs...)
	return nil
}

func (f *fakeGatewaySystemPlugins) LoadPlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	if f.views == nil {
		return types.SystemPluginView{}, nil
	}
	return f.views[pluginID], nil
}

func (f *fakeGatewaySystemPlugins) SavePluginUserConfig(ctx context.Context, pluginID string, config types.SystemPluginUserConfig) (types.SystemPluginView, error) {
	if f.views == nil {
		f.views = map[string]types.SystemPluginView{}
	}
	view := f.views[pluginID]
	view.ID = pluginID
	view.UserConfig = config.UserConfig
	f.views[pluginID] = view
	return view, nil
}

func (f *fakeGatewaySystemPlugins) EnablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	if f.views == nil {
		f.views = map[string]types.SystemPluginView{}
	}
	view := f.views[pluginID]
	view.ID = pluginID
	view.Enabled = true
	f.views[pluginID] = view
	return view, nil
}

func (f *fakeGatewaySystemPlugins) DisablePlugin(ctx context.Context, pluginID string) (types.SystemPluginView, error) {
	if f.views == nil {
		f.views = map[string]types.SystemPluginView{}
	}
	view := f.views[pluginID]
	view.ID = pluginID
	view.Enabled = false
	f.views[pluginID] = view
	return view, nil
}

func (f *fakeGatewaySystemPlugins) AvailablePlaceholderInterfaces(ctx context.Context, library types.PlaceholderLibrary) ([]types.SystemPluginAvailablePlaceholderInterface, error) {
	return nil, nil
}

func (f *fakeGatewaySystemPlugins) CreatePlaceholderFromInterface(ctx context.Context, library types.PlaceholderLibrary, pluginID string, interfaceID string) (types.PlaceholderLibrary, error) {
	return library, nil
}

func (f *fakeGatewaySystemPlugins) InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: pluginID}, Status: types.ArtifactStatusActive, CurrentVersion: "0.1.0", Installed: true}, nil
}

func (f *fakeGatewaySystemPlugins) ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error) {
	if payload, err := os.ReadFile(archivePath); err == nil {
		f.lastImportBytes = payload
	}
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: "imported"}, Status: types.ArtifactStatusPreparing}, nil
}

func (f *fakeGatewaySystemPlugins) UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: pluginID}, Status: types.ArtifactStatusActive, CurrentVersion: "0.1.1", Installed: true}, nil
}

func (f *fakeGatewaySystemPlugins) PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: pluginID}, Status: types.ArtifactStatusNotInstalled}, nil
}

func (f *fakeGatewaySystemPlugins) CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: pluginID}, Status: types.ArtifactStatusCancelled}, nil
}

func (f *fakeGatewaySystemPlugins) ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error) {
	return []types.ArtifactInstallState{}, nil
}

func (f *fakeGatewaySystemPlugins) PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error) {
	return types.ArtifactActivityState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindPlugin, ID: pluginID}}, nil
}

type fakeGatewayWorkspaces struct {
	workspaces map[string]types.Workspace
	icons      map[string]types.WorkspaceIconContent
	order      []string
}

func newFakeGatewayWorkspaces() *fakeGatewayWorkspaces {
	return &fakeGatewayWorkspaces{workspaces: map[string]types.Workspace{}, icons: map[string]types.WorkspaceIconContent{}}
}

func (f *fakeGatewayWorkspaces) SaveWorkspace(ctx context.Context, workspace types.Workspace) error {
	f.workspaces[workspace.ID] = workspace
	return nil
}

func (f *fakeGatewayWorkspaces) LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error) {
	workspace, ok := f.workspaces[workspaceID]
	if !ok {
		return types.Workspace{}, errors.New("workspace missing")
	}
	return workspace, nil
}

func (f *fakeGatewayWorkspaces) ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error) {
	out := make([]types.WorkspaceSummary, 0, len(f.workspaces))
	for _, workspace := range f.workspaces {
		out = append(out, types.WorkspaceSummary{ID: workspace.ID, Name: workspace.Name, UpdatedAt: workspace.UpdatedAt})
	}
	return out, nil
}

func (f *fakeGatewayWorkspaces) ReorderWorkspaces(ctx context.Context, workspaceIDs []string) error {
	f.order = append([]string(nil), workspaceIDs...)
	return nil
}

func (f *fakeGatewayWorkspaces) PreviewWorkspacePrompt(ctx context.Context, workspace types.Workspace) (string, error) {
	return workspaceprompt.Content(workspace), nil
}

func (f *fakeGatewayWorkspaces) DeleteWorkspace(ctx context.Context, workspaceID string) error {
	delete(f.workspaces, workspaceID)
	return nil
}

func (f *fakeGatewayWorkspaces) SaveWorkspaceIcon(ctx context.Context, workspaceID string, content types.WorkspaceIconContent) error {
	f.icons[workspaceID] = content
	return nil
}

func (f *fakeGatewayWorkspaces) LoadWorkspaceIcon(ctx context.Context, workspaceID string) (types.WorkspaceIconContent, error) {
	content, ok := f.icons[workspaceID]
	if !ok {
		return types.WorkspaceIconContent{}, apperrors.New("workspace-system", "workspace.icon_not_found", "workspace icon missing")
	}
	return content, nil
}

func (f *fakeGatewayWorkspaces) DeleteWorkspaceIcon(ctx context.Context, workspaceID string) error {
	delete(f.icons, workspaceID)
	return nil
}

type fakeGatewaySessions struct {
	sessions  map[string]types.Session
	favorites types.SessionFavorites
	desks     types.SessionDesks
}

func newFakeGatewaySessions() *fakeGatewaySessions {
	return &fakeGatewaySessions{sessions: map[string]types.Session{}, favorites: types.SessionFavorites{Folders: []types.SessionFavoriteFolder{}, ChatRefsByFolderID: map[string][]types.SessionFavoriteChatRef{}}, desks: types.SessionDesks{Items: []types.SessionDeskItem{}}}
}

func (f *fakeGatewaySessions) CreateSession(ctx context.Context, roleID string, title string) (types.Session, error) {
	now := time.Now().UTC()
	session := types.Session{ID: "session-created", RoleID: roleID, Title: title, Status: string(types.RunStatusCreated), Messages: []types.Message{}, CreatedAt: now, LastActive: now}
	f.sessions[f.sessionKey(session)] = session
	return session, nil
}

func (f *fakeGatewaySessions) CreateGroupSession(ctx context.Context, groupID string, title string) (types.Session, error) {
	now := time.Now().UTC()
	session := types.Session{ID: "session-created", GroupID: groupID, Title: title, Status: string(types.RunStatusCreated), Messages: []types.Message{}, CreatedAt: now, LastActive: now}
	f.sessions[f.sessionKey(session)] = session
	return session, nil
}

func (f *fakeGatewaySessions) CreateWorkspaceSession(ctx context.Context, workspaceID string, roleID string, title string) (types.Session, error) {
	now := time.Now().UTC()
	session := types.Session{ID: "session-created", RoleID: roleID, WorkspaceID: workspaceID, Title: title, Status: string(types.RunStatusCreated), Messages: []types.Message{}, CreatedAt: now, LastActive: now}
	f.sessions[f.sessionKey(session)] = session
	return session, nil
}

func (f *fakeGatewaySessions) LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error) {
	return f.sessions[roleID+"/"+sessionID], nil
}

func (f *fakeGatewaySessions) LoadGroupSession(ctx context.Context, groupID string, sessionID string) (types.Session, error) {
	return f.sessions["groups/"+groupID+"/"+sessionID], nil
}

func (f *fakeGatewaySessions) LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error) {
	return f.sessions["workspaces/"+workspaceID+"/"+roleID+"/"+sessionID], nil
}

func (f *fakeGatewaySessions) ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error) {
	out := []types.SessionSummary{}
	for _, s := range f.sessions {
		if s.RoleID != roleID {
			continue
		}
		out = append(out, types.SessionSummary{ID: s.ID, RoleID: s.RoleID, Title: s.Title, Status: s.Status, LastActive: s.LastActive})
	}
	return out, nil
}

func (f *fakeGatewaySessions) ListGroupSessions(ctx context.Context, groupID string) ([]types.SessionSummary, error) {
	out := []types.SessionSummary{}
	for _, s := range f.sessions {
		if s.GroupID != groupID {
			continue
		}
		out = append(out, types.SessionSummary{ID: s.ID, GroupID: s.GroupID, Title: s.Title, Status: s.Status, LastActive: s.LastActive})
	}
	return out, nil
}

func (f *fakeGatewaySessions) ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error) {
	out := []types.SessionSummary{}
	for _, s := range f.sessions {
		if s.WorkspaceID != workspaceID || s.RoleID != roleID {
			continue
		}
		out = append(out, types.SessionSummary{ID: s.ID, RoleID: s.RoleID, WorkspaceID: s.WorkspaceID, Title: s.Title, Status: s.Status, LastActive: s.LastActive})
	}
	return out, nil
}

func (f *fakeGatewaySessions) DeleteSession(ctx context.Context, roleID string, sessionID string) error {
	delete(f.sessions, roleID+"/"+sessionID)
	return nil
}

func (f *fakeGatewaySessions) DeleteGroupSession(ctx context.Context, groupID string, sessionID string) error {
	delete(f.sessions, "groups/"+groupID+"/"+sessionID)
	return nil
}

func (f *fakeGatewaySessions) DeleteWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) error {
	delete(f.sessions, "workspaces/"+workspaceID+"/"+roleID+"/"+sessionID)
	return nil
}

func (f *fakeGatewaySessions) UpdateSessionTitle(ctx context.Context, roleID string, sessionID string, title string) (types.Session, error) {
	session := f.sessions[roleID+"/"+sessionID]
	session.Title = title
	session.UpdatedAt = time.Now().UTC()
	f.sessions[roleID+"/"+sessionID] = session
	return session, nil
}

func (f *fakeGatewaySessions) UpdateGroupSessionTitle(ctx context.Context, groupID string, sessionID string, title string) (types.Session, error) {
	session := f.sessions["groups/"+groupID+"/"+sessionID]
	session.Title = title
	session.UpdatedAt = time.Now().UTC()
	f.sessions["groups/"+groupID+"/"+sessionID] = session
	return session, nil
}

func (f *fakeGatewaySessions) UpdateWorkspaceSessionTitle(ctx context.Context, workspaceID string, roleID string, sessionID string, title string) (types.Session, error) {
	session := f.sessions["workspaces/"+workspaceID+"/"+roleID+"/"+sessionID]
	session.Title = title
	session.UpdatedAt = time.Now().UTC()
	f.sessions["workspaces/"+workspaceID+"/"+roleID+"/"+sessionID] = session
	return session, nil
}

func (f *fakeGatewaySessions) UpdateSessionSettings(ctx context.Context, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	return f.updateSessionSettingsByKey(roleID+"/"+sessionID, patch)
}

func (f *fakeGatewaySessions) UpdateGroupSessionSettings(ctx context.Context, groupID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	return f.updateSessionSettingsByKey("groups/"+groupID+"/"+sessionID, patch)
}

func (f *fakeGatewaySessions) UpdateWorkspaceSessionSettings(ctx context.Context, workspaceID string, roleID string, sessionID string, patch types.SessionSettingsPatch) (types.Session, error) {
	return f.updateSessionSettingsByKey("workspaces/"+workspaceID+"/"+roleID+"/"+sessionID, patch)
}

func (f *fakeGatewaySessions) updateSessionSettingsByKey(key string, patch types.SessionSettingsPatch) (types.Session, error) {
	session := f.sessions[key]
	if patch.StreamEnabled != nil {
		session.Metadata = types.PutStreamEnabledSessionMetadata(session.Metadata, *patch.StreamEnabled)
	}
	if patch.ReasoningEffort != nil {
		if session.Metadata == nil {
			session.Metadata = map[string]string{}
		}
		delete(session.Metadata, types.SessionMetadataReasoningEffort)
		if value := strings.TrimSpace(*patch.ReasoningEffort); value != "" {
			session.Metadata[types.SessionMetadataReasoningEffort] = value
		}
	}
	if patch.ModelOverride != nil {
		if strings.TrimSpace(patch.ModelOverride.ModelID) == "" {
			session.Metadata = types.ClearModelOverrideSessionMetadata(session.Metadata)
		} else {
			normalized, ok := types.NormalizeModelOverrideCoordinate(*patch.ModelOverride)
			if !ok {
				return types.Session{}, gatewayInvalid("session model override is incomplete", nil)
			}
			session.Metadata = types.PutModelOverrideSessionMetadata(session.Metadata, normalized)
		}
	}
	session.UpdatedAt = time.Now().UTC()
	f.sessions[key] = session
	return session, nil
}

func (f *fakeGatewaySessions) UpdateSessionHookPrompt(ctx context.Context, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error) {
	return f.updateSessionHookPromptByKey(roleID+"/"+sessionID, selection)
}

func (f *fakeGatewaySessions) UpdateGroupSessionHookPrompt(ctx context.Context, groupID string, sessionID string, selection types.HookPromptSelection) (types.Session, error) {
	return f.updateSessionHookPromptByKey("groups/"+groupID+"/"+sessionID, selection)
}

func (f *fakeGatewaySessions) UpdateWorkspaceSessionHookPrompt(ctx context.Context, workspaceID string, roleID string, sessionID string, selection types.HookPromptSelection) (types.Session, error) {
	return f.updateSessionHookPromptByKey("workspaces/"+workspaceID+"/"+roleID+"/"+sessionID, selection)
}

func (f *fakeGatewaySessions) updateSessionHookPromptByKey(key string, selection types.HookPromptSelection) (types.Session, error) {
	session := f.sessions[key]
	session.Metadata = types.PutHookPromptSessionMetadata(session.Metadata, selection)
	session.UpdatedAt = time.Now().UTC()
	f.sessions[key] = session
	return session, nil
}

func (f *fakeGatewaySessions) UpdateSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error) {
	session := f.sessions[roleID+"/"+sessionID]
	updated := types.Message{}
	for i := range session.Messages {
		if session.Messages[i].ID == messageID {
			if patch.Content != nil {
				session.Messages[i].Content = *patch.Content
			}
			if patch.Parts != nil {
				session.Messages[i].Parts = append([]types.MessagePart(nil), (*patch.Parts)...)
			}
			session.Messages[i].UpdatedAt = time.Now().UTC()
			updated = session.Messages[i]
		}
	}
	f.sessions[roleID+"/"+sessionID] = session
	return updated, nil
}

func (f *fakeGatewaySessions) UpdateGroupSessionMessage(ctx context.Context, groupID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error) {
	return f.updateSessionMessageByKey("groups/"+groupID+"/"+sessionID, messageID, patch)
}

func (f *fakeGatewaySessions) UpdateWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string, patch types.SessionMessagePatch) (types.Message, error) {
	return f.updateSessionMessageByKey("workspaces/"+workspaceID+"/"+roleID+"/"+sessionID, messageID, patch)
}

func (f *fakeGatewaySessions) DeleteSessionMessage(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error) {
	session := f.sessions[roleID+"/"+sessionID]
	next := make([]types.Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.ID != messageID {
			next = append(next, message)
		}
	}
	session.Messages = next
	f.sessions[roleID+"/"+sessionID] = session
	return session, nil
}

func (f *fakeGatewaySessions) DeleteGroupSessionMessage(ctx context.Context, groupID string, sessionID string, messageID string) (types.Session, error) {
	return f.deleteSessionMessageByKey("groups/"+groupID+"/"+sessionID, messageID)
}

func (f *fakeGatewaySessions) DeleteWorkspaceSessionMessage(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error) {
	return f.deleteSessionMessageByKey("workspaces/"+workspaceID+"/"+roleID+"/"+sessionID, messageID)
}

func (f *fakeGatewaySessions) DeleteSessionMessageSubtree(ctx context.Context, roleID string, sessionID string, messageID string) (types.Session, error) {
	return f.DeleteSessionMessage(ctx, roleID, sessionID, messageID)
}

func (f *fakeGatewaySessions) DeleteGroupSessionMessageSubtree(ctx context.Context, groupID string, sessionID string, messageID string) (types.Session, error) {
	return f.DeleteGroupSessionMessage(ctx, groupID, sessionID, messageID)
}

func (f *fakeGatewaySessions) DeleteWorkspaceSessionMessageSubtree(ctx context.Context, workspaceID string, roleID string, sessionID string, messageID string) (types.Session, error) {
	return f.DeleteWorkspaceSessionMessage(ctx, workspaceID, roleID, sessionID, messageID)
}

func (f *fakeGatewaySessions) sessionKey(session types.Session) string {
	if strings.TrimSpace(session.GroupID) != "" {
		return "groups/" + session.GroupID + "/" + session.ID
	}
	if strings.TrimSpace(session.WorkspaceID) != "" {
		return "workspaces/" + session.WorkspaceID + "/" + session.RoleID + "/" + session.ID
	}
	return session.RoleID + "/" + session.ID
}

func (f *fakeGatewaySessions) updateSessionMessageByKey(key string, messageID string, patch types.SessionMessagePatch) (types.Message, error) {
	session := f.sessions[key]
	updated := types.Message{}
	for i := range session.Messages {
		if session.Messages[i].ID == messageID {
			if patch.Content != nil {
				session.Messages[i].Content = *patch.Content
			}
			if patch.Parts != nil {
				session.Messages[i].Parts = append([]types.MessagePart(nil), (*patch.Parts)...)
			}
			session.Messages[i].UpdatedAt = time.Now().UTC()
			updated = session.Messages[i]
		}
	}
	f.sessions[key] = session
	return updated, nil
}

func (f *fakeGatewaySessions) deleteSessionMessageByKey(key string, messageID string) (types.Session, error) {
	session := f.sessions[key]
	next := make([]types.Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.ID != messageID {
			next = append(next, message)
		}
	}
	session.Messages = next
	f.sessions[key] = session
	return session, nil
}

func (f *fakeGatewaySessions) LoadSessionAttachmentImage(ctx context.Context, relPath string) (string, error) {
	if strings.TrimSpace(relPath) == "" {
		return "", errors.New("path missing")
	}
	return "data:image/png;base64,iVBORw0KGgo=", nil
}

func (f *fakeGatewaySessions) LoadSessionFavorites(ctx context.Context) (types.SessionFavorites, error) {
	return f.favorites, nil
}

func (f *fakeGatewaySessions) SaveSessionFavorites(ctx context.Context, favorites types.SessionFavorites) (types.SessionFavorites, error) {
	f.favorites = favorites
	return f.favorites, nil
}

func (f *fakeGatewaySessions) LoadSessionDesks(ctx context.Context) (types.SessionDesks, error) {
	return f.desks, nil
}

func (f *fakeGatewaySessions) SaveSessionDesks(ctx context.Context, desks types.SessionDesks) (types.SessionDesks, error) {
	f.desks = desks
	return f.desks, nil
}

type fakeGatewayRuntime struct {
	mu                sync.Mutex
	started           types.RunRequest
	runs              map[string]types.RunState
	subscribers       []chan types.RunEvent
	conversationImage    types.ConversationImageConfig
	toolAutoAsync        types.ToolAutoAsyncConfig
	toolParallelLimit    types.ToolParallelLimitConfig
	toolParallelLimitSet bool
}

func newFakeGatewayRuntime() *fakeGatewayRuntime {
	return &fakeGatewayRuntime{runs: map[string]types.RunState{"run-1": {ID: "run-1", Status: types.RunStatusRunning}}}
}

func (f *fakeGatewayRuntime) StartRun(ctx context.Context, request types.RunRequest) (types.RunState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = request
	state := types.RunState{ID: "run-1", RoleID: request.RoleID, Status: types.RunStatusCreated}
	f.runs[state.ID] = state
	return state, nil
}

func (f *fakeGatewayRuntime) SubmitToolConfirmation(ctx context.Context, confirmation types.ToolConfirmation) error {
	return nil
}
func (f *fakeGatewayRuntime) CancelRun(ctx context.Context, runID string) error { return nil }

func (f *fakeGatewayRuntime) GetRun(ctx context.Context, runID string) (types.RunState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state, ok := f.runs[runID]
	if !ok {
		return types.RunState{}, errors.New("missing")
	}
	return state, nil
}

func (f *fakeGatewayRuntime) ListActiveRuns(ctx context.Context) ([]types.RunState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	runs := make([]types.RunState, 0, len(f.runs))
	for _, state := range f.runs {
		if state.Status == types.RunStatusCreated || state.Status == types.RunStatusRunning || state.Status == types.RunStatusWaitingConfirmation {
			runs = append(runs, state)
		}
	}
	return runs, nil
}

func (f *fakeGatewayRuntime) ListAsyncToolTasks(ctx context.Context, query types.AsyncToolTaskQuery) ([]types.AsyncToolTask, error) {
	return []types.AsyncToolTask{}, nil
}

func (f *fakeGatewayRuntime) LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conversationImage == (types.ConversationImageConfig{}) {
		return types.DefaultConversationImageConfig(), nil
	}
	return f.conversationImage, nil
}

func (f *fakeGatewayRuntime) SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conversationImage = types.NormalizeConversationImageConfig(config)
	return f.conversationImage, nil
}

func (f *fakeGatewayRuntime) LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.toolAutoAsync == (types.ToolAutoAsyncConfig{}) {
		return types.DefaultToolAutoAsyncConfig(), nil
	}
	return f.toolAutoAsync, nil
}

func (f *fakeGatewayRuntime) SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if config.TimeoutMs != 0 && !types.ToolAutoAsyncTimeoutMsValid(config.TimeoutMs) {
		return types.ToolAutoAsyncConfig{}, apperrors.New("agent-runtime-system", "runtime.invalid_request", "tool auto async timeout is out of range")
	}
	f.toolAutoAsync = types.NormalizeToolAutoAsyncConfig(config)
	return f.toolAutoAsync, nil
}

func (f *fakeGatewayRuntime) LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.toolParallelLimitSet {
		return types.DefaultToolParallelLimitConfig(), nil
	}
	return f.toolParallelLimit, nil
}

func (f *fakeGatewayRuntime) SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !types.ToolParallelLimitValid(config.MaxParallelTools) {
		return types.ToolParallelLimitConfig{}, apperrors.New("agent-runtime-system", "runtime.invalid_request", "max parallel tools must be at least 1")
	}
	f.toolParallelLimitSet = true
	f.toolParallelLimit = types.NormalizeToolParallelLimitConfig(config)
	f.toolParallelLimit.UpdatedAt = time.Now().UTC()
	return f.toolParallelLimit, nil
}

func (f *fakeGatewayRuntime) Subscribe(ctx context.Context) (<-chan types.RunEvent, func(), error) {
	ch := make(chan types.RunEvent, 16)
	f.mu.Lock()
	f.subscribers = append(f.subscribers, ch)
	f.mu.Unlock()
	unsubscribe := func() { close(ch) }
	return ch, unsubscribe, nil
}

func (f *fakeGatewayRuntime) waitSubscribers(t *testing.T, count int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		current := len(f.subscribers)
		f.mu.Unlock()
		if current >= count {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("runtime subscriber count did not reach %d", count)
}

func (f *fakeGatewayRuntime) publish(event types.RunEvent) {
	f.mu.Lock()
	subscribers := append([]chan types.RunEvent(nil), f.subscribers...)
	f.mu.Unlock()
	for _, ch := range subscribers {
		ch <- event
	}
}

type fakeGatewayRoles struct {
	roles   map[string]types.Role
	avatars map[string]string
	order   []string
}

func newFakeGatewayRoles() *fakeGatewayRoles {
	return &fakeGatewayRoles{roles: map[string]types.Role{}, avatars: map[string]string{}}
}
func (f *fakeGatewayRoles) SaveRole(ctx context.Context, role types.Role) error {
	f.roles[role.ID] = role
	return nil
}
func (f *fakeGatewayRoles) LoadRole(ctx context.Context, roleID string) (types.Role, error) {
	return f.roles[roleID], nil
}
func (f *fakeGatewayRoles) ListRoles(ctx context.Context) ([]types.RoleSummary, error) {
	roles := make([]types.RoleSummary, 0, len(f.roles))
	for _, role := range f.roles {
		roles = append(roles, types.RoleSummary{ID: role.ID, Name: role.Name})
	}
	return roles, nil
}
func (f *fakeGatewayRoles) ReorderRoles(ctx context.Context, roleIDs []string) error {
	f.order = append([]string(nil), roleIDs...)
	return nil
}
func (f *fakeGatewayRoles) DeleteRole(ctx context.Context, roleID string) error {
	delete(f.roles, roleID)
	delete(f.avatars, roleID)
	return nil
}
func (f *fakeGatewayRoles) SaveRoleAvatar(ctx context.Context, roleID string, dataURL string) error {
	f.avatars[roleID] = dataURL
	return nil
}
func (f *fakeGatewayRoles) LoadRoleAvatar(ctx context.Context, roleID string) (string, error) {
	return f.avatars[roleID], nil
}
func (f *fakeGatewayRoles) DeleteRoleAvatar(ctx context.Context, roleID string) error {
	delete(f.avatars, roleID)
	return nil
}

type fakeGatewayGroups struct {
	groups  map[string]types.ChatGroup
	avatars map[string]string
}

func newFakeGatewayGroups() *fakeGatewayGroups {
	return &fakeGatewayGroups{groups: map[string]types.ChatGroup{}, avatars: map[string]string{}}
}

func (f *fakeGatewayGroups) SaveChatGroup(ctx context.Context, group types.ChatGroup) error {
	f.groups[group.ID] = group
	return nil
}

func (f *fakeGatewayGroups) LoadChatGroup(ctx context.Context, groupID string) (types.ChatGroup, error) {
	group, ok := f.groups[groupID]
	if !ok {
		return types.ChatGroup{}, errors.New("group missing")
	}
	return group, nil
}

func (f *fakeGatewayGroups) ListChatGroups(ctx context.Context) ([]types.ChatGroupSummary, error) {
	groups := make([]types.ChatGroupSummary, 0, len(f.groups))
	for _, group := range f.groups {
		groups = append(groups, types.ChatGroupSummary{ID: group.ID, Name: group.Name, UpdatedAt: group.UpdatedAt})
	}
	return groups, nil
}

func (f *fakeGatewayGroups) DeleteChatGroup(ctx context.Context, groupID string) error {
	delete(f.groups, groupID)
	delete(f.avatars, groupID)
	return nil
}

func (f *fakeGatewayGroups) SaveChatGroupAvatar(ctx context.Context, groupID string, dataURL string) error {
	f.avatars[groupID] = dataURL
	return nil
}

func (f *fakeGatewayGroups) LoadChatGroupAvatar(ctx context.Context, groupID string) (string, error) {
	return f.avatars[groupID], nil
}

func (f *fakeGatewayGroups) DeleteChatGroupAvatar(ctx context.Context, groupID string) error {
	delete(f.avatars, groupID)
	return nil
}

type fakeGatewayProviders struct {
	providers          map[string]types.Provider
	modelGroups        []types.ModelGroup
	modelRequestConfig types.ModelRequestConfig
	// strategies 是策略清单接口要转发的静态事实，由用例按需装配。
	strategies []types.RotationStrategyOption
	// capabilityProtocols / capabilityEfforts 是能力清单接口要转发的静态事实，由用例按需装配。
	capabilityProtocols []types.CapabilityOption
	capabilityEfforts   []types.CapabilityOption
	order               []string
}

func newFakeGatewayProviders() *fakeGatewayProviders {
	return &fakeGatewayProviders{providers: map[string]types.Provider{}}
}
func (f *fakeGatewayProviders) SaveProvider(ctx context.Context, provider types.Provider) error {
	f.providers[provider.ID] = provider
	return nil
}
func (f *fakeGatewayProviders) LoadProvider(ctx context.Context, providerID string) (types.Provider, error) {
	return f.providers[providerID], nil
}
func (f *fakeGatewayProviders) ListProviders(ctx context.Context) ([]types.ProviderSummary, error) {
	providers := make([]types.ProviderSummary, 0, len(f.providers))
	for _, provider := range f.providers {
		apiKeyCount := len(provider.APIKeys)
		enabledAPIKeyCount := 0
		for _, key := range provider.APIKeys {
			if key.Enabled {
				enabledAPIKeyCount++
			}
		}
		if apiKeyCount == 0 && provider.Key != "" {
			apiKeyCount = 1
			enabledAPIKeyCount = 1
		}
		providers = append(providers, types.ProviderSummary{ID: provider.ID, Name: provider.Name, Protocol: provider.Protocol, APIKeyCount: apiKeyCount, EnabledAPIKeyCount: enabledAPIKeyCount, RegisteredModelCount: len(provider.RegisteredModels)})
	}
	return providers, nil
}
func (f *fakeGatewayProviders) ReorderProviders(ctx context.Context, providerIDs []string) error {
	f.order = append([]string(nil), providerIDs...)
	return nil
}
func (f *fakeGatewayProviders) DeleteProvider(ctx context.Context, providerID string) error {
	delete(f.providers, providerID)
	return nil
}
func (f *fakeGatewayProviders) LoadModelRequestConfig(ctx context.Context) (types.ModelRequestConfig, error) {
	return f.modelRequestConfig, nil
}
func (f *fakeGatewayProviders) SaveModelRequestConfig(ctx context.Context, config types.ModelRequestConfig) (types.ModelRequestConfig, error) {
	f.modelRequestConfig = config
	return f.modelRequestConfig, nil
}
func (f *fakeGatewayProviders) LoadModelGroups(ctx context.Context) ([]types.ModelGroup, error) {
	return f.modelGroups, nil
}
func (f *fakeGatewayProviders) SaveModelGroups(ctx context.Context, groups []types.ModelGroup) ([]types.ModelGroup, error) {
	f.modelGroups = groups
	return f.modelGroups, nil
}
func (f *fakeGatewayProviders) RotationStrategies() []types.RotationStrategyOption {
	return f.strategies
}
func (f *fakeGatewayProviders) Capabilities() types.Capabilities {
	return types.Capabilities{Protocols: f.capabilityProtocols, ReasoningEfforts: f.capabilityEfforts}
}
func (f *fakeGatewayProviders) RefreshModels(ctx context.Context, providerID string) ([]types.ModelInfo, error) {
	return []types.ModelInfo{{ID: "gpt-4.1", Name: "GPT-4.1"}}, nil
}

type fakeGatewayTools struct {
	tools           map[string]types.ToolDefinition
	lastImportBytes []byte
	order           []string
}

func newFakeGatewayTools() *fakeGatewayTools {
	return &fakeGatewayTools{tools: map[string]types.ToolDefinition{}}
}
func (f *fakeGatewayTools) SaveTool(ctx context.Context, tool types.ToolDefinition) error {
	f.tools[tool.ID] = tool
	return nil
}
func (f *fakeGatewayTools) LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	return f.tools[toolID], nil
}
func (f *fakeGatewayTools) ListTools(ctx context.Context) ([]types.ToolSummary, error) {
	tools := make([]types.ToolSummary, 0, len(f.tools))
	for _, tool := range f.tools {
		tools = append(tools, types.ToolSummary{ID: tool.ID, Name: tool.Name, Description: tool.Description, Type: tool.Type})
	}
	return tools, nil
}

func (f *fakeGatewayTools) ReorderTools(ctx context.Context, toolIDs []string) error {
	f.order = append([]string(nil), toolIDs...)
	return nil
}

func (f *fakeGatewayTools) SaveToolUserSettings(ctx context.Context, toolID string, settings types.ToolUserSettings) (types.ToolDefinition, error) {
	tool := f.tools[toolID]
	tool.UserConfig = settings.UserConfig
	tool.PromptDescriptionOverride = settings.PromptDescriptionOverride
	for _, write := range settings.ConfigFiles {
		path := write.Path
		if write.Deleted {
			files := tool.ConfigFiles[:0]
			for _, file := range tool.ConfigFiles {
				if file.Path != path {
					files = append(files, file)
				}
			}
			tool.ConfigFiles = files
			continue
		}
		replaced := false
		for index := range tool.ConfigFiles {
			if tool.ConfigFiles[index].Path == path {
				tool.ConfigFiles[index].Content = write.Content
				replaced = true
				break
			}
		}
		if !replaced {
			tool.ConfigFiles = append(tool.ConfigFiles, types.ToolConfigFile{Path: path, Content: write.Content})
		}
	}
	f.tools[toolID] = tool
	return tool, nil
}

func (f *fakeGatewayTools) LoadToolConfigFiles(ctx context.Context, toolID string) ([]types.ToolConfigFile, error) {
	return f.tools[toolID].ConfigFiles, nil
}

func (f *fakeGatewayTools) LoadToolWorkDirectoryConfig(ctx context.Context) (types.ToolWorkDirectoryConfig, error) {
	return types.ToolWorkDirectoryConfig{Directory: types.DefaultToolWorkDirectory()}, nil
}

func (f *fakeGatewayTools) SaveToolWorkDirectoryConfig(ctx context.Context, config types.ToolWorkDirectoryConfig) (types.ToolWorkDirectoryConfig, error) {
	config.Directory = types.NormalizeToolWorkDirectory(config.Directory)
	return config, nil
}

func (f *fakeGatewayTools) InstallTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID}, Status: types.ArtifactStatusActive, CurrentVersion: "0.1.0", Installed: true}, nil
}

func (f *fakeGatewayTools) ImportToolPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error) {
	if payload, err := os.ReadFile(archivePath); err == nil {
		f.lastImportBytes = payload
	}
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "imported"}, Status: types.ArtifactStatusPreparing}, nil
}

func (f *fakeGatewayTools) UpdateTool(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID}, Status: types.ArtifactStatusActive, CurrentVersion: "0.1.1", Installed: true}, nil
}

func (f *fakeGatewayTools) ToolInstallState(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID}, Status: types.ArtifactStatusNotInstalled}, nil
}

func (f *fakeGatewayTools) CancelToolOperation(ctx context.Context, toolID string) (types.ArtifactInstallState, error) {
	return types.ArtifactInstallState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID}, Status: types.ArtifactStatusCancelled}, nil
}

func (f *fakeGatewayTools) ListToolOperations(ctx context.Context) ([]types.ArtifactInstallState, error) {
	return []types.ArtifactInstallState{}, nil
}

func (f *fakeGatewayTools) ToolActivity(ctx context.Context, toolID string) (types.ArtifactActivityState, error) {
	return types.ArtifactActivityState{Artifact: types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID}}, nil
}

func (f *fakeGatewayTools) StopToolExecution(ctx context.Context, toolID string) (types.ToolStopResult, error) {
	return types.ToolStopResult{Terminated: 1}, nil
}

type fakeGatewayStickers struct {
	categories        map[string]map[string]types.StickerItem
	images            map[string]string
	config            types.StickerNamingConfig
	mermaid           types.MermaidFixConfig
	title             types.ChatTitleNamingConfig
	compressionConfig types.ContextCompressionConfig
	categoryOrder     []string
	itemOrders        map[string][]string
}

func newFakeGatewayStickers() *fakeGatewayStickers {
	now := time.Now().UTC()
	return &fakeGatewayStickers{
		categories: map[string]map[string]types.StickerItem{},
		images:     map[string]string{},
		config:     types.StickerNamingConfig{Enabled: true, Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, SystemPrompt: types.DefaultStickerNamingSystemPrompt, UpdatedAt: now},
		mermaid:    types.MermaidFixConfig{Enabled: true, Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, SystemPrompt: types.DefaultMermaidFixSystemPrompt, UpdatedAt: now},
		title:      types.ChatTitleNamingConfig{Enabled: true, Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}, SystemPrompt: types.DefaultChatTitleNamingSystemPrompt, UpdatedAt: now},
		compressionConfig: types.ContextCompressionConfig{
			Coordinate:           types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
			RetainRecentMessages: types.DefaultContextCompressionRetainRecentMessages,
			UpdatedAt:            now,
		},
	}
}

func (f *fakeGatewayStickers) CreateStickerCategory(ctx context.Context, categoryName string) (types.StickerCategory, error) {
	name := strings.TrimSpace(categoryName)
	if name == "" {
		return types.StickerCategory{}, errors.New("category missing")
	}
	if f.categories[name] == nil {
		f.categories[name] = map[string]types.StickerItem{}
	}
	return types.StickerCategory{Name: name, Items: []types.StickerItem{}, UpdatedAt: time.Now().UTC()}, nil
}

func (f *fakeGatewayStickers) ListStickerCategories(ctx context.Context) ([]types.StickerCategorySummary, error) {
	summaries := make([]types.StickerCategorySummary, 0, len(f.categories))
	for name, items := range f.categories {
		summaries = append(summaries, types.StickerCategorySummary{Name: name, Count: len(items), UpdatedAt: time.Now().UTC()})
	}
	return summaries, nil
}

func (f *fakeGatewayStickers) ReorderStickerCategories(ctx context.Context, names []string) error {
	f.categoryOrder = append([]string(nil), names...)
	return nil
}

func (f *fakeGatewayStickers) LoadStickerCategory(ctx context.Context, categoryName string) (types.StickerCategory, error) {
	name := strings.TrimSpace(categoryName)
	itemsByName := f.categories[name]
	items := make([]types.StickerItem, 0, len(itemsByName))
	for _, item := range itemsByName {
		items = append(items, item)
	}
	return types.StickerCategory{Name: name, Items: items, UpdatedAt: time.Now().UTC()}, nil
}

func (f *fakeGatewayStickers) LoadStickerLibrary(ctx context.Context) (types.StickerLibrary, error) {
	summaries, _ := f.ListStickerCategories(ctx)
	library := types.StickerLibrary{Categories: summaries, Map: map[string][]types.StickerItem{}, UpdatedAt: time.Now().UTC()}
	for _, summary := range summaries {
		category, _ := f.LoadStickerCategory(ctx, summary.Name)
		library.Map[summary.Name] = category.Items
	}
	return library, nil
}

func (f *fakeGatewayStickers) AddSticker(ctx context.Context, categoryName string, stickerName string, dataURL string) (types.StickerItem, error) {
	categoryName = strings.TrimSpace(categoryName)
	stickerName = strings.TrimSpace(stickerName)
	if f.categories[categoryName] == nil {
		f.categories[categoryName] = map[string]types.StickerItem{}
	}
	item := types.StickerItem{ID: "sticker-1", Name: stickerName, RelPath: "stickers/" + categoryName + "/sticker-1/image.png", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	f.categories[categoryName][stickerName] = item
	f.images[item.RelPath] = dataURL
	return item, nil
}

func (f *fakeGatewayStickers) ReorderStickers(ctx context.Context, categoryName string, names []string) error {
	if f.itemOrders == nil {
		f.itemOrders = map[string][]string{}
	}
	f.itemOrders[categoryName] = append([]string(nil), names...)
	return nil
}

func (f *fakeGatewayStickers) RenameSticker(ctx context.Context, categoryName string, oldStickerName string, newStickerName string) (types.StickerItem, error) {
	items := f.categories[strings.TrimSpace(categoryName)]
	item := items[strings.TrimSpace(oldStickerName)]
	delete(items, strings.TrimSpace(oldStickerName))
	item.Name = strings.TrimSpace(newStickerName)
	item.UpdatedAt = time.Now().UTC()
	items[item.Name] = item
	return item, nil
}

func (f *fakeGatewayStickers) DeleteSticker(ctx context.Context, categoryName string, stickerName string) error {
	delete(f.categories[strings.TrimSpace(categoryName)], strings.TrimSpace(stickerName))
	return nil
}

func (f *fakeGatewayStickers) DeleteStickerCategory(ctx context.Context, categoryName string) error {
	delete(f.categories, strings.TrimSpace(categoryName))
	return nil
}

func (f *fakeGatewayStickers) LoadStickerImage(ctx context.Context, relPath string) (string, error) {
	return f.images[strings.TrimSpace(relPath)], nil
}

func (f *fakeGatewayStickers) LoadStickerNamingConfig(ctx context.Context) (types.StickerNamingConfig, error) {
	return f.config, nil
}

func (f *fakeGatewayStickers) SaveStickerNamingConfig(ctx context.Context, config types.StickerNamingConfig) (types.StickerNamingConfig, error) {
	f.config = config
	return f.config, nil
}

func (f *fakeGatewayStickers) LoadMermaidFixConfig(ctx context.Context) (types.MermaidFixConfig, error) {
	return f.mermaid, nil
}

func (f *fakeGatewayStickers) SaveMermaidFixConfig(ctx context.Context, config types.MermaidFixConfig) (types.MermaidFixConfig, error) {
	f.mermaid = config
	return f.mermaid, nil
}

func (f *fakeGatewayStickers) LoadChatTitleNamingConfig(ctx context.Context) (types.ChatTitleNamingConfig, error) {
	return f.title, nil
}

func (f *fakeGatewayStickers) SaveChatTitleNamingConfig(ctx context.Context, config types.ChatTitleNamingConfig) (types.ChatTitleNamingConfig, error) {
	f.title = config
	return f.title, nil
}

func (f *fakeGatewayStickers) LoadContextCompressionConfig(ctx context.Context) (types.ContextCompressionConfig, error) {
	return f.compressionConfig, nil
}

func (f *fakeGatewayStickers) SaveContextCompressionConfig(ctx context.Context, config types.ContextCompressionConfig) (types.ContextCompressionConfig, error) {
	f.compressionConfig = config
	return f.compressionConfig, nil
}

type fakeGatewayAssist struct {
	stickers      *fakeGatewayStickers
	lastChatTitle types.ChatTitleRequest
	lastMermaid   types.MermaidFixRequest
}

func (f *fakeGatewayAssist) GenerateStickerName(ctx context.Context, request types.StickerNameRequest) (types.StickerNameResult, error) {
	if !f.stickers.config.Enabled {
		return types.StickerNameResult{}, errors.New("disabled")
	}
	item, err := f.stickers.RenameSticker(ctx, request.CategoryName, request.StickerName, "AI 命名")
	if err != nil {
		return types.StickerNameResult{}, err
	}
	return types.StickerNameResult{Name: item.Name, Sticker: item, Changed: true}, nil
}

func (f *fakeGatewayAssist) GenerateChatTitle(ctx context.Context, request types.ChatTitleRequest) (types.ChatTitleResult, error) {
	f.lastChatTitle = request
	if !f.stickers.title.Enabled {
		return types.ChatTitleResult{}, errors.New("disabled")
	}
	return types.ChatTitleResult{Title: "AI 标题"}, nil
}

func (f *fakeGatewayAssist) FixMermaidInMessage(ctx context.Context, request types.MermaidFixRequest) (types.MermaidFixResult, error) {
	f.lastMermaid = request
	if !f.stickers.mermaid.Enabled {
		return types.MermaidFixResult{}, errors.New("disabled")
	}
	return types.MermaidFixResult{MessageID: request.MessageID, MermaidSource: "graph TD\nA-->B", UpdatedContent: "```mermaid\ngraph TD\nA-->B\n```"}, nil
}

func decodeResponseData[T any](t *testing.T, body string) T {
	t.Helper()
	var payload struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	return payload.Data
}

type fakeGatewayPromptLibraries struct {
	library   types.PromptLibrary
	scope     string
	ownerID   string
	deletedID string
}

func newFakeGatewayPromptLibraries() *fakeGatewayPromptLibraries {
	return &fakeGatewayPromptLibraries{library: types.PromptLibrary{Prompts: []types.Prompt{}}}
}

func (f *fakeGatewayPromptLibraries) LoadPromptLibrary(ctx context.Context, scope string, ownerID string) (types.PromptLibrary, error) {
	f.scope, f.ownerID = scope, ownerID
	return f.library, nil
}

func (f *fakeGatewayPromptLibraries) SavePromptLibrary(ctx context.Context, scope string, ownerID string, library types.PromptLibrary) (types.PromptLibrary, error) {
	f.scope, f.ownerID, f.library = scope, ownerID, library
	return f.library, nil
}

func (f *fakeGatewayPromptLibraries) DeletePrompt(ctx context.Context, scope string, ownerID string, promptID string) (types.PromptLibrary, error) {
	f.scope, f.ownerID, f.deletedID = scope, ownerID, promptID
	remaining := make([]types.Prompt, 0, len(f.library.Prompts))
	for _, prompt := range f.library.Prompts {
		if prompt.ID != promptID {
			remaining = append(remaining, prompt)
		}
	}
	f.library = types.PromptLibrary{Prompts: remaining}
	return f.library, nil
}

type fakeGatewayPromptFolders struct {
	library  types.PromptFolderLibrary
	scope    string
	ownerID  string
	folderID string
	promptID string
	name     string
	parentID string
	order    []string
}

func newFakeGatewayPromptFolders() *fakeGatewayPromptFolders {
	return &fakeGatewayPromptFolders{library: types.PromptFolderLibrary{RootFolderIDs: []string{}, Folders: []types.PromptFolder{}}}
}

func (f *fakeGatewayPromptFolders) LoadPromptFolders(ctx context.Context, scope string, ownerID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID = scope, ownerID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) SavePromptFolders(ctx context.Context, scope string, ownerID string, library types.PromptFolderLibrary) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.library = scope, ownerID, library
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) DeletePromptFolder(ctx context.Context, scope string, ownerID string, folderID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID = scope, ownerID, folderID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) RenamePromptFolder(ctx context.Context, scope string, ownerID string, folderID string, name string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.name = scope, ownerID, folderID, name
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) ReorderPromptFolderEntries(ctx context.Context, scope string, ownerID string, parentID string, entryOrder []string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.parentID, f.order = scope, ownerID, parentID, entryOrder
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) AddPromptToFolder(ctx context.Context, scope string, ownerID string, folderID string, promptID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.promptID = scope, ownerID, folderID, promptID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) RemovePromptFromFolder(ctx context.Context, scope string, ownerID string, folderID string, promptID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.promptID = scope, ownerID, folderID, promptID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) MovePromptFolder(ctx context.Context, scope string, ownerID string, folderID string, fromParentID string, toParentID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.parentID = scope, ownerID, folderID, toParentID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) AddFolderToFolder(ctx context.Context, scope string, ownerID string, folderID string, parentID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.parentID = scope, ownerID, folderID, parentID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) MovePromptToFolder(ctx context.Context, scope string, ownerID string, promptID string, fromFolderID string, toFolderID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.promptID, f.folderID, f.parentID = scope, ownerID, promptID, fromFolderID, toFolderID
	return f.library, nil
}

func (f *fakeGatewayPromptFolders) RemoveFolderFromParent(ctx context.Context, scope string, ownerID string, folderID string, parentID string) (types.PromptFolderLibrary, error) {
	f.scope, f.ownerID, f.folderID, f.parentID = scope, ownerID, folderID, parentID
	return f.library, nil
}

// fakeGatewayTaskTrees 只记录网关搬运过来的作用域、归属与参数，判定规矩留给存储层。
type fakeGatewayTaskTrees struct {
	tree       types.TaskTree
	scope      string
	ownerID    string
	parentID   string
	taskID     string
	toParentID string
	node       types.TaskNode
	order      []string
}

func newFakeGatewayTaskTrees() *fakeGatewayTaskTrees {
	return &fakeGatewayTaskTrees{tree: types.TaskTree{Tasks: []types.TaskNode{}}}
}

func (f *fakeGatewayTaskTrees) LoadTaskTree(ctx context.Context, scope string, ownerID string) (types.TaskTree, error) {
	f.scope, f.ownerID = scope, ownerID
	return f.tree, nil
}

func (f *fakeGatewayTaskTrees) SaveTaskTree(ctx context.Context, scope string, ownerID string, tree types.TaskTree) (types.TaskTree, error) {
	f.scope, f.ownerID, f.tree = scope, ownerID, tree
	return f.tree, nil
}

func (f *fakeGatewayTaskTrees) CreateTaskNode(ctx context.Context, scope string, ownerID string, parentID string, node types.TaskNode) (types.TaskTree, error) {
	f.scope, f.ownerID, f.parentID, f.node = scope, ownerID, parentID, node
	return f.tree, nil
}

func (f *fakeGatewayTaskTrees) DeleteTaskNode(ctx context.Context, scope string, ownerID string, taskID string) (types.TaskTree, error) {
	f.scope, f.ownerID, f.taskID = scope, ownerID, taskID
	return f.tree, nil
}

func (f *fakeGatewayTaskTrees) MoveTaskNode(ctx context.Context, scope string, ownerID string, taskID string, toParentID string) (types.TaskTree, error) {
	f.scope, f.ownerID, f.taskID, f.toParentID = scope, ownerID, taskID, toParentID
	return f.tree, nil
}

func (f *fakeGatewayTaskTrees) ReorderTaskChildren(ctx context.Context, scope string, ownerID string, parentID string, taskIDs []string) (types.TaskTree, error) {
	f.scope, f.ownerID, f.parentID, f.order = scope, ownerID, parentID, taskIDs
	return f.tree, nil
}
