package prompts

import (
	"context"
	"fmt"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// promptScopeData 是一个归属作用域下的一批提示词本体与收藏夹索引。
type promptScopeData struct {
	library types.PromptLibrary
	folders types.PromptFolderLibrary
}

// buildRoleScopePrompts 构造角色作用域的提示词与两层嵌套收藏夹。
func buildRoleScopePrompts(prefix string) promptScopeData {
	guideline := types.Prompt{
		ID:          prefix + "-role-prompt-guideline",
		Name:        "角色协作守则",
		Content:     "始终先复述任务目标，再给出可执行步骤；遇到不确定的信息先提出澄清问题。",
		Description: "角色作用域的基础协作提示词",
	}
	review := types.Prompt{
		ID:          prefix + "-role-prompt-review",
		Name:        "评审清单",
		Content:     "1. 结论是否可验证\n2. 是否存在未覆盖的极端情况\n3. 是否给出回滚或补救方案",
		Description: "角色作用域的评审检查项",
	}
	style := types.Prompt{
		ID:          prefix + "-role-prompt-style",
		Name:        "输出风格",
		Content:     "使用简体中文，先结论后依据，避免空泛描述与重复表述。",
		Description: "角色作用域的输出风格约定",
	}
	rootID := prefix + "-role-folder-standards"
	childID := prefix + "-role-folder-reviews"
	return promptScopeData{
		library: types.PromptLibrary{Prompts: []types.Prompt{guideline, review, style}},
		folders: types.PromptFolderLibrary{
			RootFolderIDs: []string{rootID},
			Folders: []types.PromptFolder{
				{ID: rootID, Name: "规范资料", FolderIDs: []string{childID}, PromptIDs: []string{guideline.ID}},
				{ID: childID, Name: "评审语料", FolderIDs: []string{}, PromptIDs: []string{review.ID, style.ID}},
			},
		},
	}
}

// buildWorkspaceScopePrompts 构造工作区作用域的提示词与两层嵌套收藏夹。
func buildWorkspaceScopePrompts(prefix string) promptScopeData {
	background := types.Prompt{
		ID:          prefix + "-workspace-prompt-background",
		Name:        "工作区背景",
		Content:     "本工作区服务于 eucli-box 测试数据生成器，产物只落在沙箱目录内。",
		Description: "工作区作用域的背景说明",
	}
	build := types.Prompt{
		ID:          prefix + "-workspace-prompt-build",
		Name:        "构建入口",
		Content:     "执行 go -C .dev-tools build ./... 验证开发工具模块，执行 go test 验证行为。",
		Description: "工作区作用域的构建与验证命令",
	}
	changeLog := types.Prompt{
		ID:          prefix + "-workspace-prompt-change-log",
		Name:        "变更记录模板",
		Content:     "- 改动范围：\n- 验证方式：\n- 风险与回滚：",
		Description: "工作区作用域的变更记录格式",
	}
	rootID := prefix + "-workspace-folder-playbooks"
	childID := prefix + "-workspace-folder-snippets"
	return promptScopeData{
		library: types.PromptLibrary{Prompts: []types.Prompt{background, build, changeLog}},
		folders: types.PromptFolderLibrary{
			RootFolderIDs: []string{rootID},
			Folders: []types.PromptFolder{
				{ID: rootID, Name: "操作手册", FolderIDs: []string{childID}, PromptIDs: []string{background.ID}},
				{ID: childID, Name: "片段库", FolderIDs: []string{}, PromptIDs: []string{build.ID, changeLog.ID}},
			},
		},
	}
}

// savePromptScope 先读旧库、按 ID 合并，再整库写回；收藏夹同理。
// 整库接口必须先 Load 再合并，避免 --append 冲掉前序批次记录。
func savePromptScope(ctx context.Context, bc *engine.BatchContext, scope string, ownerID string, additions promptScopeData) error {
	previousLibrary, err := bc.Storage.LoadPromptLibrary(ctx, scope, ownerID)
	if err != nil {
		return fmt.Errorf("读取 %s 作用域提示词库失败：%w", scope, err)
	}
	mergedLibrary := mergePromptLibraries(previousLibrary, additions.library)
	if _, err := bc.Storage.SavePromptLibrary(ctx, scope, ownerID, mergedLibrary); err != nil {
		return fmt.Errorf("写入 %s 作用域提示词库失败：%w", scope, err)
	}
	previousFolders, err := bc.Storage.LoadPromptFolders(ctx, scope, ownerID)
	if err != nil {
		return fmt.Errorf("读取 %s 作用域提示词收藏夹失败：%w", scope, err)
	}
	mergedFolders := mergePromptFolders(previousFolders, additions.folders)
	if _, err := bc.Storage.SavePromptFolders(ctx, scope, ownerID, mergedFolders); err != nil {
		return fmt.Errorf("写入 %s 作用域提示词收藏夹失败：%w", scope, err)
	}
	return nil
}

func mergePromptLibraries(previous types.PromptLibrary, additions types.PromptLibrary) types.PromptLibrary {
	prompts := append([]types.Prompt{}, previous.Prompts...)
	seen := make(map[string]struct{}, len(previous.Prompts))
	for _, prompt := range previous.Prompts {
		seen[prompt.ID] = struct{}{}
	}
	for _, prompt := range additions.Prompts {
		if _, exists := seen[prompt.ID]; exists {
			continue
		}
		seen[prompt.ID] = struct{}{}
		prompts = append(prompts, prompt)
	}
	return types.PromptLibrary{Prompts: prompts}
}

// mergePromptFolders 按收藏夹 ID 合并两批索引。
// 根级混排顺序交给存储按「收藏夹在前、直属条目在后」重新派生：
// 新批次条目已全部归类进新收藏夹，沿用旧顺序会引用不存在的根层条目。
func mergePromptFolders(previous types.PromptFolderLibrary, additions types.PromptFolderLibrary) types.PromptFolderLibrary {
	folders := append([]types.PromptFolder{}, previous.Folders...)
	seen := make(map[string]struct{}, len(previous.Folders))
	for _, folder := range previous.Folders {
		seen[folder.ID] = struct{}{}
	}
	for _, folder := range additions.Folders {
		if _, exists := seen[folder.ID]; exists {
			continue
		}
		seen[folder.ID] = struct{}{}
		folders = append(folders, folder)
	}
	rootIDs := append([]string{}, previous.RootFolderIDs...)
	rootSeen := make(map[string]struct{}, len(previous.RootFolderIDs))
	for _, id := range previous.RootFolderIDs {
		rootSeen[id] = struct{}{}
	}
	for _, id := range additions.RootFolderIDs {
		if _, exists := rootSeen[id]; exists {
			continue
		}
		rootSeen[id] = struct{}{}
		rootIDs = append(rootIDs, id)
	}
	return types.PromptFolderLibrary{RootFolderIDs: rootIDs, Folders: folders}
}
