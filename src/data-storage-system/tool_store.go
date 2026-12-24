package datastorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

func (s *system) SaveTool(ctx context.Context, tool types.ToolDefinition) error {
	if s.paths.managedToolPrograms() {
		return storageInvalid("tool program is managed by install system", nil)
	}
	if _, err := cleanID(tool.ID); err != nil {
		return err
	}
	tool.BodyDirectory = "."
	tool.DataDirectory = ""
	tool.UserConfig = nil
	tool.CapabilityGrants = nil
	tool.PromptDescriptionOverride = ""
	tool.Compatibility = types.CompatibilityStatus{}
	tool.Status = ""
	tool.StatusMessage = ""
	// 配置区文件是运行时读取视图，不得随工具定义落盘。
	tool.ConfigFiles = nil
	// 能力列表的宿主派生视图字段不得随定义落盘。
	tool.Capabilities = types.StripToolCapabilityViewFields(tool.Capabilities)
	target, err := s.paths.toolBodyDefinitionFile(tool.ID)
	if err != nil {
		return err
	}
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	if err := writeJSON(ctx, target, tool); err != nil {
		return err
	}
	return s.rebuildToolIndexLocked(ctx)
}

func (s *system) LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	toolID, err := cleanID(toolID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	tool, err := s.loadToolDefinition(ctx, toolID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	if !s.paths.managedToolPrograms() {
		bodyDirectory, err := s.resolveToolBodyDirectory(tool.ID, tool.BodyDirectory)
		if err != nil {
			return types.ToolDefinition{}, err
		}
		tool.BodyDirectory = bodyDirectory
	}
	dataDirectory, err := s.paths.toolDataDir(tool.ID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	settings, err := s.loadToolUserSettings(ctx, tool.ID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	tool.DataDirectory = dataDirectory
	tool.UserConfig = copyToolMap(settings.UserConfig)
	tool.PromptDescriptionOverride = settings.PromptDescriptionOverride
	tool.CapabilityGrants = types.ResolveToolCapabilityGrants(tool.Capabilities, settings.CapabilityGrants)
	if settings.UpdatedAt.After(tool.UpdatedAt) {
		tool.UpdatedAt = settings.UpdatedAt
	}
	return tool, nil
}

func (s *system) ListTools(ctx context.Context) ([]types.ToolSummary, error) {
	if s.paths.managedToolPrograms() {
		return s.listManagedTools(ctx)
	}
	return s.listDevTools(ctx)
}

// listDevTools 是普通开发启动的工具列表：扫描 tool-bodies 一级子目录。
func (s *system) listDevTools(ctx context.Context) ([]types.ToolSummary, error) {
	entries, err := os.ReadDir(s.paths.toolProgramsRoot())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, storageReadFailed("failed to scan tool body directory", err)
	}
	summaries := make([]types.ToolSummary, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, storageReadFailed("scan cancelled", err)
		}
		if !entry.IsDir() {
			continue
		}
		toolID := entry.Name()
		tool, err := s.loadToolDefinition(ctx, toolID)
		if err != nil {
			summaries = append(summaries, unavailableToolSummary(toolID, err))
			continue
		}
		summary, err := s.toolSummaryFromDefinition(ctx, tool)
		if err != nil {
			summaries = append(summaries, unavailableToolSummary(toolID, err))
			continue
		}
		summaries = append(summaries, summary)
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].ID < summaries[j].ID })
	return s.orderToolSummaries(ctx, summaries)
}

// listManagedTools 是受托模式的工具列表：只列出有有效当前版本记录的已安装工具。
// 目录存在但没有当前版本记录视为未安装，不进入列表；记录存在但不可读视为损坏。
func (s *system) listManagedTools(ctx context.Context) ([]types.ToolSummary, error) {
	entries, err := os.ReadDir(s.paths.toolProgramsRoot())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, storageReadFailed("failed to scan tool program directory", err)
	}
	summaries := make([]types.ToolSummary, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, storageReadFailed("scan cancelled", err)
		}
		if !entry.IsDir() {
			continue
		}
		toolID := entry.Name()
		tool, loadErr := s.loadToolDefinition(ctx, toolID)
		if loadErr != nil {
			if errors.Is(loadErr, os.ErrNotExist) {
				continue
			}
			summaries = append(summaries, unavailableToolSummary(toolID, loadErr))
			continue
		}
		summary, summaryErr := s.toolSummaryFromDefinition(ctx, tool)
		if summaryErr != nil {
			summaries = append(summaries, unavailableToolSummary(toolID, summaryErr))
			continue
		}
		summaries = append(summaries, summary)
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].ID < summaries[j].ID })
	return s.orderToolSummaries(ctx, summaries)
}

// orderToolSummaries 按集合顺序文件重排工具摘要；未登记的新工具按 ID 追加。
func (s *system) orderToolSummaries(ctx context.Context, summaries []types.ToolSummary) ([]types.ToolSummary, error) {
	byID := make(map[string]types.ToolSummary, len(summaries))
	ids := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
		ids = append(ids, summary.ID)
	}
	ordered, err := orderedIDsForExisting(ctx, s.paths.toolOrderFile(), ids)
	if err != nil {
		return nil, err
	}
	result := make([]types.ToolSummary, 0, len(ordered))
	for _, id := range ordered {
		if summary, ok := byID[id]; ok {
			result = append(result, summary)
		}
	}
	return result, nil
}

func (s *system) ReorderTools(ctx context.Context, toolIDs []string) error {
	s.entityMu.Lock()
	defer s.entityMu.Unlock()

	summaries, err := s.ListTools(ctx)
	if err != nil {
		return err
	}
	existing := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		existing = append(existing, summary.ID)
	}
	if err := reorderExistingIDs(ctx, s.paths.toolOrderFile(), toolIDs, existing); err != nil {
		return err
	}
	return s.rebuildToolIndexLocked(ctx)
}

// toolSummaryFromDefinition 从已加载的定义和用户设置构造摘要；设置不可读时返回真实原因。
func (s *system) toolSummaryFromDefinition(ctx context.Context, tool types.ToolDefinition) (types.ToolSummary, error) {
	settings, err := s.loadToolUserSettings(ctx, tool.ID)
	if err != nil {
		return types.ToolSummary{}, err
	}
	updatedAt := tool.UpdatedAt
	if settings.UpdatedAt.After(updatedAt) {
		updatedAt = settings.UpdatedAt
	}
	return types.ToolSummary{ID: tool.ID, Name: tool.Name, Description: tool.Description, Version: tool.Version, EucliBoxCompatibility: tool.EucliBoxCompatibility, Type: tool.Type, UpdatedAt: updatedAt}, nil
}

func (s *system) SaveToolUserSettings(ctx context.Context, toolID string, settings types.ToolUserSettings) (types.ToolDefinition, error) {
	id, err := cleanID(toolID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	if _, err := s.loadToolDefinition(ctx, id); err != nil {
		return types.ToolDefinition{}, err
	}
	// 配置区文件写入意图先应用：文件内容落 config/ 文件区，不写进 settings.json。
	if err := s.applyToolConfigFileWrites(ctx, id, settings.ConfigFiles); err != nil {
		return types.ToolDefinition{}, err
	}
	record := toolUserSettingsRecord{
		UserConfig:                copyToolMap(settings.UserConfig),
		PromptDescriptionOverride: strings.TrimSpace(settings.PromptDescriptionOverride),
		DisabledCapabilities:      types.ExtractDisabledToolCapabilities(settings.CapabilityGrants),
		UpdatedAt:                 time.Now().UTC(),
	}
	target, err := s.paths.toolUserSettingsFile(id)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	s.entityMu.Lock()
	if err := writeJSON(ctx, target, record); err != nil {
		s.entityMu.Unlock()
		return types.ToolDefinition{}, err
	}
	if err := s.rebuildToolIndexLocked(ctx); err != nil {
		s.entityMu.Unlock()
		return types.ToolDefinition{}, err
	}
	s.entityMu.Unlock()
	return s.LoadTool(ctx, id)
}

func (s *system) DeleteTool(ctx context.Context, toolID string) error {
	id, err := cleanID(toolID)
	if err != nil {
		return err
	}
	bodyDir, err := s.paths.toolBodyDir(id)
	if err != nil {
		return err
	}
	dataDir, err := s.paths.toolDataDir(id)
	if err != nil {
		return err
	}
	s.entityMu.Lock()
	defer s.entityMu.Unlock()
	if err := s.moveToRecycle(ctx, types.StorageItemTool, id, bodyDir); err != nil {
		return err
	}
	if dataInfo, err := os.Stat(dataDir); err == nil && dataInfo.IsDir() {
		if err := os.RemoveAll(dataDir); err != nil {
			return storageWriteFailed("failed to remove tool user data", err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return storageReadFailed("failed to inspect tool user data", err)
	}
	return s.rebuildToolIndexLocked(ctx)
}

func (s *system) loadToolDefinition(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	if s.paths.managedToolPrograms() {
		return s.loadManagedToolDefinition(ctx, toolID)
	}
	return s.loadDevToolDefinition(ctx, toolID)
}

func (s *system) loadDevToolDefinition(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	target, err := s.paths.toolBodyDefinitionFile(toolID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	tool, err := readJSON[types.ToolDefinition](ctx, target)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	if strings.TrimSpace(tool.ID) != toolID {
		return types.ToolDefinition{}, storageInvalid("tool id does not match body directory", nil)
	}
	return tool, nil
}

// loadManagedToolDefinition 从当前版本记录解析出版本目录，再读取定义并注入运行期程序路径。
func (s *system) loadManagedToolDefinition(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	programRoot, err := s.paths.toolProgramRoot(toolID)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	store, err := release.NewProgramStore(programRoot, types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: toolID})
	if err != nil {
		return types.ToolDefinition{}, storageInvalid("tool program store is invalid", err)
	}
	current, err := store.Current()
	if err != nil {
		return types.ToolDefinition{}, err
	}
	target := filepath.Join(current.ProgramDirectory, "definition.json")
	tool, err := readJSON[types.ToolDefinition](ctx, target)
	if err != nil {
		return types.ToolDefinition{}, err
	}
	if strings.TrimSpace(tool.ID) != toolID {
		return types.ToolDefinition{}, storageInvalid("tool id does not match body directory", nil)
	}
	// 运行期版本以当前激活记录为唯一事实源：包内定义只提供内容，
	// 不参与展示、更新检查与安装动作的版本对比。
	tool.Version = current.Version
	tool.BodyDirectory = current.ProgramDirectory
	return tool, nil
}

// toolUserSettingsRecord 是 v1.1.0 落盘格式（tool-data/<id>/settings.json）：
// 仅记录用户显式关闭的能力清单，未列出的已声明能力一律默认开启；不掺杂旧版正向授权字段。
type toolUserSettingsRecord struct {
	UserConfig                map[string]any `json:"userConfig"`
	PromptDescriptionOverride string         `json:"promptDescriptionOverride,omitempty"`
	DisabledCapabilities      []string       `json:"disabledCapabilities,omitempty"`
	UpdatedAt                 time.Time      `json:"updatedAt,omitempty"`
}

func (s *system) loadToolUserSettings(ctx context.Context, toolID string) (types.ToolUserSettings, error) {
	target, err := s.paths.toolUserSettingsFile(toolID)
	if err != nil {
		return types.ToolUserSettings{}, err
	}
	record, err := readJSON[toolUserSettingsRecord](ctx, target)
	if errors.Is(err, os.ErrNotExist) {
		return types.ToolUserSettings{UserConfig: map[string]any{}}, nil
	}
	if err != nil {
		return types.ToolUserSettings{}, err
	}
	return types.ToolUserSettings{
		UserConfig:                copyToolMap(record.UserConfig),
		PromptDescriptionOverride: strings.TrimSpace(record.PromptDescriptionOverride),
		CapabilityGrants:          types.ToolCapabilityGrantsFromDisabled(record.DisabledCapabilities),
		UpdatedAt:                 record.UpdatedAt,
	}, nil
}

func (s *system) resolveToolBodyDirectory(toolID string, directory string) (string, error) {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return "", storageInvalid("tool body directory is required", nil)
	}
	if filepath.IsAbs(directory) || filepath.VolumeName(directory) != "" {
		return "", storageInvalid("tool body directory must be relative", nil)
	}
	bodyDir, err := s.paths.toolBodyDir(toolID)
	if err != nil {
		return "", err
	}
	resolved := filepath.Clean(filepath.Join(bodyDir, directory))
	if !isWithin(bodyDir, resolved) {
		return "", storageInvalid("relative tool body directory escapes tool body", nil)
	}
	return resolved, nil
}

func unavailableToolSummary(toolID string, cause error) types.ToolSummary {
	return types.ToolSummary{ID: toolID, Name: toolID, Description: "工具本体资料不可用", Status: types.ToolAvailabilityUnavailable, StatusMessage: cause.Error()}
}

func copyToolMap(source map[string]any) map[string]any {
	if len(source) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}
