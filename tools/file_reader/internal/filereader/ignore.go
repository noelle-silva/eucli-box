package filereader

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	gitignoreFileName    = ".gitignore"
	maxGitignoreFileSize = 1 * 1024 * 1024
)

// defaultIgnoredDirNames 收录默认跳过的重型构建、依赖与缓存目录名（小写匹配）。
// 调用方传 includeIgnored=true 时放开全量强扫；显式将重目录本身作为搜索根时也不跳过。
var defaultIgnoredDirNames = map[string]struct{}{
	"node_modules": {},
	"build":        {},
	"dist":         {},
	"target":       {},
	"vendor":       {},
	"deps":         {},
	"build-cache":  {},
	"quick-build":  {},
	"__pycache__":  {},
	"venv":         {},
	"pods":         {},
	"coverage":     {},
}

func isDefaultIgnoredDir(name string) bool {
	_, ok := defaultIgnoredDirNames[strings.ToLower(name)]
	return ok
}

type gitignoreRule struct {
	matcher  globMatcher
	anchored bool
	dirOnly  bool
	negated  bool
}

// gitignoreLayer 是按目录层级串接的不可变忽略规则链，天然支持并发只读。
type gitignoreLayer struct {
	parent  *gitignoreLayer
	baseRel string
	rules   []gitignoreRule
}

func loadGitignoreLayer(parent *gitignoreLayer, dirPath string, baseRel string) *gitignoreLayer {
	info, err := os.Stat(filepath.Join(dirPath, gitignoreFileName))
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxGitignoreFileSize {
		return parent
	}
	raw, err := os.ReadFile(filepath.Join(dirPath, gitignoreFileName))
	if err != nil {
		return parent
	}
	rules := parseGitignoreRules(string(raw))
	if len(rules) == 0 {
		return parent
	}
	return &gitignoreLayer{
		parent:  parent,
		baseRel: filepath.ToSlash(baseRel),
		rules:   rules,
	}
}

func parseGitignoreRules(content string) []gitignoreRule {
	var rules []gitignoreRule
	for _, rawLine := range splitLines(content) {
		rule, ok := parseGitignoreLine(rawLine)
		if ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

func parseGitignoreLine(rawLine string) (gitignoreRule, bool) {
	line := strings.TrimRight(rawLine, " \t")
	if line == "" || strings.HasPrefix(line, "#") {
		return gitignoreRule{}, false
	}
	if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	negated := false
	if strings.HasPrefix(line, "!") {
		negated = true
		line = line[1:]
	}
	dirOnly := false
	if strings.HasSuffix(line, "/") {
		dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return gitignoreRule{}, false
	}
	anchored := strings.HasPrefix(line, "/")
	line = strings.TrimLeft(line, "/")
	if line == "" {
		return gitignoreRule{}, false
	}
	if strings.Contains(line, "/") {
		anchored = true
	}
	matcher, err := compileGlob(line)
	if err != nil {
		return gitignoreRule{}, false
	}
	return gitignoreRule{
		matcher:  matcher,
		anchored: anchored,
		dirOnly:  dirOnly,
		negated:  negated,
	}, true
}

// isIgnored 按从外到内的层级顺序裁决路径是否被 .gitignore 忽略；后命中的规则覆盖先命中的规则。
func (l *gitignoreLayer) isIgnored(relFromRoot string, name string, isDir bool) bool {
	if l == nil {
		return false
	}
	ignored := l.parent.isIgnored(relFromRoot, name, isDir)
	rel := relativeToBase(l.baseRel, relFromRoot)
	if rel == "" {
		return ignored
	}
	for _, rule := range l.rules {
		if rule.matches(rel, name, isDir) {
			ignored = !rule.negated
		}
	}
	return ignored
}

func (r gitignoreRule) matches(rel string, name string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	if r.anchored {
		return r.matcher.Match(rel)
	}
	return r.matcher.Match(name)
}

func relativeToBase(baseRel string, fullRel string) string {
	normalized := filepath.ToSlash(fullRel)
	if baseRel == "" {
		return normalized
	}
	prefix := baseRel + "/"
	if !strings.HasPrefix(normalized, prefix) {
		return ""
	}
	return normalized[len(prefix):]
}
