// Package verify 是导入隔离的静态校验：逐个源码单元（AI 工具与系统插件）扫描源码引用，
// 凡引用本仓库内、但不在该单元自己文件夹里的代码即判定不合格。
package verify

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// boundaryCategories 是本校验覆盖的全部源码区：AI 工具与系统插件共用同一套校验机制。
var boundaryCategories = []boundaryCategory{
	{Key: "tools", Label: "AI 工具"},
	{Key: "system-plugins", Label: "系统插件"},
}

// Run 纯只读遍历仓库内的全部源码单元，打印各类别单元数与结论；
// 发现越界引用时逐条打印文件、行号与引用路径并返回非零错误。
func Run(ctx context.Context, repositoryRoot string) error {
	trimmedRoot := strings.TrimSpace(repositoryRoot)
	if trimmedRoot == "" {
		return fmt.Errorf("仓库根目录不能为空")
	}
	root, err := filepath.Abs(trimmedRoot)
	if err != nil {
		return fmt.Errorf("解析仓库根目录失败：%w", err)
	}
	rootModule, err := readModulePath(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	repoModules, err := discoverRepositoryModules(root)
	if err != nil {
		return fmt.Errorf("识别仓库内模块失败：%w", err)
	}
	fmt.Printf("仓库根：%s\n", root)
	fmt.Printf("仓库内模块：%s\n", strings.Join(repoModules, "、"))

	violations := 0
	for _, category := range boundaryCategories {
		if err := ctx.Err(); err != nil {
			return err
		}
		units, unitsErr := discoverUnits(filepath.Join(root, category.Key))
		if unitsErr != nil {
			return fmt.Errorf("%s：%w", category.Label, unitsErr)
		}
		fmt.Printf("%s：共 %d 个源码单元\n", category.Label, len(units))
		categoryViolations, scanErr := verifyUnits(ctx, root, rootModule, repoModules, category, units)
		if scanErr != nil {
			return scanErr
		}
		if categoryViolations == 0 {
			fmt.Printf("%s：%d 个源码单元全部通过\n", category.Label, len(units))
		} else {
			fmt.Printf("%s：%d 个源码单元存在 %d 处越界引用\n", category.Label, len(units), categoryViolations)
		}
		violations += categoryViolations
	}
	if violations > 0 {
		return fmt.Errorf("导入隔离校验未通过：共 %d 处越界引用，请按上方每条违规的修复指引处理", violations)
	}
	fmt.Println("导入隔离校验全部通过")
	return nil
}

// verifyUnits 扫描一类源码区内的全部源码单元，逐条打印违规位置与修复指引，返回违规总数。
func verifyUnits(ctx context.Context, root string, rootModule string, repoModules []string, category boundaryCategory, units []unit) (int, error) {
	violations := 0
	for _, target := range units {
		if err := ctx.Err(); err != nil {
			return violations, err
		}
		allowedPrefix, err := unitImportPrefix(rootModule, category, target)
		if err != nil {
			return violations, fmt.Errorf("%s %s：%w", category.Label, target.Name, err)
		}
		unitViolations, err := scanUnitImports(root, target, repoModules, allowedPrefix)
		if err != nil {
			return violations, fmt.Errorf("%s %s：%w", category.Label, target.Name, err)
		}
		if len(unitViolations) == 0 {
			fmt.Printf("  通过：%s %s\n", category.Label, target.Name)
			continue
		}
		violations += len(unitViolations)
		for _, violation := range unitViolations {
			kind := classifyViolation(rootModule, repoModules, category, violation.Import)
			rule, fix := violationGuidance(kind, category, target.Name, allowedPrefix)
			fmt.Printf("  违规：%s %s：%s:%d -> %s\n", category.Label, target.Name, violation.File, violation.Line, violation.Import)
			fmt.Printf("    %s\n", rule)
			fmt.Printf("    %s\n", fix)
		}
	}
	return violations, nil
}
