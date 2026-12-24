package gateway

import (
	"net/http"

	"eucli-box/pkg/types"
)

func (s *system) registerProviderPluginRoutes() {
	if s.providerPlugins == nil {
		return
	}
	s.mux.HandleFunc("GET /api/provider-plugins", s.authWrap(s.handleListProviderPlugins))
	s.mux.HandleFunc("GET /api/provider-plugins/{pluginID}", s.authWrap(s.handleLoadProviderPlugin))
	s.mux.HandleFunc("PUT /api/provider-plugins/order", s.authWrap(s.handleReorderProviderPlugins))
	s.mux.HandleFunc("PUT /api/provider-plugins/{pluginID}/enable", s.authWrap(s.handleEnableProviderPlugin))
	s.mux.HandleFunc("PUT /api/provider-plugins/{pluginID}/disable", s.authWrap(s.handleDisableProviderPlugin))
	s.mux.HandleFunc("GET /api/provider-plugins/{pluginID}/install-state", s.authWrap(s.handleProviderPluginInstallState))
	s.mux.HandleFunc("POST /api/provider-plugins/import", s.authWrap(s.handleImportProviderPlugin))
	s.mux.HandleFunc("POST /api/provider-plugins/{pluginID}/install", s.authWrap(s.handleInstallProviderPlugin))
	s.mux.HandleFunc("POST /api/provider-plugins/{pluginID}/update", s.authWrap(s.handleUpdateProviderPlugin))
	s.mux.HandleFunc("POST /api/provider-plugins/{pluginID}/cancel", s.authWrap(s.handleCancelProviderPlugin))

	s.mux.HandleFunc("POST /api/providers/{providerID}/plugin-auth/start", s.authWrap(s.handleStartProviderPluginAuth))
	s.mux.HandleFunc("POST /api/providers/{providerID}/plugin-auth/poll", s.authWrap(s.handlePollProviderPluginAuth))
	s.mux.HandleFunc("GET /api/providers/{providerID}/plugin-auth/status", s.authWrap(s.handleProviderPluginAuthStatus))
	s.mux.HandleFunc("POST /api/providers/{providerID}/plugin-auth/logout", s.authWrap(s.handleLogoutProviderPluginAuth))
}

func (s *system) handleListProviderPlugins(w http.ResponseWriter, r *http.Request) {
	plugins, err := s.providerPlugins.ListPlugins(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, plugins)
}

func (s *system) handleLoadProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	plugin, err := s.providerPlugins.LoadPlugin(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, plugin)
}

func (s *system) handleReorderProviderPlugins(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	decoded, err := decodeJSON[struct {
		IDs []string `json:"ids"`
	}](r)
	if err != nil {
		writeError(w, err)
		return
	}
	body = decoded
	if err := s.providerPlugins.ReorderPlugins(r.Context(), body.IDs); err != nil {
		writeError(w, err)
		return
	}
	plugins, err := s.providerPlugins.ListPlugins(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, plugins)
}

func (s *system) handleEnableProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	plugin, err := s.providerPlugins.EnablePlugin(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, plugin)
}

func (s *system) handleDisableProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	plugin, err := s.providerPlugins.DisablePlugin(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, plugin)
}

func (s *system) handleProviderPluginInstallState(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	state, err := s.providerPlugins.PluginInstallState(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleImportProviderPlugin(w http.ResponseWriter, r *http.Request) {
	archivePath, cleanup, err := receiveImportArchive(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	defer cleanup()
	state, err := s.providerPlugins.ImportPluginPackage(r.Context(), archivePath)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleInstallProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.providerPlugins.InstallPlugin(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleUpdateProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.providerPlugins.UpdatePlugin(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleCancelProviderPlugin(w http.ResponseWriter, r *http.Request) {
	pluginID, err := pathValue(r, "pluginID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.providerPlugins.CancelPluginOperation(r.Context(), pluginID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) loadPluginProviderInstance(r *http.Request) (types.Provider, error) {
	providerID, err := pathValue(r, "providerID")
	if err != nil {
		return types.Provider{}, err
	}
	provider, err := s.providers.LoadProvider(r.Context(), providerID)
	if err != nil {
		return types.Provider{}, err
	}
	if provider.ConnectionMode != types.ProviderConnectionModePlugin || provider.PluginID == "" {
		return types.Provider{}, gatewayInvalid("该供应商不是供应商插件模式", nil)
	}
	return provider, nil
}

func (s *system) handleStartProviderPluginAuth(w http.ResponseWriter, r *http.Request) {
	provider, err := s.loadPluginProviderInstance(r)
	if err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[types.ProviderPluginAuthStartRequest](r)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := s.providerPlugins.StartAuth(r.Context(), provider.PluginID, provider.ID, provider.PluginConfig, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, result)
}

func (s *system) handlePollProviderPluginAuth(w http.ResponseWriter, r *http.Request) {
	provider, err := s.loadPluginProviderInstance(r)
	if err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[types.ProviderPluginAuthPollRequest](r)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := s.providerPlugins.PollAuth(r.Context(), provider.PluginID, provider.ID, provider.PluginConfig, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, result)
}

func (s *system) handleProviderPluginAuthStatus(w http.ResponseWriter, r *http.Request) {
	provider, err := s.loadPluginProviderInstance(r)
	if err != nil {
		writeError(w, err)
		return
	}
	status, err := s.providerPlugins.AuthStatus(r.Context(), provider.PluginID, provider.ID, provider.PluginConfig)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, status)
}

func (s *system) handleLogoutProviderPluginAuth(w http.ResponseWriter, r *http.Request) {
	provider, err := s.loadPluginProviderInstance(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	if err := s.providerPlugins.LogoutAuth(r.Context(), provider.PluginID, provider.ID, provider.PluginConfig); err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]any{"authenticated": false})
}
