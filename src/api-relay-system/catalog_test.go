package apirelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
)

var (
	testNow             = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	groupCreatedAt      = time.Date(2025, 11, 1, 10, 0, 0, 0, time.UTC)
	groupModelCreatedAt = time.Date(2025, 11, 2, 10, 0, 0, 0, time.UTC)
	providerCreatedAt   = time.Date(2025, 11, 3, 10, 0, 0, 0, time.UTC)
	registeredCreatedAt = time.Date(2025, 11, 4, 10, 0, 0, 0, time.UTC)
)

type fakeProviderSystem struct {
	groups       []types.ModelGroup
	groupsErr    error
	summaries    []types.ProviderSummary
	providersErr error
	providers    map[string]types.Provider
	loadErrors   map[string]error
}

func (f *fakeProviderSystem) ListProviders(context.Context) ([]types.ProviderSummary, error) {
	if f.providersErr != nil {
		return nil, f.providersErr
	}
	return f.summaries, nil
}

func (f *fakeProviderSystem) LoadProvider(_ context.Context, providerID string) (types.Provider, error) {
	if err, ok := f.loadErrors[providerID]; ok {
		return types.Provider{}, err
	}
	provider, ok := f.providers[providerID]
	if !ok {
		return types.Provider{}, fmt.Errorf("provider %q does not exist", providerID)
	}
	return provider, nil
}

func (f *fakeProviderSystem) LoadModelGroups(context.Context) ([]types.ModelGroup, error) {
	if f.groupsErr != nil {
		return nil, f.groupsErr
	}
	return f.groups, nil
}

func (f *fakeProviderSystem) Complete(context.Context, types.ModelRequest) (types.ModelResponse, error) {
	return types.ModelResponse{}, errors.New("Complete must not be called by catalog tests")
}

func (f *fakeProviderSystem) CompleteStream(context.Context, types.ModelRequest, types.ModelStreamHandler) (types.ModelResponse, error) {
	return types.ModelResponse{}, errors.New("CompleteStream must not be called by catalog tests")
}

func relayCatalogFixture() *fakeProviderSystem {
	return &fakeProviderSystem{
		groups: []types.ModelGroup{
			{
				ID:        "group-main",
				Name:      " 主力 ",
				CreatedAt: groupCreatedAt,
				Models: []types.ModelGroupModel{
					{
						ID:        "claude-sonnet",
						Members:   []types.ModelGroupMember{{ProviderID: "provider-openrouter", ModelID: "claude"}},
						CreatedAt: groupModelCreatedAt,
					},
					{
						ID:      "   ",
						Members: []types.ModelGroupMember{{ProviderID: "provider-openrouter", ModelID: "ghost"}},
					},
					{ID: "no-members"},
					{
						ID:      "with/slash:tag",
						Members: []types.ModelGroupMember{{ProviderID: "provider-openrouter", ModelID: "slash"}},
					},
				},
			},
			{
				ID:   "group-blank",
				Name: " ",
				Models: []types.ModelGroupModel{
					{ID: "ghost", Members: []types.ModelGroupMember{{ProviderID: "provider-openrouter", ModelID: "ghost"}}},
				},
			},
			{
				ID:   "group-backup",
				Name: "备用",
				Models: []types.ModelGroupModel{
					{ID: "claude-sonnet", Members: []types.ModelGroupMember{{ProviderID: "provider-backup", ModelID: "claude"}}},
				},
			},
		},
		summaries: []types.ProviderSummary{
			{ID: "provider-openrouter"},
			{ID: "provider-blank"},
			{ID: "provider-backup"},
			{ID: "provider-mirror"},
		},
		providers: map[string]types.Provider{
			"provider-openrouter": {
				ID:        "provider-openrouter",
				Name:      "OpenRouter",
				CreatedAt: providerCreatedAt,
				Models:    []types.ModelInfo{{ID: "raw-unregistered-model"}},
				RegisteredModels: []types.ProviderRegisteredModel{
					{
						ID:            "anthropic/claude-3.7-sonnet:free",
						SourceModelID: "anthropic/claude-3.7-sonnet",
						CreatedAt:     registeredCreatedAt,
					},
					{ID: "missing-source", SourceModelID: "  "},
					{ID: "  ", SourceModelID: "whatever"},
				},
			},
			"provider-blank": {
				ID:   "provider-blank",
				Name: "  ",
				RegisteredModels: []types.ProviderRegisteredModel{
					{ID: "ghost", SourceModelID: "ghost"},
				},
			},
			"provider-backup": {
				ID:   "provider-backup",
				Name: "Backup",
				RegisteredModels: []types.ProviderRegisteredModel{
					{ID: "claude-sonnet", SourceModelID: "backup-claude"},
				},
			},
			"provider-mirror": {
				ID:   "provider-mirror",
				Name: "Mirror",
				RegisteredModels: []types.ProviderRegisteredModel{
					{ID: "claude-sonnet", SourceModelID: "mirror-claude"},
				},
			},
		},
	}
}

func newRelayForTest(t *testing.T, providers ProviderSystem) *system {
	t.Helper()
	relay, err := NewSystem(providers)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	typed, ok := relay.(*system)
	if !ok {
		t.Fatalf("NewSystem() returned %T, want *system", relay)
	}
	typed.now = func() time.Time { return testNow }
	return typed
}

func TestNewSystemRequiresProviderSystem(t *testing.T) {
	if _, err := NewSystem(nil); err == nil {
		t.Fatal("NewSystem(nil) error = nil, want error")
	}
	relay, err := NewSystem(&fakeProviderSystem{})
	if err != nil {
		t.Fatalf("NewSystem() error = %v, want nil", err)
	}
	if relay == nil {
		t.Fatal("NewSystem() = nil, want non-nil system")
	}
}

func TestListModelsOrdersGroupsBeforeProvidersAndFilters(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	models, err := relay.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	want := []ExposedModel{
		{
			ID:      "group/主力/claude-sonnet",
			OwnedBy: "group:主力",
			Kind:    types.ModelCoordinateKindGroup,
			Coordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: "group-main",
				ModelID: "claude-sonnet",
			},
			CreatedAt: groupModelCreatedAt,
		},
		{
			ID:      "group/主力/with/slash:tag",
			OwnedBy: "group:主力",
			Kind:    types.ModelCoordinateKindGroup,
			Coordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: "group-main",
				ModelID: "with/slash:tag",
			},
			CreatedAt: groupCreatedAt,
		},
		{
			ID:      "group/备用/claude-sonnet",
			OwnedBy: "group:备用",
			Kind:    types.ModelCoordinateKindGroup,
			Coordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: "group-backup",
				ModelID: "claude-sonnet",
			},
			CreatedAt: testNow,
		},
		{
			ID:      "provider/OpenRouter/anthropic/claude-3.7-sonnet:free",
			OwnedBy: "provider:OpenRouter",
			Kind:    types.ModelCoordinateKindProvider,
			Coordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   "provider-openrouter",
				ProviderName: "OpenRouter",
				ModelID:      "anthropic/claude-3.7-sonnet:free",
			},
			CreatedAt: registeredCreatedAt,
		},
		{
			ID:      "provider/Backup/claude-sonnet",
			OwnedBy: "provider:Backup",
			Kind:    types.ModelCoordinateKindProvider,
			Coordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   "provider-backup",
				ProviderName: "Backup",
				ModelID:      "claude-sonnet",
			},
			CreatedAt: testNow,
		},
		{
			ID:      "provider/Mirror/claude-sonnet",
			OwnedBy: "provider:Mirror",
			Kind:    types.ModelCoordinateKindProvider,
			Coordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   "provider-mirror",
				ProviderName: "Mirror",
				ModelID:      "claude-sonnet",
			},
			CreatedAt: testNow,
		},
	}
	if len(models) != len(want) {
		t.Fatalf("ListModels() returned %d models, want %d: %#v", len(models), len(want), models)
	}
	for index := range want {
		assertExposedModel(t, index, models[index], want[index])
	}
	for _, model := range models {
		for _, invalidFragment := range []string{"raw-unregistered-model", "missing-source", "ghost"} {
			if strings.Contains(model.ID, invalidFragment) {
				t.Fatalf("invalid model %q leaked into catalog", model.ID)
			}
		}
	}
}

func TestListModelsPropagatesProviderLoadFailure(t *testing.T) {
	providers := relayCatalogFixture()
	providers.loadErrors = map[string]error{"provider-backup": errors.New("provider storage is unavailable")}
	relay := newRelayForTest(t, providers)
	if _, err := relay.ListModels(context.Background()); err == nil {
		t.Fatal("ListModels() error = nil, want provider load error")
	}
}

func TestResolveModelMatchesExactExposedIDs(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	cases := []struct {
		name           string
		input          string
		wantID         string
		wantKind       string
		wantCoordinate types.ModelCoordinate
	}{
		{
			name:     "model group",
			input:    "group/主力/claude-sonnet",
			wantID:   "group/主力/claude-sonnet",
			wantKind: types.ModelCoordinateKindGroup,
			wantCoordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: "group-main",
				ModelID: "claude-sonnet",
			},
		},
		{
			name:     "provider model with embedded slash and colon",
			input:    "provider/OpenRouter/anthropic/claude-3.7-sonnet:free",
			wantID:   "provider/OpenRouter/anthropic/claude-3.7-sonnet:free",
			wantKind: types.ModelCoordinateKindProvider,
			wantCoordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   "provider-openrouter",
				ProviderName: "OpenRouter",
				ModelID:      "anthropic/claude-3.7-sonnet:free",
			},
		},
		{
			name:     "same model name under backup provider",
			input:    "provider/Backup/claude-sonnet",
			wantID:   "provider/Backup/claude-sonnet",
			wantKind: types.ModelCoordinateKindProvider,
			wantCoordinate: types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   "provider-backup",
				ProviderName: "Backup",
				ModelID:      "claude-sonnet",
			},
		},
		{
			name:     "surrounding whitespace is trimmed",
			input:    "  group/主力/claude-sonnet  ",
			wantID:   "group/主力/claude-sonnet",
			wantKind: types.ModelCoordinateKindGroup,
			wantCoordinate: types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: "group-main",
				ModelID: "claude-sonnet",
			},
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			model, err := relay.ResolveModel(context.Background(), scenario.input)
			if err != nil {
				t.Fatalf("ResolveModel(%q) error = %v", scenario.input, err)
			}
			if model.ID != scenario.wantID {
				t.Fatalf("ResolveModel(%q).ID = %q, want %q", scenario.input, model.ID, scenario.wantID)
			}
			if model.Kind != scenario.wantKind {
				t.Fatalf("ResolveModel(%q).Kind = %q, want %q", scenario.input, model.Kind, scenario.wantKind)
			}
			if model.Coordinate != scenario.wantCoordinate {
				t.Fatalf("ResolveModel(%q).Coordinate = %#v, want %#v", scenario.input, model.Coordinate, scenario.wantCoordinate)
			}
		})
	}
}

func TestResolveModelSameNameAcrossOwnersDoesNotConflict(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	groupModel, err := relay.ResolveModel(context.Background(), "group/主力/claude-sonnet")
	if err != nil {
		t.Fatalf("ResolveModel(group) error = %v", err)
	}
	backupModel, err := relay.ResolveModel(context.Background(), "provider/Backup/claude-sonnet")
	if err != nil {
		t.Fatalf("ResolveModel(backup) error = %v", err)
	}
	mirrorModel, err := relay.ResolveModel(context.Background(), "provider/Mirror/claude-sonnet")
	if err != nil {
		t.Fatalf("ResolveModel(mirror) error = %v", err)
	}
	if groupModel.Coordinate.GroupID != "group-main" || groupModel.Coordinate.ProviderID != "" {
		t.Fatalf("group coordinate = %#v", groupModel.Coordinate)
	}
	if backupModel.Coordinate.ProviderID != "provider-backup" || mirrorModel.Coordinate.ProviderID != "provider-mirror" {
		t.Fatalf("provider coordinates = %#v / %#v", backupModel.Coordinate, mirrorModel.Coordinate)
	}
	if groupModel.ID == backupModel.ID || backupModel.ID == mirrorModel.ID {
		t.Fatalf("exposed IDs must differ: %q / %q / %q", groupModel.ID, backupModel.ID, mirrorModel.ID)
	}
}

func TestResolveModelRejectsEmptyAndUnknownModels(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	for _, input := range []string{"", "   "} {
		_, err := relay.ResolveModel(context.Background(), input)
		relayErr := requireRelayError(t, err)
		if relayErr.HTTPStatus != http.StatusBadRequest {
			t.Fatalf("ResolveModel(%q) status = %d, want 400", input, relayErr.HTTPStatus)
		}
		if relayErr.ErrorType != "invalid_request_error" || relayErr.Code != "missing_model" {
			t.Fatalf("ResolveModel(%q) error = %#v", input, relayErr)
		}
	}
	for _, input := range []string{"claude-sonnet", "provider/OpenRouter", "group/主力/unknown"} {
		_, err := relay.ResolveModel(context.Background(), input)
		relayErr := requireRelayError(t, err)
		if relayErr.HTTPStatus != http.StatusNotFound {
			t.Fatalf("ResolveModel(%q) status = %d, want 404", input, relayErr.HTTPStatus)
		}
		if relayErr.ErrorType != "not_found_error" || relayErr.Code != "model_not_found" {
			t.Fatalf("ResolveModel(%q) error = %#v", input, relayErr)
		}
		if !strings.Contains(relayErr.Message, input) {
			t.Fatalf("ResolveModel(%q) message = %q, want it to contain the target", input, relayErr.Message)
		}
	}
}

func TestHandleListModelsOpenAIFormat(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	recorder := httptest.NewRecorder()
	relay.HandleListModels(recorder, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
	var body struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	decodeJSONResponse(t, recorder, &body)
	if body.Object != "list" {
		t.Fatalf("object = %q, want list", body.Object)
	}
	if len(body.Data) != 6 {
		t.Fatalf("data length = %d, want 6", len(body.Data))
	}
	first := body.Data[0]
	if first.ID != "group/主力/claude-sonnet" || first.Object != "model" || first.Created != groupModelCreatedAt.Unix() || first.OwnedBy != "group:主力" {
		t.Fatalf("first model = %#v", first)
	}
	providerModel := body.Data[3]
	if providerModel.ID != "provider/OpenRouter/anthropic/claude-3.7-sonnet:free" || providerModel.Created != registeredCreatedAt.Unix() || providerModel.OwnedBy != "provider:OpenRouter" {
		t.Fatalf("provider model = %#v", providerModel)
	}
}

func TestHandleListModelsAnthropicFormat(t *testing.T) {
	relay := newRelayForTest(t, relayCatalogFixture())
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("anthropic-version", "2023-06-01")
	recorder := httptest.NewRecorder()
	relay.HandleListModels(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Data []struct {
			ID          string `json:"id"`
			Type        string `json:"type"`
			DisplayName string `json:"display_name"`
			CreatedAt   string `json:"created_at"`
		} `json:"data"`
		HasMore bool    `json:"has_more"`
		FirstID *string `json:"first_id"`
		LastID  *string `json:"last_id"`
	}
	decodeJSONResponse(t, recorder, &body)
	if len(body.Data) != 6 {
		t.Fatalf("data length = %d, want 6", len(body.Data))
	}
	first := body.Data[0]
	if first.ID != "group/主力/claude-sonnet" || first.Type != "model" || first.DisplayName != "group/主力/claude-sonnet" {
		t.Fatalf("first model = %#v", first)
	}
	if first.CreatedAt != "2025-11-02T10:00:00Z" {
		t.Fatalf("first created_at = %q, want 2025-11-02T10:00:00Z", first.CreatedAt)
	}
	if body.HasMore {
		t.Fatal("has_more = true, want false")
	}
	lastID := body.Data[len(body.Data)-1].ID
	if body.FirstID == nil || *body.FirstID != first.ID {
		t.Fatalf("first_id = %v, want %q", body.FirstID, first.ID)
	}
	if body.LastID == nil || *body.LastID != lastID {
		t.Fatalf("last_id = %v, want %q", body.LastID, lastID)
	}
}

func TestHandleListModelsEmptyCatalog(t *testing.T) {
	relay := newRelayForTest(t, &fakeProviderSystem{})
	t.Run("openai", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		relay.HandleListModels(recorder, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", recorder.Code)
		}
		var body map[string]json.RawMessage
		decodeJSONResponse(t, recorder, &body)
		if string(body["data"]) != "[]" {
			t.Fatalf("data = %s, want []", body["data"])
		}
	})
	t.Run("anthropic", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("anthropic-version", "2023-06-01")
		recorder := httptest.NewRecorder()
		relay.HandleListModels(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", recorder.Code)
		}
		var body map[string]json.RawMessage
		decodeJSONResponse(t, recorder, &body)
		if string(body["data"]) != "[]" {
			t.Fatalf("data = %s, want []", body["data"])
		}
		if string(body["first_id"]) != "null" || string(body["last_id"]) != "null" {
			t.Fatalf("first_id/last_id = %s/%s, want null/null", body["first_id"], body["last_id"])
		}
		if string(body["has_more"]) != "false" {
			t.Fatalf("has_more = %s, want false", body["has_more"])
		}
	})
}

func TestHandleListModelsRendersProtocolSpecificErrors(t *testing.T) {
	relay := newRelayForTest(t, &fakeProviderSystem{groupsErr: errors.New("catalog storage unavailable")})
	t.Run("openai", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		relay.HandleListModels(recorder, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", recorder.Code)
		}
		var body struct {
			Error struct {
				Message string  `json:"message"`
				Type    string  `json:"type"`
				Code    *string `json:"code"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Error.Message != "catalog storage unavailable" || body.Error.Type != "api_error" {
			t.Fatalf("error body = %#v", body.Error)
		}
		if body.Error.Code == nil || *body.Error.Code != "internal_error" {
			t.Fatalf("error code = %v, want internal_error", body.Error.Code)
		}
	})
	t.Run("anthropic", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("anthropic-version", "2023-06-01")
		recorder := httptest.NewRecorder()
		relay.HandleListModels(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", recorder.Code)
		}
		var body struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Type != "error" || body.Error.Type != "api_error" || body.Error.Message != "catalog storage unavailable" {
			t.Fatalf("error body = %#v", body)
		}
	})
}

func TestClassifyRelayError(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantType   string
		wantCode   string
	}{
		{
			name:       "relay error passes through",
			err:        newRelayInvalidError("bad model", "", "missing_model"),
			wantStatus: http.StatusBadRequest,
			wantType:   "invalid_request_error",
			wantCode:   "missing_model",
		},
		{
			name:       "wrapped relay error is detected",
			err:        fmt.Errorf("relay call failed: %w", newRelayNotFoundError("model not found", "model_not_found")),
			wantStatus: http.StatusNotFound,
			wantType:   "not_found_error",
			wantCode:   "model_not_found",
		},
		{
			name:       "provider invalid request",
			err:        apperrors.New("model-provider-system", codeProviderInvalidRequest, "provider request is invalid"),
			wantStatus: http.StatusBadRequest,
			wantType:   "invalid_request_error",
			wantCode:   "",
		},
		{
			name:       "provider unsupported protocol",
			err:        apperrors.New("model-provider-system", codeProviderUnsupportedProtocol, "provider protocol is unsupported"),
			wantStatus: http.StatusBadRequest,
			wantType:   "invalid_request_error",
			wantCode:   "",
		},
		{
			name:       "provider not found",
			err:        apperrors.New("model-provider-system", codeProviderNotFound, "provider is gone"),
			wantStatus: http.StatusNotFound,
			wantType:   "not_found_error",
			wantCode:   "model_not_found",
		},
		{
			name:       "provider model not found",
			err:        apperrors.New("model-provider-system", codeProviderModelNotFound, "model is gone"),
			wantStatus: http.StatusNotFound,
			wantType:   "not_found_error",
			wantCode:   "model_not_found",
		},
		{
			name:       "upstream rate limit",
			err:        upstreamServiceFailure(429),
			wantStatus: http.StatusTooManyRequests,
			wantType:   "rate_limit_error",
			wantCode:   "",
		},
		{
			name:       "upstream bad request",
			err:        upstreamServiceFailure(400),
			wantStatus: http.StatusBadRequest,
			wantType:   "invalid_request_error",
			wantCode:   "",
		},
		{
			name:       "upstream server error",
			err:        upstreamServiceFailure(500),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name:       "upstream auth error is hidden behind bad gateway",
			err:        upstreamServiceFailure(401),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name:       "service failure without status",
			err:        apperrors.New("model-provider-system", apperrors.CodeProviderServiceFailed, "upstream exploded"),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name: "model group exhausted with failing member status",
			err: apperrors.WrapWithCauses(
				"model-provider-system",
				apperrors.CodeProviderModelGroupExhausted,
				"model group exhausted",
				[]error{upstreamServiceFailure(503)},
			),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name:       "network failure",
			err:        apperrors.New("model-provider-system", codeProviderNetworkFailed, "network is down"),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name:       "parse failure",
			err:        apperrors.New("model-provider-system", codeProviderParseFailed, "response is malformed"),
			wantStatus: http.StatusBadGateway,
			wantType:   "api_error",
			wantCode:   "upstream_error",
		},
		{
			name:       "unclassified error",
			err:        errors.New("plain failure"),
			wantStatus: http.StatusInternalServerError,
			wantType:   "api_error",
			wantCode:   "internal_error",
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			relayErr := classifyRelayError(scenario.err)
			if relayErr.HTTPStatus != scenario.wantStatus {
				t.Fatalf("HTTPStatus = %d, want %d", relayErr.HTTPStatus, scenario.wantStatus)
			}
			if relayErr.ErrorType != scenario.wantType {
				t.Fatalf("ErrorType = %q, want %q", relayErr.ErrorType, scenario.wantType)
			}
			if relayErr.Code != scenario.wantCode {
				t.Fatalf("Code = %q, want %q", relayErr.Code, scenario.wantCode)
			}
			if strings.TrimSpace(relayErr.Message) == "" {
				t.Fatal("Message is empty, want a readable message")
			}
		})
	}
}

func TestWriteAuthErrors(t *testing.T) {
	const message = "eucli-box relay key mismatch"
	t.Run("openai", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		WriteOpenAIAuthError(recorder, message)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", recorder.Code)
		}
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		var body struct {
			Error struct {
				Message string  `json:"message"`
				Type    string  `json:"type"`
				Code    *string `json:"code"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Error.Message != message || body.Error.Type != "authentication_error" {
			t.Fatalf("error body = %#v", body.Error)
		}
		if body.Error.Code == nil || *body.Error.Code != "invalid_api_key" {
			t.Fatalf("error code = %v, want invalid_api_key", body.Error.Code)
		}
	})
	t.Run("anthropic", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		WriteAnthropicAuthError(recorder, message)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", recorder.Code)
		}
		if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		var body struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Type != "error" || body.Error.Type != "authentication_error" || body.Error.Message != message {
			t.Fatalf("error body = %#v", body)
		}
	})
}

func TestWriteOpenAIErrorEncodesNullCodeWhenEmpty(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeOpenAIError(recorder, newRelayInvalidError("bad model", "", ""))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	var body map[string]json.RawMessage
	decodeJSONResponse(t, recorder, &body)
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body["error"], &payload); err != nil {
		t.Fatalf("decode error payload: %v", err)
	}
	if string(payload["code"]) != "null" {
		t.Fatalf("code = %s, want null", payload["code"])
	}
	if string(payload["type"]) != `"invalid_request_error"` {
		t.Fatalf("type = %s, want invalid_request_error", payload["type"])
	}
}

func TestPlaceholderHandlersReturnNotImplemented(t *testing.T) {
	relay := newRelayForTest(t, &fakeProviderSystem{})
	t.Run("openai", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		relay.HandleOpenAIChatCompletions(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
		if recorder.Code != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501", recorder.Code)
		}
		var body struct {
			Error struct {
				Type string  `json:"type"`
				Code *string `json:"code"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Error.Type != "api_error" || body.Error.Code == nil || *body.Error.Code != "not_implemented" {
			t.Fatalf("error body = %#v", body.Error)
		}
	})
	t.Run("anthropic", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		relay.HandleAnthropicMessages(recorder, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
		if recorder.Code != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501", recorder.Code)
		}
		var body struct {
			Type  string `json:"type"`
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		decodeJSONResponse(t, recorder, &body)
		if body.Type != "error" || body.Error.Type != "api_error" {
			t.Fatalf("error body = %#v", body)
		}
	})
}

func upstreamServiceFailure(status int) error {
	return apperrors.WrapWithDetails(
		"model-provider-system",
		apperrors.CodeProviderServiceFailed,
		"upstream rejected the request",
		nil,
		map[string]any{"statusCode": status},
	)
}

func requireRelayError(t *testing.T, err error) *relayError {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want relay error")
	}
	var relayErr *relayError
	if !errors.As(err, &relayErr) {
		t.Fatalf("error = %v (%T), want *relayError", err, err)
	}
	return relayErr
}

func decodeJSONResponse(t *testing.T, recorder *httptest.ResponseRecorder, value any) {
	t.Helper()
	if err := json.Unmarshal(recorder.Body.Bytes(), value); err != nil {
		t.Fatalf("decode response body %q: %v", recorder.Body.String(), err)
	}
}

func assertExposedModel(t *testing.T, index int, got ExposedModel, want ExposedModel) {
	t.Helper()
	if got.ID != want.ID {
		t.Fatalf("models[%d].ID = %q, want %q", index, got.ID, want.ID)
	}
	if got.OwnedBy != want.OwnedBy {
		t.Fatalf("models[%d].OwnedBy = %q, want %q", index, got.OwnedBy, want.OwnedBy)
	}
	if got.Kind != want.Kind {
		t.Fatalf("models[%d].Kind = %q, want %q", index, got.Kind, want.Kind)
	}
	if got.Coordinate != want.Coordinate {
		t.Fatalf("models[%d].Coordinate = %#v, want %#v", index, got.Coordinate, want.Coordinate)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Fatalf("models[%d].CreatedAt = %s, want %s", index, got.CreatedAt, want.CreatedAt)
	}
}
