package gateway

import (
	"net/http"

	"eucli-box/pkg/types"
)

func (s *system) handleListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.roles.ListRoles(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, roles)
}

func (s *system) handleSaveRole(w http.ResponseWriter, r *http.Request) {
	role, err := decodeJSON[types.Role](r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := validateRole(role); err != nil {
		writeError(w, err)
		return
	}
	if err := s.roles.SaveRole(r.Context(), role); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleLoadRole(w http.ResponseWriter, r *http.Request) {
	roleID, err := pathValue(r, "roleID")
	if err != nil {
		writeError(w, err)
		return
	}
	role, err := s.roles.LoadRole(r.Context(), roleID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, role)
}

func (s *system) handleDeleteRole(w http.ResponseWriter, r *http.Request) {
	roleID, err := pathValue(r, "roleID")
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.roles.DeleteRole(r.Context(), roleID); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleSaveRoleAvatar(w http.ResponseWriter, r *http.Request) {
	roleID, err := pathValue(r, "roleID")
	if err != nil {
		writeError(w, err)
		return
	}
	payload, err := decodeJSON[struct {
		DataURL string `json:"dataUrl"`
	}](r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.roles.SaveRoleAvatar(r.Context(), roleID, payload.DataURL); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleLoadRoleAvatar(w http.ResponseWriter, r *http.Request) {
	roleID, err := pathValue(r, "roleID")
	if err != nil {
		writeError(w, err)
		return
	}
	dataURL, err := s.roles.LoadRoleAvatar(r.Context(), roleID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, dataURL)
}

func (s *system) handleDeleteRoleAvatar(w http.ResponseWriter, r *http.Request) {
	roleID, err := pathValue(r, "roleID")
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.roles.DeleteRoleAvatar(r.Context(), roleID); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleListProviders(w http.ResponseWriter, r *http.Request) {
	providers, err := s.providers.ListProviders(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, providers)
}

func (s *system) handleSaveProvider(w http.ResponseWriter, r *http.Request) {
	provider, err := decodeJSON[types.Provider](r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := validateProvider(provider); err != nil {
		writeError(w, err)
		return
	}
	if err := s.providers.SaveProvider(r.Context(), provider); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleLoadProvider(w http.ResponseWriter, r *http.Request) {
	providerID, err := pathValue(r, "providerID")
	if err != nil {
		writeError(w, err)
		return
	}
	provider, err := s.providers.LoadProvider(r.Context(), providerID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, provider)
}

func (s *system) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	providerID, err := pathValue(r, "providerID")
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.providers.DeleteProvider(r.Context(), providerID); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleLoadModelRequestConfig(w http.ResponseWriter, r *http.Request) {
	config, err := s.providers.LoadModelRequestConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, config)
}

func (s *system) handleSaveModelRequestConfig(w http.ResponseWriter, r *http.Request) {
	config, err := decodeJSON[types.ModelRequestConfig](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.providers.SaveModelRequestConfig(r.Context(), config)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

func (s *system) handleLoadConversationImageConfig(w http.ResponseWriter, r *http.Request) {
	config, err := s.runtime.LoadConversationImageConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, config)
}

func (s *system) handleSaveConversationImageConfig(w http.ResponseWriter, r *http.Request) {
	config, err := decodeJSON[types.ConversationImageConfig](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.runtime.SaveConversationImageConfig(r.Context(), config)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

func (s *system) handleLoadToolAutoAsyncConfig(w http.ResponseWriter, r *http.Request) {
	config, err := s.runtime.LoadToolAutoAsyncConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, config)
}

func (s *system) handleSaveToolAutoAsyncConfig(w http.ResponseWriter, r *http.Request) {
	config, err := decodeJSON[types.ToolAutoAsyncConfig](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.runtime.SaveToolAutoAsyncConfig(r.Context(), config)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

func (s *system) handleLoadToolParallelLimitConfig(w http.ResponseWriter, r *http.Request) {
	config, err := s.runtime.LoadToolParallelLimitConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, config)
}

func (s *system) handleSaveToolParallelLimitConfig(w http.ResponseWriter, r *http.Request) {
	config, err := decodeJSON[types.ToolParallelLimitConfig](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.runtime.SaveToolParallelLimitConfig(r.Context(), config)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

func (s *system) handleLoadToolWorkDirectory(w http.ResponseWriter, r *http.Request) {
	config, err := s.tools.LoadToolWorkDirectoryConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, config)
}

func (s *system) handleSaveToolWorkDirectory(w http.ResponseWriter, r *http.Request) {
	config, err := decodeJSON[types.ToolWorkDirectoryConfig](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.tools.SaveToolWorkDirectoryConfig(r.Context(), config)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

func (s *system) handleLoadModelGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.providers.LoadModelGroups(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, groups)
}

func (s *system) handleSaveModelGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := decodeJSON[[]types.ModelGroup](r)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.providers.SaveModelGroups(r.Context(), groups)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, saved)
}

// handleListCapabilities 返回服务端对外声明的能力清单：
// 客户端据此渲染协议下拉与思考档位下拉，词汇表只有模型供应商系统那一份事实。
func (s *system) handleListCapabilities(w http.ResponseWriter, r *http.Request) {
	capabilities := s.providers.Capabilities()
	if len(capabilities.PermissionModes) == 0 {
		capabilities.PermissionModes = types.SessionPermissionModeOptions()
	}
	writeData(w, http.StatusOK, capabilities)
}

// handleListModelGroupStrategies 返回模型组可选的策略清单：
// 客户端据此渲染下拉项，策略文案只有供应商系统那一份事实，网关不再另抄一套。
func (s *system) handleListModelGroupStrategies(w http.ResponseWriter, r *http.Request) {
	writeData(w, http.StatusOK, s.providers.RotationStrategies())
}

func (s *system) handleRefreshProviderModels(w http.ResponseWriter, r *http.Request) {
	providerID, err := pathValue(r, "providerID")
	if err != nil {
		writeError(w, err)
		return
	}
	models, err := s.providers.RefreshModels(r.Context(), providerID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, models)
}

func (s *system) handleListTools(w http.ResponseWriter, r *http.Request) {
	tools, err := s.tools.ListTools(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, tools)
}

func (s *system) handleSaveTool(w http.ResponseWriter, r *http.Request) {
	tool, err := decodeJSON[types.ToolDefinition](r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := validateTool(tool); err != nil {
		writeError(w, err)
		return
	}
	if err := s.tools.SaveTool(r.Context(), tool); err != nil {
		writeError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *system) handleLoadTool(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	tool, err := s.tools.LoadTool(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	// 配置区文件是设置页的读取视图：详情接口按需附带，失败即如实报错。
	configFiles, err := s.tools.LoadToolConfigFiles(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	tool.ConfigFiles = configFiles
	writeData(w, http.StatusOK, tool)
}

func (s *system) handleSaveToolUserSettings(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	request, err := decodeJSON[types.ToolUserSettings](r)
	if err != nil {
		writeError(w, err)
		return
	}
	if request.UserConfig == nil {
		writeError(w, gatewayInvalid("userConfig must be an object", nil))
		return
	}
	tool, err := s.tools.SaveToolUserSettings(r.Context(), toolID, request)
	if err != nil {
		writeError(w, err)
		return
	}
	// 保存响应回执最新配置区文件，让设置页与落盘事实一次对齐。
	configFiles, err := s.tools.LoadToolConfigFiles(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	tool.ConfigFiles = configFiles
	writeData(w, http.StatusOK, tool)
}

func (s *system) handleToolInstallState(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	state, err := s.tools.ToolInstallState(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleInstallTool(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.tools.InstallTool(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleUpdateTool(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.tools.UpdateTool(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

// handleCancelTool 取消正在进行的工具安装/更新；进入切换阶段后拒绝。
func (s *system) handleCancelTool(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.tools.CancelToolOperation(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, state)
}

func (s *system) handleStopTool(w http.ResponseWriter, r *http.Request) {
	toolID, err := pathValue(r, "toolID")
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := decodeJSON[emptyRequestBody](r); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.tools.StopToolExecution(r.Context(), toolID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeData(w, http.StatusOK, result)
}
