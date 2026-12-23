package acpsystem

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"eucli-box/pkg/types"
)

type modelChoice struct {
	value      string
	name       string
	coordinate *types.ModelCoordinate
}

// matchWorkspaceByCWD 按最长目录前缀从已注册工作区中匹配目标工作目录。
func matchWorkspaceByCWD(ctx context.Context, workspaces WorkspaceSystem, cwd string) (*types.Workspace, error) {
	cleanedCWD := cleanComparablePath(cwd)
	if cleanedCWD == "" {
		return nil, nil
	}
	summaries, err := workspaces.ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}

	var best *types.Workspace
	bestLen := -1
	for _, summary := range summaries {
		ws, err := workspaces.LoadWorkspace(ctx, summary.ID)
		if err != nil {
			continue
		}
		matchLen := longestWorkspaceDirMatch(ws.Directories, cleanedCWD)
		if matchLen > bestLen {
			wsCopy := ws
			best = &wsCopy
			bestLen = matchLen
		}
	}
	return best, nil
}

func longestWorkspaceDirMatch(dirs []types.WorkspaceDirectory, target string) int {
	best := -1
	for _, dir := range dirs {
		root := cleanComparablePath(dir.Path)
		if root == "" {
			continue
		}
		if !pathWithinRoot(root, target) {
			continue
		}
		if len(root) > best {
			best = len(root)
		}
	}
	return best
}

func cleanComparablePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = filepath.Clean(resolved)
	}
	return cleaned
}

func pathWithinRoot(root string, target string) bool {
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		target = strings.ToLower(target)
	}
	if root == target {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveDefaultRoleID 优先取命中工作区下首个有效登记角色，否则取全局首个角色。
func resolveDefaultRoleID(ctx context.Context, roles RoleSystem, ws *types.Workspace) (string, []types.RoleSummary, error) {
	list, err := roles.ListRoles(ctx)
	if err != nil {
		return "", nil, err
	}
	if len(list) == 0 {
		return "", nil, &RPCError{Code: ErrCodeResourceNotFound, Message: "no roles are configured in eucli-box"}
	}
	valid := make(map[string]struct{}, len(list))
	for _, item := range list {
		valid[item.ID] = struct{}{}
	}
	if ws != nil {
		for _, roleID := range ws.RegisteredRoleIDs {
			if _, ok := valid[roleID]; ok {
				return roleID, list, nil
			}
		}
	}
	return list[0].ID, list, nil
}

func listModelChoices(ctx context.Context, providers ProviderSystem) ([]modelChoice, error) {
	choices := []modelChoice{{
		value:      ModelValueDefault,
		name:       "Role Default",
		coordinate: nil,
	}}

	groups, err := providers.LoadModelGroups(ctx)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		for _, model := range group.Models {
			coord := types.ModelCoordinate{
				Kind:    types.ModelCoordinateKindGroup,
				GroupID: group.ID,
				ModelID: model.ID,
			}
			label := model.ID
			if strings.TrimSpace(group.Name) != "" {
				label = group.Name + " / " + model.ID
			}
			choices = append(choices, modelChoice{
				value:      "group/" + group.ID + "/" + model.ID,
				name:       label,
				coordinate: &coord,
			})
		}
	}

	summaries, err := providers.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, summary := range summaries {
		provider, err := providers.LoadProvider(ctx, summary.ID)
		if err != nil {
			continue
		}
		for _, reg := range provider.RegisteredModels {
			coord := types.ModelCoordinate{
				Kind:         types.ModelCoordinateKindProvider,
				ProviderID:   provider.ID,
				ProviderName: provider.Name,
				ModelID:      reg.ID,
			}
			label := reg.ID
			if strings.TrimSpace(provider.Name) != "" {
				label = provider.Name + " / " + reg.ID
			}
			choices = append(choices, modelChoice{
				value:      "provider/" + provider.ID + "/" + reg.ID,
				name:       label,
				coordinate: &coord,
			})
		}
	}
	return choices, nil
}

func currentModelChoiceValue(choices []modelChoice, metadata map[string]string) string {
	override, ok := types.ModelOverrideFromSessionMetadata(metadata)
	if !ok {
		return ModelValueDefault
	}
	for _, ch := range choices {
		if ch.coordinate == nil {
			continue
		}
		if sameModelCoordinate(*ch.coordinate, override) {
			return ch.value
		}
	}
	return ModelValueDefault
}

func sameModelCoordinate(a types.ModelCoordinate, b types.ModelCoordinate) bool {
	kindA := a.Kind
	if kindA == "" {
		kindA = types.ModelCoordinateKindProvider
	}
	kindB := b.Kind
	if kindB == "" {
		kindB = types.ModelCoordinateKindProvider
	}
	if kindA != kindB || a.ModelID != b.ModelID {
		return false
	}
	if kindA == types.ModelCoordinateKindGroup {
		return a.GroupID == b.GroupID
	}
	return a.ProviderID == b.ProviderID
}

func (s *system) buildSessionControls(ctx context.Context, roleID string, metadata map[string]string, supportsBoolean bool) (*SessionModeState, []SessionConfigOption, error) {
	roleList, err := s.roles.ListRoles(ctx)
	if err != nil {
		return nil, nil, err
	}
	modelChoices, err := listModelChoices(ctx, s.providers)
	if err != nil {
		return nil, nil, err
	}

	modeState := buildRoleModeState(roleID, roleList)
	options := []SessionConfigOption{
		buildRoleConfigOption(roleID, roleList),
		buildModelConfigOption(modelChoices, metadata),
		buildThoughtLevelConfigOption(s.providers.Capabilities(), metadata),
		buildStreamConfigOption(metadata, supportsBoolean),
	}
	return modeState, options, nil
}

func buildRoleModeState(currentRoleID string, roleList []types.RoleSummary) *SessionModeState {
	modes := make([]SessionMode, 0, len(roleList))
	for _, r := range roleList {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = r.ID
		}
		modes = append(modes, SessionMode{ID: r.ID, Name: name})
	}
	return &SessionModeState{
		CurrentModeID:  currentRoleID,
		AvailableModes: modes,
	}
}

func buildRoleConfigOption(currentRoleID string, roleList []types.RoleSummary) SessionConfigOption {
	selectOpts := make([]SessionConfigSelectOption, 0, len(roleList))
	for _, r := range roleList {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = r.ID
		}
		selectOpts = append(selectOpts, SessionConfigSelectOption{Value: r.ID, Name: name})
	}
	return SessionConfigOption{
		ID:           ConfigIDRole,
		Name:         "Role",
		Description:  "Active eucli-box role",
		Category:     ConfigCategoryMode,
		Type:         "select",
		CurrentValue: currentRoleID,
		Options:      selectOpts,
	}
}

func buildModelConfigOption(choices []modelChoice, metadata map[string]string) SessionConfigOption {
	selectOpts := make([]SessionConfigSelectOption, 0, len(choices))
	for _, ch := range choices {
		selectOpts = append(selectOpts, SessionConfigSelectOption{Value: ch.value, Name: ch.name})
	}
	return SessionConfigOption{
		ID:           ConfigIDModel,
		Name:         "Model",
		Description:  "Model or model group override",
		Category:     ConfigCategoryModel,
		Type:         "select",
		CurrentValue: currentModelChoiceValue(choices, metadata),
		Options:      selectOpts,
	}
}

func buildThoughtLevelConfigOption(caps types.Capabilities, metadata map[string]string) SessionConfigOption {
	efforts := caps.ReasoningEfforts
	if len(efforts) == 0 {
		efforts = []types.CapabilityOption{
			{Value: string(types.ReasoningEffortAuto), Label: "Auto"},
			{Value: string(types.ReasoningEffortLow), Label: "Low"},
			{Value: string(types.ReasoningEffortMedium), Label: "Medium"},
			{Value: string(types.ReasoningEffortHigh), Label: "High"},
			{Value: string(types.ReasoningEffortXHigh), Label: "Extra High"},
			{Value: string(types.ReasoningEffortMax), Label: "Max"},
		}
	}
	selectOpts := make([]SessionConfigSelectOption, 0, len(efforts))
	for _, opt := range efforts {
		label := strings.TrimSpace(opt.Label)
		if label == "" {
			label = opt.Value
		}
		selectOpts = append(selectOpts, SessionConfigSelectOption{
			Value:       opt.Value,
			Name:        label,
			Description: opt.Description,
		})
	}
	current := string(types.DefaultReasoningEffort)
	if stored := strings.TrimSpace(metadata[types.SessionMetadataReasoningEffort]); stored != "" {
		current = stored
	}
	return SessionConfigOption{
		ID:           ConfigIDThoughtLevel,
		Name:         "Thought Level",
		Description:  "Reasoning effort level",
		Category:     ConfigCategoryThoughtLevel,
		Type:         "select",
		CurrentValue: current,
		Options:      selectOpts,
	}
}

func buildStreamConfigOption(metadata map[string]string, supportsBoolean bool) SessionConfigOption {
	enabled := types.StreamEnabledFromSessionMetadata(metadata)
	if supportsBoolean {
		return SessionConfigOption{
			ID:           ConfigIDStream,
			Name:         "Streaming",
			Description:  "Stream model responses incrementally",
			Category:     ConfigCategoryModelConfig,
			Type:         "boolean",
			CurrentValue: enabled,
		}
	}
	current := StreamValueOff
	if enabled {
		current = StreamValueOn
	}
	return SessionConfigOption{
		ID:           ConfigIDStream,
		Name:         "Streaming",
		Description:  "Stream model responses incrementally",
		Category:     ConfigCategoryModelConfig,
		Type:         "select",
		CurrentValue: current,
		Options: []SessionConfigSelectOption{
			{Value: StreamValueOn, Name: "On"},
			{Value: StreamValueOff, Name: "Off"},
		},
	}
}

func parseConfigStringValue(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", &RPCError{Code: ErrCodeInvalidParams, Message: "config option value must be a string"}
	}
	return strings.TrimSpace(s), nil
}

func parseStreamConfigValue(raw json.RawMessage) (bool, error) {
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false, &RPCError{Code: ErrCodeInvalidParams, Message: "stream config value must be boolean or \"on\"/\"off\""}
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case StreamValueOn, "true":
		return true, nil
	case StreamValueOff, "false":
		return false, nil
	default:
		return false, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid stream value %q", s)}
	}
}

func parseInitialConfigRaw(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: fmt.Sprintf("invalid initial config option value: %v", err)}
	}
	return raw, nil
}

func boxAvailableCommands() []AvailableCommand {
	return []AvailableCommand{
		{
			Name:        "compact",
			Description: "Compress conversation context into a summary",
		},
	}
}
