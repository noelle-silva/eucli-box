package verify

import (
	"strings"
	"testing"
)

func TestClassifyViolation(t *testing.T) {
	rootModule := "eucli-box"
	repoModules := []string{"devtools", "eucli-box"}
	toolsCategory := boundaryCategory{Key: "tools", Label: "AI 工具"}
	pluginsCategory := boundaryCategory{Key: "system-plugins", Label: "系统插件"}
	cases := []struct {
		name       string
		category   boundaryCategory
		importPath string
		want       violationKind
	}{
		{"工具引用同类其他工具", toolsCategory, "eucli-box/tools/web_fetch/internal/x", kindSiblingUnit},
		{"插件引用同类其他插件", pluginsCategory, "eucli-box/system-plugins/time-plugin/internal/x", kindSiblingUnit},
		{"工具引用系统插件", toolsCategory, "eucli-box/system-plugins/time-plugin/internal/x", kindOtherCategory},
		{"插件引用工具", pluginsCategory, "eucli-box/tools/file_reader/internal/x", kindOtherCategory},
		{"引用开发工具模块", toolsCategory, "devtools/common/toolkit", kindDevTools},
		{"引用宿主内部包", toolsCategory, "eucli-box/pkg/types", kindHostPrivate},
		{"引用根模块本身", toolsCategory, "eucli-box", kindHostPrivate},
	}
	for _, testCase := range cases {
		if got := classifyViolation(rootModule, repoModules, testCase.category, testCase.importPath); got != testCase.want {
			t.Errorf("%s：classifyViolation(%q)=%d，期望 %d", testCase.name, testCase.importPath, got, testCase.want)
		}
	}
}

func TestViolationGuidance(t *testing.T) {
	category := boundaryCategory{Key: "tools", Label: "AI 工具"}
	unitName := "web_fetch"
	allowedPrefix := "eucli-box/tools/web_fetch"
	concatenated := "边" + "界"
	kinds := []violationKind{kindSiblingUnit, kindOtherCategory, kindDevTools, kindHostPrivate}
	for _, kind := range kinds {
		rule, fix := violationGuidance(kind, category, unitName, allowedPrefix)
		if !strings.Contains(rule, "项目宪章核心红线 1") {
			t.Errorf("种类 %d：规则依据缺少宪章出处：%q", kind, rule)
		}
		if !strings.HasPrefix(fix, "修复：") {
			t.Errorf("种类 %d：修复指引缺少前缀：%q", kind, fix)
		}
		if kind != kindDevTools {
			if !strings.Contains(fix, allowedPrefix) {
				t.Errorf("种类 %d：修复指引缺少允许前缀 %q：%q", kind, allowedPrefix, fix)
			}
			if !strings.Contains(fix, unitName) {
				t.Errorf("种类 %d：修复指引缺少单元名 %q：%q", kind, unitName, fix)
			}
		}
		if strings.Contains(rule, concatenated) || strings.Contains(fix, concatenated) {
			t.Errorf("种类 %d：文案含禁用的二字连写：rule=%q fix=%q", kind, rule, fix)
		}
	}
}
