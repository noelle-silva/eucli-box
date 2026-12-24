package catalog

import (
	"path/filepath"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// 实体身份后缀：与批次前缀拼成 "td-<batchPrefix>-<suffix>"，
// 保证同一目录上的多次 --append 批次之间绝不共享身份。
const (
	suffixProviderOpenAI          = "provider-openai"
	suffixProviderAnthropicLatest = "provider-anthropic-latest"
	suffixProviderAnthropicLegacy = "provider-anthropic-legacy"

	suffixModelOpenAI          = "model-gpt-55"
	suffixModelAnthropicLatest = "model-claude-opus-55"
	suffixModelAnthropicLegacy = "model-claude-sonnet-4"

	suffixRoleArchitect    = "role-architect"
	suffixRoleDocReviewer  = "role-doc-reviewer"
	suffixRoleCodeReviewer = "role-code-reviewer"

	suffixWorkspaceCore = "workspace-core"
	suffixWorkspaceLab  = "workspace-lab"

	suffixFavoriteCommon  = "favorite-common"
	suffixFavoriteArchive = "favorite-archive"

	suffixDeskCurrent       = "desk-current"
	suffixDeskArchive       = "desk-archive"
	suffixDeskResearchGroup = "desk-research"
	suffixDeskTriageGroup   = "desk-triage"

	suffixDeskSpaceResearch = "desk-space-research"
	suffixDeskSpaceTriage   = "desk-space-triage"
)

// assetRef 指向某个实体与其图片 data URL。
type assetRef struct {
	ownerID string
	dataURL string
}

// iconAsset 指向某个工作区与其图标载体内容。
type iconAsset struct {
	workspaceID string
	content     types.WorkspaceIconContent
}

// blueprint 是一批实体骨架的完整内存形态：先确定性构造，再统一落盘。
type blueprint struct {
	providers      []types.Provider
	modelGroups    []types.ModelGroup
	roles          []types.Role
	roleAvatars    []assetRef
	workspaces     []types.Workspace
	workspaceIcons []iconAsset
	favorites      types.SessionFavorites
	desks          types.SessionDesks
}

func buildBlueprint(bc *engine.BatchContext) (*blueprint, error) {
	prefix := "td-" + bc.BatchPrefix
	avatars, err := buildAvatars()
	if err != nil {
		return nil, err
	}
	return &blueprint{
		providers:   buildProviders(prefix, bc.BaseTime),
		modelGroups: buildModelGroups(prefix, bc.BaseTime),
		roles:       buildRoles(prefix, bc.BaseTime),
		roleAvatars: []assetRef{
			{ownerID: prefix + "-" + suffixRoleArchitect, dataURL: avatars.architect},
			{ownerID: prefix + "-" + suffixRoleDocReviewer, dataURL: avatars.docReviewer},
		},
		workspaces: buildWorkspaces(prefix, bc.BatchPrefix, bc.BaseTime, bc.OutDir),
		workspaceIcons: []iconAsset{
			{workspaceID: prefix + "-" + suffixWorkspaceCore, content: types.WorkspaceIconContent{Kind: types.WorkspaceIconKindSVG, SVG: workspaceSVGIcon}},
			{workspaceID: prefix + "-" + suffixWorkspaceLab, content: types.WorkspaceIconContent{Kind: types.WorkspaceIconKindImage, DataURL: avatars.workspaceIcon}},
		},
		favorites: buildFavorites(prefix, bc.BaseTime),
		desks:     buildDesks(prefix, bc.BaseTime),
	}, nil
}

// stampAt 以批次基准时间做确定性偏移，保证相同种子与批次序号得到相同时间戳。
func stampAt(base time.Time, minutes int) time.Time {
	return base.Add(time.Duration(minutes) * time.Minute)
}

type providerSpec struct {
	id              string
	name            string
	baseURL         string
	protocol        types.ProviderProtocol
	apiKeyID        string
	apiKeyName      string
	apiKey          string
	modelID         string
	sourceModelID   string
	reasoningEffort types.ReasoningEffort
}

func buildProviders(prefix string, base time.Time) []types.Provider {
	specs := []providerSpec{
		{
			id: prefix + "-" + suffixProviderOpenAI, name: "OpenAI 协议供应商",
			baseURL: "https://api.openai.example/v1", protocol: types.ProviderProtocolOpenAI,
			apiKeyID: prefix + "-key-openai", apiKeyName: "OpenAI 占位密钥",
			apiKey:  "sk-testdata-openai-placeholder",
			modelID: prefix + "-" + suffixModelOpenAI, sourceModelID: "gpt-5.5",
			reasoningEffort: types.ReasoningEffortHigh,
		},
		{
			id: prefix + "-" + suffixProviderAnthropicLatest, name: "Anthropic 最新协议供应商",
			baseURL: "https://api.anthropic.example/v1", protocol: types.ProviderProtocolAnthropicLatest,
			apiKeyID: prefix + "-key-anthropic-latest", apiKeyName: "Anthropic 最新协议占位密钥",
			apiKey:  "sk-ant-testdata-latest-placeholder",
			modelID: prefix + "-" + suffixModelAnthropicLatest, sourceModelID: "claude-opus-5-5",
			reasoningEffort: types.ReasoningEffortHigh,
		},
		{
			id: prefix + "-" + suffixProviderAnthropicLegacy, name: "Anthropic 传统协议供应商",
			baseURL: "https://api.anthropic.example/v1", protocol: types.ProviderProtocolAnthropicLegacy,
			apiKeyID: prefix + "-key-anthropic-legacy", apiKeyName: "Anthropic 传统协议占位密钥",
			apiKey:  "sk-ant-testdata-legacy-placeholder",
			modelID: prefix + "-" + suffixModelAnthropicLegacy, sourceModelID: "claude-sonnet-4-0",
			reasoningEffort: types.ReasoningEffortMedium,
		},
	}
	providers := make([]types.Provider, 0, len(specs))
	for index, spec := range specs {
		providers = append(providers, newProvider(spec, stampAt(base, 5+index)))
	}
	return providers
}

func newProvider(spec providerSpec, at time.Time) types.Provider {
	return types.Provider{
		ID:             spec.id,
		Name:           spec.name,
		ConnectionMode: types.ProviderConnectionModeAPI,
		BaseURL:        spec.baseURL,
		Protocol:       spec.protocol,
		APIKeyStrategy: types.RotationStrategySequential,
		APIKeys: []types.ProviderAPIKey{{
			ID:        spec.apiKeyID,
			Name:      spec.apiKeyName,
			Key:       spec.apiKey,
			Enabled:   true,
			Weight:    1,
			CreatedAt: at,
			UpdatedAt: at,
		}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:                     spec.modelID,
			SourceModelID:          spec.sourceModelID,
			SupportsReasoning:      true,
			DefaultReasoningEffort: spec.reasoningEffort,
			CreatedAt:              at,
			UpdatedAt:              at,
		}},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

func buildModelGroups(prefix string, base time.Time) []types.ModelGroup {
	openAI := modelMember(prefix, suffixProviderOpenAI, suffixModelOpenAI)
	latest := modelMember(prefix, suffixProviderAnthropicLatest, suffixModelAnthropicLatest)
	legacy := modelMember(prefix, suffixProviderAnthropicLegacy, suffixModelAnthropicLegacy)
	return []types.ModelGroup{
		{
			ID:   prefix + "-model-group-sequential",
			Name: "顺序轮询模型组",
			Models: []types.ModelGroupModel{
				groupModelEntry(prefix+"-model-entry-gpt", types.RotationStrategySequential, []types.ModelGroupMember{openAI}, stampAt(base, 10)),
				groupModelEntry(prefix+"-model-entry-claude-latest", types.RotationStrategySequential, []types.ModelGroupMember{latest}, stampAt(base, 11)),
				groupModelEntry(prefix+"-model-entry-claude-legacy", types.RotationStrategySequential, []types.ModelGroupMember{legacy}, stampAt(base, 12)),
			},
			CreatedAt: stampAt(base, 10),
			UpdatedAt: stampAt(base, 12),
		},
		{
			ID:   prefix + "-model-group-fallback",
			Name: "跨协议兜底模型组",
			Models: []types.ModelGroupModel{
				groupModelEntry(prefix+"-model-entry-fallback", types.RotationStrategyFallback, []types.ModelGroupMember{openAI, latest}, stampAt(base, 13)),
			},
			CreatedAt: stampAt(base, 13),
			UpdatedAt: stampAt(base, 13),
		},
	}
}

func modelMember(prefix string, providerSuffix string, modelSuffix string) types.ModelGroupMember {
	return types.ModelGroupMember{
		ProviderID: prefix + "-" + providerSuffix,
		ModelID:    prefix + "-" + modelSuffix,
		Weight:     1,
	}
}

func groupModelEntry(id string, strategy types.RotationStrategy, members []types.ModelGroupMember, at time.Time) types.ModelGroupModel {
	return types.ModelGroupModel{
		ID:        id,
		Strategy:  strategy,
		Members:   members,
		CreatedAt: at,
		UpdatedAt: at,
	}
}

type roleSpec struct {
	suffix         string
	name           string
	description    string
	systemPrompt   string
	providerSuffix string
	modelSuffix    string
	temperature    float64
}

func buildRoles(prefix string, base time.Time) []types.Role {
	specs := []roleSpec{
		{
			suffix: suffixRoleArchitect, name: "架构师",
			description:    "负责系统结构设计与阶段拆解，输出可执行的实施计划。",
			systemPrompt:   "你是 eucli-box 的架构师角色：先确认约束与目标，再给出模块职责清晰、可逐步验证的设计方案。",
			providerSuffix: suffixProviderAnthropicLatest, modelSuffix: suffixModelAnthropicLatest,
			temperature: 0.3,
		},
		{
			suffix: suffixRoleDocReviewer, name: "文档审校",
			description:    "负责文档准确性与可读性审校，指出歧义与遗漏。",
			systemPrompt:   "你是 eucli-box 的文档审校角色：逐段核对事实与术语一致性，只指出有依据的问题并给出修改建议。",
			providerSuffix: suffixProviderOpenAI, modelSuffix: suffixModelOpenAI,
			temperature: 0.2,
		},
		{
			suffix: suffixRoleCodeReviewer, name: "代码审查",
			description:    "负责代码正确性、异常输入条件与可维护性审查。",
			systemPrompt:   "你是 eucli-box 的代码审查角色：优先指出真实缺陷与风险，再讨论可读性与风格，不做无依据的推断。",
			providerSuffix: suffixProviderAnthropicLegacy, modelSuffix: suffixModelAnthropicLegacy,
			temperature: 0.1,
		},
	}
	roles := make([]types.Role, 0, len(specs))
	for index, spec := range specs {
		roles = append(roles, newRole(prefix, spec, stampAt(base, 15+index)))
	}
	return roles
}

func newRole(prefix string, spec roleSpec, at time.Time) types.Role {
	roleID := prefix + "-" + spec.suffix
	coordinate := types.ModelCoordinate{
		Kind:       types.ModelCoordinateKindProvider,
		ProviderID: prefix + "-" + spec.providerSuffix,
		ModelID:    prefix + "-" + spec.modelSuffix,
	}
	candidateID := types.ModelCandidateKey(coordinate)
	temperatureEnabled := true
	return types.Role{
		ID:          roleID,
		Name:        spec.name,
		Description: spec.description,
		Prompts: []types.PromptMessage{{
			ID:        roleID + "-system",
			Role:      "system",
			Content:   spec.systemPrompt,
			Order:     0,
			CreatedAt: at,
			UpdatedAt: at,
		}},
		ModelConfig: types.ModelConfig{
			Candidates: []types.RoleModelCandidate{{
				ID:         candidateID,
				Coordinate: coordinate,
			}},
			DefaultCandidateID: candidateID,
			Temperature:        spec.temperature,
			TemperatureEnabled: &temperatureEnabled,
		},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

func buildWorkspaces(prefix string, batchPrefix string, base time.Time, outDir string) []types.Workspace {
	architect := prefix + "-" + suffixRoleArchitect
	docReviewer := prefix + "-" + suffixRoleDocReviewer
	codeReviewer := prefix + "-" + suffixRoleCodeReviewer
	return []types.Workspace{
		{
			ID:          prefix + "-" + suffixWorkspaceCore,
			Name:        "核心研发工作区",
			Description: "用于架构设计与文档审校的沙箱工作区。",
			Directories: []types.WorkspaceDirectory{{
				Path:        filepath.Join(outDir, "workspace-sandbox", "core-"+batchPrefix),
				Alias:       "核心目录",
				Description: "catalog 主题创建的沙箱目录",
			}},
			Prompt:            "在核心研发工作区中，优先复用仓库既有模块与约定，改动前先说明影响范围。",
			RegisteredRoleIDs: []string{architect, docReviewer},
			CreatedAt:         stampAt(base, 25),
			UpdatedAt:         stampAt(base, 25),
		},
		{
			ID:          prefix + "-" + suffixWorkspaceLab,
			Name:        "实验验证工作区",
			Description: "用于代码审查与实验验证的沙箱工作区。",
			Directories: []types.WorkspaceDirectory{{
				Path:        filepath.Join(outDir, "workspace-sandbox", "lab-"+batchPrefix),
				Alias:       "实验目录",
				Description: "catalog 主题创建的沙箱目录",
			}},
			Prompt:            "在实验验证工作区中，先建立可复现的最小样本，再记录验证结论与失败原因。",
			RegisteredRoleIDs: []string{architect, codeReviewer},
			CreatedAt:         stampAt(base, 26),
			UpdatedAt:         stampAt(base, 26),
		},
	}
}

func buildFavorites(prefix string, base time.Time) types.SessionFavorites {
	commonID := prefix + "-" + suffixFavoriteCommon
	archiveID := prefix + "-" + suffixFavoriteArchive
	commonAt := stampAt(base, 30)
	archiveAt := stampAt(base, 31)
	return types.SessionFavorites{
		Folders: []types.SessionFavoriteFolder{
			{ID: commonID, Name: "常用会话", ParentID: "", CreatedAt: commonAt.Unix(), UpdatedAt: commonAt.Unix()},
			{ID: archiveID, Name: "项目归档", ParentID: commonID, CreatedAt: archiveAt.Unix(), UpdatedAt: archiveAt.Unix()},
		},
		ChatRefsByFolderID: map[string][]types.SessionFavoriteChatRef{},
	}
}

func buildDesks(prefix string, base time.Time) types.SessionDesks {
	currentAt := stampAt(base, 35)
	archiveAt := stampAt(base, 36)
	researchAt := stampAt(base, 37)
	triageAt := stampAt(base, 38)

	current := types.SessionDeskGroup{
		ID:        prefix + "-" + suffixDeskCurrent,
		Name:      "当前迭代",
		Color:     "#2563eb",
		Collapsed: false,
		Chats:     []types.SessionDeskChatRef{},
		CreatedAt: currentAt.Unix(),
		UpdatedAt: currentAt.Unix(),
	}
	archive := types.SessionDeskGroup{
		ID:        prefix + "-" + suffixDeskArchive,
		Name:      "历史归档",
		Color:     "#64748b",
		Collapsed: true,
		Chats:     []types.SessionDeskChatRef{},
		CreatedAt: archiveAt.Unix(),
		UpdatedAt: archiveAt.Unix(),
	}
	researchGroup := types.SessionDeskGroup{
		ID:        prefix + "-" + suffixDeskResearchGroup,
		Name:      "竞品调研",
		Color:     "hsl(162, 58%, 58%)",
		Collapsed: false,
		Chats:     []types.SessionDeskChatRef{},
		CreatedAt: researchAt.Unix(),
		UpdatedAt: researchAt.Unix(),
	}
	triageGroup := types.SessionDeskGroup{
		ID:        prefix + "-" + suffixDeskTriageGroup,
		Name:      "问题追踪",
		Color:     "hsl(36, 58%, 58%)",
		Collapsed: false,
		Chats:     []types.SessionDeskChatRef{},
		CreatedAt: triageAt.Unix(),
		UpdatedAt: triageAt.Unix(),
	}
	return types.SessionDesks{
		Desks: []types.SessionDesk{
			{
				ID:   types.DefaultSessionDeskID,
				Name: types.DefaultSessionDeskName,
				Items: []types.SessionDeskItem{
					{Type: types.SessionDeskItemGroup, Group: &current},
					{Type: types.SessionDeskItemGroup, Group: &archive},
				},
				CreatedAt: currentAt.Unix(),
				UpdatedAt: archiveAt.Unix(),
			},
			{
				ID:    prefix + "-" + suffixDeskSpaceResearch,
				Name:  "调研桌面",
				Color: "hsl(162, 58%, 58%)",
				Items: []types.SessionDeskItem{
					{Type: types.SessionDeskItemGroup, Group: &researchGroup},
				},
				CreatedAt: researchAt.Unix(),
				UpdatedAt: researchAt.Unix(),
			},
			{
				ID:    prefix + "-" + suffixDeskSpaceTriage,
				Name:  "专项排查",
				Color: "hsl(36, 58%, 58%)",
				Items: []types.SessionDeskItem{
					{Type: types.SessionDeskItemGroup, Group: &triageGroup},
				},
				CreatedAt: triageAt.Unix(),
				UpdatedAt: triageAt.Unix(),
			},
		},
	}
}
