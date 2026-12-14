package filereader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"eucli-box/tools/file_reader/internal/types"
)

type pathMatch struct {
	Display string
	IsDir   bool
	Size    int64
}

// globCollector 并发安全地汇总一次 glob 的匹配结果与跳过数。
type globCollector struct {
	mu      sync.Mutex
	results []pathMatch
	skipped atomic.Int64
	scanned atomic.Int64
}

func (c *globCollector) add(item pathMatch) {
	c.mu.Lock()
	c.results = append(c.results, item)
	c.mu.Unlock()
}

func (c *globCollector) incSkipped() {
	c.skipped.Add(1)
}

func (c *globCollector) incScanned() {
	c.scanned.Add(1)
}

func (c *globCollector) snapshot() ([]pathMatch, int, int) {
	c.mu.Lock()
	results := append([]pathMatch(nil), c.results...)
	c.mu.Unlock()
	return results, int(c.skipped.Load()), int(c.scanned.Load())
}

type globRequest struct {
	pathArg        string
	pattern        string
	showHidden     bool
	includeIgnored bool
}

func parseGlobRequest(input types.ToolExecutionInput) (globRequest, error) {
	pathArg, err := stringArgument(input, "path", false)
	if err != nil {
		return globRequest{}, err
	}
	pattern, err := stringArgument(input, "pattern", true)
	if err != nil {
		return globRequest{}, err
	}
	showHidden, err := boolArgument(input, "showHidden", false)
	if err != nil {
		return globRequest{}, err
	}
	includeIgnored, err := boolArgument(input, "includeIgnored", false)
	if err != nil {
		return globRequest{}, err
	}
	return globRequest{
		pathArg:        pathArg,
		pattern:        pattern,
		showHidden:     showHidden,
		includeIgnored: includeIgnored,
	}, nil
}

func runGlob(ctx context.Context, input types.ToolExecutionInput, config Config, policy PathPolicy) types.ToolExecutionOutput {
	req, err := parseGlobRequest(input)
	if err != nil {
		return failure("parse glob request", err, nil)
	}
	resolved, err := policy.ResolveExisting(req.pathArg)
	if err != nil {
		return failure("resolve glob path", err, nil)
	}
	metadata := baseMetadata("glob", resolved)
	metadata["pattern"] = req.pattern
	metadata["includeIgnored"] = req.includeIgnored

	matcher, err := compileGlob(req.pattern)
	if err != nil {
		return failure("compile glob pattern", err, metadata)
	}
	maxOutput, err := effectiveMaxOutput(input, config)
	if err != nil {
		return failure("parse output limit", err, metadata)
	}
	timeoutMs, err := effectiveSearchTimeoutMs(input, config)
	if err != nil {
		return failure("parse search timeout", err, metadata)
	}

	root := resolved.Absolute
	info, err := os.Stat(root)
	if err != nil {
		return failure("stat glob path", err, metadata)
	}
	if !info.IsDir() {
		root = filepath.Dir(root)
	}

	collector := &globCollector{}
	searchCtx, cancel := searchContext(ctx, timeoutMs)
	defer cancel()

	recordEntry := func(absPath string, relPath string, entry os.DirEntry) {
		collector.incScanned()
		if !matcher.Match(relPath) {
			return
		}
		entryInfo, infoErr := entry.Info()
		if infoErr != nil {
			collector.incSkipped()
			return
		}
		collector.add(pathMatch{
			Display: displayPath(policy.baseDir, absPath),
			IsDir:   entry.IsDir(),
			Size:    entryInfo.Size(),
		})
	}

	stats := walkSearchTree(searchCtx, walkOptions{
		Root:           root,
		ShowHidden:     req.showHidden,
		IncludeIgnored: req.includeIgnored,
		OnReadDirError: collector.incSkipped,
		OnDir:          recordEntry,
		OnFile: func(_ []byte, absPath string, relPath string, entry os.DirEntry) {
			recordEntry(absPath, relPath, entry)
		},
	})
	if ctx.Err() != nil {
		return failure("glob files", ctx.Err(), metadata)
	}
	timedOut := searchCtx.Err() == context.DeadlineExceeded
	return buildGlobOutput(collector, stats, config, maxOutput, timeoutMs, timedOut, metadata)
}

func buildGlobOutput(collector *globCollector, stats walkStats, config Config, maxOutput int, timeoutMs int64, timedOut bool, metadata map[string]any) types.ToolExecutionOutput {
	results, skipped, scanned := collector.snapshot()
	sort.Slice(results, func(i, j int) bool {
		left := strings.ToLower(results[i].Display)
		right := strings.ToLower(results[j].Display)
		if left != right {
			return left < right
		}
		return results[i].Display < results[j].Display
	})
	truncated := timedOut
	if len(results) > config.MaxSearchResults {
		results = results[:config.MaxSearchResults]
		truncated = true
	}

	var builder strings.Builder
	if timedOut {
		fmt.Fprintf(&builder, "%s\n", formatSearchTimeoutWarning("glob", timeoutMs, scanned))
	}
	for index, item := range results {
		kind := "file"
		name := item.Display
		if item.IsDir {
			kind = "directory"
			name += "/"
		}
		fmt.Fprintf(&builder, "%d: %s\t%s\t%d\n", index+1, filepath.ToSlash(name), kind, item.Size)
	}

	facts := buildGlobFacts(len(results), skipped, stats.SkippedIgnoredDirs, scanned, timeoutMs, timedOut, truncated)
	content, outputTruncated := composeContent(builder.String(), "glob", facts, maxOutput)
	metadata["resultsCount"] = len(results)
	metadata["skippedEntries"] = skipped
	metadata["skippedIgnoredDirs"] = stats.SkippedIgnoredDirs
	metadata["scannedEntries"] = scanned
	metadata["searchTimeoutMs"] = timeoutMs
	metadata["timedOut"] = timedOut
	metadata["truncated"] = truncated || outputTruncated
	metadata["maxSearchResults"] = config.MaxSearchResults
	if timedOut {
		metadata["timeoutReason"] = searchTimeoutProtectionReason
	}
	return success(content, metadata)
}

func buildGlobFacts(resultsCount int, skippedEntries int, skippedIgnoredDirs int, scannedEntries int, timeoutMs int64, timedOut bool, truncated bool) []resultFact {
	facts := []resultFact{
		intFact("resultsCount", resultsCount),
	}
	if skippedEntries > 0 {
		facts = append(facts, intFact("skippedEntries", skippedEntries))
	}
	if skippedIgnoredDirs > 0 {
		facts = append(facts, intFact("skippedIgnoredDirs", skippedIgnoredDirs))
	}
	if timedOut {
		facts = append(facts,
			boolFact("timedOut", true),
			int64Fact("searchTimeoutMs", timeoutMs),
			intFact("scannedEntries", scannedEntries),
		)
	}
	facts = append(facts, boolFact("truncated", truncated))
	return facts
}
