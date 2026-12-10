package verify

import (
	"fmt"
	"strings"
)

// violationKind 是一处越界引用的种类。
type violationKind int

const (
	// kindSiblingUnit 引用了同类源码区下的其他单元。
	kindSiblingUnit violationKind = iota
	// kindOtherCategory 引用了其他受约束源码区（如工具引用系统插件，或反之）。
	kindOtherCategory
	// kindDevTools 引用了非根模块的仓库内模块（如开发工具模块）。
	kindDevTools
	// kindHostPrivate 引用了根模块内宿主私有实现（以上都不是）。
	kindHostPrivate
)

// classifyViolation 判定越界引用的种类。
// rootModule：根模块路径；repoModules：全部仓库内模块路径；
// category：当前单元所在源码区；importPath：越界引用路径。
func classifyViolation(rootModule string, repoModules []string, category boundaryCategory, importPath string) violationKind {
	if matchingModule(repoModules, importPath) != rootModule {
		return kindDevTools
	}
	if strings.HasPrefix(importPath, rootModule+"/"+category.Key+"/") {
		return kindSiblingUnit
	}
	for _, other := range boundaryCategories {
		if other.Key == category.Key {
			continue
		}
		if strings.HasPrefix(importPath, rootModule+"/"+other.Key+"/") {
			return kindOtherCategory
		}
	}
	return kindHostPrivate
}

// violationGuidance 返回一处越界引用的规则依据与修复方向两行文字（不含缩进）。
func violationGuidance(kind violationKind, category boundaryCategory, unitName string, allowedPrefix string) (rule string, fix string) {
	rule = "规则：AI 工具与系统插件必须完全自治，只允许引用本单元目录内代码、标准库与第三方依赖（项目宪章核心红线 1）"
	switch kind {
	case kindSiblingUnit:
		fix = fmt.Sprintf("修复：禁止引用同类其他单元。所需能力请在 %s %s 自身目录内实现（允许的仓库内引用前缀：%s），单元间协作改走宿主定义的标准协议通道", category.Label, unitName, allowedPrefix)
	case kindOtherCategory:
		fix = fmt.Sprintf("修复：禁止跨源码区引用其他工具或插件。所需能力请在 %s %s 自身目录内实现（允许的仓库内引用前缀：%s）", category.Label, unitName, allowedPrefix)
	case kindDevTools:
		fix = "修复：产品单元禁止依赖开发工具模块。请移除该引用，测试辅助逻辑放入本单元目录内的测试文件"
	case kindHostPrivate:
		fix = fmt.Sprintf("修复：禁止引用宿主私有实现。所需能力请在 %s %s 自身目录内实现（允许的仓库内引用前缀：%s），与宿主交互只走宿主定义的标准协议通道", category.Label, unitName, allowedPrefix)
	default:
		panic(fmt.Sprintf("未知的违规种类：%d", kind))
	}
	return rule, fix
}
