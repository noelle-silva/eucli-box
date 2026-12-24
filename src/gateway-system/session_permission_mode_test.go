package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

func TestSessionSettingsRouteUpdatesPermissionMode(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name       string
		path       string
		storageKey string
		session    types.Session
	}{
		{
			name:       "role session",
			path:       "/api/roles/developer/sessions/session-1/settings",
			storageKey: "developer/session-1",
			session:    types.Session{ID: "session-1", RoleID: "developer", Title: "Chat", Status: string(types.RunStatusCreated), CreatedAt: now, UpdatedAt: now, LastActive: now},
		},
		{
			name:       "workspace session",
			path:       "/api/workspaces/workspace-1/roles/developer/sessions/session-1/settings",
			storageKey: "workspaces/workspace-1/developer/session-1",
			session:    types.Session{ID: "session-1", WorkspaceID: "workspace-1", RoleID: "developer", Title: "Workspace Chat", Status: string(types.RunStatusCreated), CreatedAt: now, UpdatedAt: now, LastActive: now},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakes := newGatewayFakes()
			fakes.sessions.sessions[tc.storageKey] = tc.session
			system := newTestGateway(t, fakes)

			req := httptest.NewRequest(http.MethodPatch, tc.path, strings.NewReader(`{"permissionMode":"auto"}`))
			rec := httptest.NewRecorder()
			system.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("set auto status = %d body=%s", rec.Code, rec.Body.String())
			}
			if got := fakes.sessions.sessions[tc.storageKey].Metadata[types.SessionMetadataPermissionMode]; got != "auto" {
				t.Fatalf("permissionMode = %q, want auto", got)
			}

			req = httptest.NewRequest(http.MethodPatch, tc.path, strings.NewReader(`{"permissionMode":"standard"}`))
			rec = httptest.NewRecorder()
			system.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("reset standard status = %d body=%s", rec.Code, rec.Body.String())
			}
			if _, exists := fakes.sessions.sessions[tc.storageKey].Metadata[types.SessionMetadataPermissionMode]; exists {
				t.Fatalf("standard mode should clear metadata key, got %#v", fakes.sessions.sessions[tc.storageKey].Metadata)
			}

			req = httptest.NewRequest(http.MethodPatch, tc.path, strings.NewReader(`{"permissionMode":"bogus"}`))
			rec = httptest.NewRecorder()
			system.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("invalid permissionMode status = %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCapabilitiesRouteIncludesPermissionModes(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data types.Capabilities `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal capabilities error = %v", err)
	}
	if len(envelope.Data.PermissionModes) != 3 {
		t.Fatalf("permissionModes = %#v, want 3 options", envelope.Data.PermissionModes)
	}
}

func TestStartRunRouteRejectsInvalidPermissionMode(t *testing.T) {
	fakes := newGatewayFakes()
	system := newTestGateway(t, fakes)

	req := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"roleId":"developer","message":"hello","permissionMode":"invalid"}`))
	rec := httptest.NewRecorder()
	system.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid permissionMode run status = %d body=%s", rec.Code, rec.Body.String())
	}
}
