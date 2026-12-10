package prompts

import (
	"context"
	"fmt"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// buildPlaceholderLibrary 构造带静态值与两级引用链的占位符库：
// project-name <- workspace-root <- build-command，全程无环。
func buildPlaceholderLibrary(prefix string, base time.Time) types.PlaceholderLibrary {
	at := base.Add(45 * time.Minute)
	projectName := prefix + "-placeholder-project-name"
	workspaceRoot := prefix + "-placeholder-workspace-root"
	buildCommand := prefix + "-placeholder-build-command"
	folderID := prefix + "-placeholder-folder-suite"
	project := types.PlaceholderItem{
		Name:        projectName,
		Value:       "eucli-box 测试工坊",
		Description: "静态文本占位符",
		CreatedAt:   at,
	}
	root := types.PlaceholderItem{
		Name:        workspaceRoot,
		Value:       "{{" + projectName + "}}/workspace-sandbox",
		Description: "引用项目名称的层级占位符",
		CreatedAt:   at,
	}
	build := types.PlaceholderItem{
		Name:        buildCommand,
		Value:       "go build ./... # {{" + workspaceRoot + "}}",
		Description: "引用上层占位符的构建命令",
		CreatedAt:   at,
	}
	return types.PlaceholderLibrary{
		Placeholders: []types.PlaceholderItem{project, root, build},
		Folders: []types.PlaceholderFolder{{
			ID:               folderID,
			Name:             "测试占位符",
			PlaceholderNames: []string{projectName, workspaceRoot, buildCommand},
			CreatedAt:        at,
			UpdatedAt:        at,
		}},
	}
}

// savePlaceholders 先读旧库、按名称合并，再整库写回并校验零问题。
func savePlaceholders(ctx context.Context, bc *engine.BatchContext, additions types.PlaceholderLibrary) (int, error) {
	previous, err := bc.Placeholders.LoadPlaceholderLibrary(ctx)
	if err != nil {
		return 0, fmt.Errorf("读取既有占位符库失败：%w", err)
	}
	merged := mergePlaceholderLibraries(previous, additions)
	if _, err := bc.Placeholders.SavePlaceholderLibrary(ctx, merged); err != nil {
		return 0, fmt.Errorf("写入占位符库失败：%w", err)
	}
	problems, err := bc.Placeholders.Problems(ctx)
	if err != nil {
		return 0, fmt.Errorf("校验占位符库失败：%w", err)
	}
	if len(problems) > 0 {
		return 0, fmt.Errorf("占位符库存在 %d 个问题，首个为 %s（%s）", len(problems), problems[0].Name, problems[0].Type)
	}
	return len(additions.Placeholders), nil
}

func mergePlaceholderLibraries(previous types.PlaceholderLibrary, additions types.PlaceholderLibrary) types.PlaceholderLibrary {
	items := append([]types.PlaceholderItem{}, previous.Placeholders...)
	seenNames := make(map[string]struct{}, len(previous.Placeholders))
	for _, item := range previous.Placeholders {
		seenNames[item.Name] = struct{}{}
	}
	for _, item := range additions.Placeholders {
		if _, exists := seenNames[item.Name]; exists {
			continue
		}
		seenNames[item.Name] = struct{}{}
		items = append(items, item)
	}
	folders := append([]types.PlaceholderFolder{}, previous.Folders...)
	seenFolders := make(map[string]struct{}, len(previous.Folders))
	for _, folder := range previous.Folders {
		seenFolders[folder.ID] = struct{}{}
	}
	for _, folder := range additions.Folders {
		if _, exists := seenFolders[folder.ID]; exists {
			continue
		}
		seenFolders[folder.ID] = struct{}{}
		folders = append(folders, folder)
	}
	return types.PlaceholderLibrary{Placeholders: items, Folders: folders}
}
