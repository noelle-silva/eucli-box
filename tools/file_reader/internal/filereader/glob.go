package filereader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"eucli-box/tools/file_reader/internal/types"
)

type pathMatch struct {
	Display string
	IsDir   bool
	Size    int64
}

// globCollector 汇总一次 glob 的匹配结果与被跳过（不可读）的目录项数。
type globCollector struct {
	Results []pathMatch
	Skipped int
}

// collectGlobEntry 处理一个目录项：隐藏目录、隐藏文件与未匹配项直接略过，
// 不可读取的目录项计入跳过数并继续遍历。
func collectGlobEntry(ctx context.Context, path string, entry os.DirEntry, root string, showHidden bool, matcher *globMatcher, policy PathPolicy, collector *globCollector) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if path == root {
		return nil
	}
	if entry.IsDir() && shouldSkipWalkDir(entry.Name(), showHidden) {
		return filepath.SkipDir
	}
	if !entry.IsDir() && !showHidden && isHiddenName(entry.Name()) {
		return nil
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	if !matcher.Match(rel) {
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		collector.Skipped++
	} else {
		collector.Results = append(collector.Results, pathMatch{Display: displayPath(policy.baseDir, path), IsDir: entry.IsDir(), Size: info.Size()})
	}
	return nil
}

func runGlob(ctx context.Context, input types.ToolExecutionInput, config Config, policy PathPolicy) types.ToolExecutionOutput {
	pathArg, err := stringArgument(input, "path", false)
	if err != nil {
		return failure("parse glob request", err, nil)
	}
	pattern, err := stringArgument(input, "pattern", true)
	if err != nil {
		return failure("parse glob request", err, nil)
	}
	resolved, err := policy.ResolveExisting(pathArg)
	if err != nil {
		return failure("resolve glob path", err, nil)
	}
	metadata := baseMetadata("glob", resolved)
	metadata["pattern"] = pattern
	matcher, err := compileGlob(pattern)
	if err != nil {
		return failure("compile glob pattern", err, metadata)
	}
	showHidden, err := boolArgument(input, "showHidden", false)
	if err != nil {
		return failure("parse glob request", err, metadata)
	}
	maxOutput, err := effectiveMaxOutput(input, config)
	if err != nil {
		return failure("parse output limit", err, metadata)
	}
	collector := &globCollector{}
	root := resolved.Absolute
	info, err := os.Stat(root)
	if err != nil {
		return failure("stat glob path", err, metadata)
	}
	if !info.IsDir() {
		root = filepath.Dir(root)
	}
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			collector.Skipped++
		} else if err := collectGlobEntry(ctx, path, entry, root, showHidden, &matcher, policy, collector); err != nil {
			return err
		}
		return nil
	})
	if walkErr != nil {
		return failure("glob files", walkErr, metadata)
	}
	results := collector.Results
	sort.Slice(results, func(i, j int) bool {
		left := strings.ToLower(results[i].Display)
		right := strings.ToLower(results[j].Display)
		if left != right {
			return left < right
		}
		return results[i].Display < results[j].Display
	})
	truncated := false
	if len(results) > config.MaxSearchResults {
		results = results[:config.MaxSearchResults]
		truncated = true
	}
	var builder strings.Builder
	for index, item := range results {
		kind := "file"
		name := item.Display
		if item.IsDir {
			kind = "directory"
			name += "/"
		}
		fmt.Fprintf(&builder, "%d: %s\t%s\t%d\n", index+1, filepath.ToSlash(name), kind, item.Size)
	}
	facts := []resultFact{
		intFact("resultsCount", len(results)),
	}
	if collector.Skipped > 0 {
		facts = append(facts, intFact("skippedEntries", collector.Skipped))
	}
	facts = append(facts, boolFact("truncated", truncated))
	content, outputTruncated := composeContent(builder.String(), "glob", facts, maxOutput)
	metadata["resultsCount"] = len(results)
	metadata["skippedEntries"] = collector.Skipped
	metadata["truncated"] = truncated || outputTruncated
	metadata["maxSearchResults"] = config.MaxSearchResults
	return success(content, metadata)
}
