package filereader

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"eucli-box/tools/file_reader/internal/types"
)

const searchTimeoutProtectionReason = "search_timeout_protection"

type grepMatch struct {
	Path string
	Line int
	Text string
}

type grepCollector struct {
	mu        sync.Mutex
	matches   []grepMatch
	max       int
	truncated atomic.Bool
	skipped   atomic.Int64
	scanned   atomic.Int64
}

func (c *grepCollector) Add(match grepMatch) bool {
	if c.truncated.Load() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.matches) >= c.max {
		c.truncated.Store(true)
		return false
	}
	c.matches = append(c.matches, match)
	return true
}

func (c *grepCollector) IsTruncated() bool {
	return c.truncated.Load()
}

func (c *grepCollector) IncSkipped() {
	c.skipped.Add(1)
}

func (c *grepCollector) IncScanned() {
	c.scanned.Add(1)
}

func (c *grepCollector) snapshot() ([]grepMatch, bool, int, int) {
	c.mu.Lock()
	matches := append([]grepMatch(nil), c.matches...)
	c.mu.Unlock()
	return matches, c.truncated.Load(), int(c.skipped.Load()), int(c.scanned.Load())
}

type grepRequest struct {
	pathArg        string
	query          string
	include        string
	ignoreCase     bool
	showHidden     bool
	includeIgnored bool
}

func parseGrepRequest(input types.ToolExecutionInput) (grepRequest, error) {
	pathArg, err := stringArgument(input, "path", false)
	if err != nil {
		return grepRequest{}, err
	}
	query, err := stringArgument(input, "query", true)
	if err != nil {
		return grepRequest{}, err
	}
	include, err := stringArgument(input, "include", false)
	if err != nil {
		return grepRequest{}, err
	}
	ignoreCase, err := boolArgument(input, "ignoreCase", false)
	if err != nil {
		return grepRequest{}, err
	}
	showHidden, err := boolArgument(input, "showHidden", false)
	if err != nil {
		return grepRequest{}, err
	}
	includeIgnored, err := boolArgument(input, "includeIgnored", false)
	if err != nil {
		return grepRequest{}, err
	}
	return grepRequest{
		pathArg:        pathArg,
		query:          query,
		include:        include,
		ignoreCase:     ignoreCase,
		showHidden:     showHidden,
		includeIgnored: includeIgnored,
	}, nil
}

func runGrep(ctx context.Context, input types.ToolExecutionInput, config Config, policy PathPolicy) types.ToolExecutionOutput {
	req, err := parseGrepRequest(input)
	if err != nil {
		return failure("parse grep request", err, nil)
	}
	resolved, err := policy.ResolveExisting(req.pathArg)
	if err != nil {
		return failure("resolve grep path", err, nil)
	}
	metadata := baseMetadata("grep", resolved)
	metadata["query"] = req.query
	metadata["include"] = req.include
	metadata["includeIgnored"] = req.includeIgnored

	pattern := req.query
	if req.ignoreCase {
		pattern = "(?i)" + pattern
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return failure("compile grep query", err, metadata)
	}
	includeMatcher, err := compileOptionalInclude(req.include)
	if err != nil {
		return failure("compile grep include", err, metadata)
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
		return failure("stat grep path", err, metadata)
	}

	collector := &grepCollector{max: config.MaxSearchResults}
	searchCtx, cancel := searchContext(ctx, timeoutMs)
	defer cancel()

	var stats walkStats
	if !info.IsDir() {
		grepSingleFile(searchCtx, root, includeMatcher, compiled, config, policy, collector)
	} else {
		stats = walkSearchTree(searchCtx, walkOptions{
			Root:           root,
			ShowHidden:     req.showHidden,
			IncludeIgnored: req.includeIgnored,
			ShouldStop:     collector.IsTruncated,
			OnReadDirError: collector.IncSkipped,
			OnFile: func(probeBuf []byte, absPath string, relPath string, entry os.DirEntry) {
				if includeMatcher != nil && !includeMatcher.MatchFilter(relPath) {
					return
				}
				scanGrepTarget(searchCtx, absPath, entry, config, policy, compiled, probeBuf, collector)
			},
		})
	}
	if ctx.Err() != nil {
		return failure("grep files", ctx.Err(), metadata)
	}
	timedOut := searchCtx.Err() == context.DeadlineExceeded
	return buildGrepOutput(collector, stats, config, maxOutput, timeoutMs, timedOut, metadata)
}

func compileOptionalInclude(include string) (*globMatcher, error) {
	if strings.TrimSpace(include) == "" {
		return nil, nil
	}
	matcher, err := compileGlob(include)
	if err != nil {
		return nil, err
	}
	return &matcher, nil
}

func grepSingleFile(ctx context.Context, root string, includeMatcher *globMatcher, compiled *regexp.Regexp, config Config, policy PathPolicy, collector *grepCollector) {
	rel := filepath.Base(root)
	if includeMatcher != nil && !includeMatcher.MatchFilter(rel) {
		return
	}
	probeBuf := make([]byte, binaryProbeBytes)
	scanGrepTarget(ctx, root, nil, config, policy, compiled, probeBuf, collector)
}

func buildGrepOutput(collector *grepCollector, stats walkStats, config Config, maxOutput int, timeoutMs int64, timedOut bool, metadata map[string]any) types.ToolExecutionOutput {
	matches, truncated, skipped, scanned := collector.snapshot()
	sortGrepMatches(matches)

	lineTruncated := false
	var builder strings.Builder
	if timedOut {
		fmt.Fprintf(&builder, "%s\n", formatSearchTimeoutWarning("grep", timeoutMs, scanned))
	}
	for index, match := range matches {
		line, cut := truncateLine(match.Text, config.MaxLineChars)
		if cut {
			lineTruncated = true
		}
		fmt.Fprintf(&builder, "%d: %s:%d: %s\n", index+1, filepath.ToSlash(match.Path), match.Line, line)
	}

	effectiveTruncated := truncated || timedOut
	facts := buildGrepFacts(len(matches), skipped, stats.SkippedIgnoredDirs, scanned, timeoutMs, timedOut, effectiveTruncated)
	content, outputTruncated := composeContent(builder.String(), "grep", facts, maxOutput)

	metadata["resultsCount"] = len(matches)
	metadata["skippedFiles"] = skipped
	metadata["skippedIgnoredDirs"] = stats.SkippedIgnoredDirs
	metadata["scannedFiles"] = scanned
	metadata["searchTimeoutMs"] = timeoutMs
	metadata["timedOut"] = timedOut
	metadata["truncated"] = effectiveTruncated || outputTruncated
	metadata["maxSearchResults"] = config.MaxSearchResults
	if timedOut {
		metadata["timeoutReason"] = searchTimeoutProtectionReason
	}
	if lineTruncated {
		metadata["lineTruncated"] = true
	}
	return success(content, metadata)
}

func sortGrepMatches(matches []grepMatch) {
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Path != matches[j].Path {
			left := strings.ToLower(matches[i].Path)
			right := strings.ToLower(matches[j].Path)
			if left != right {
				return left < right
			}
			return matches[i].Path < matches[j].Path
		}
		return matches[i].Line < matches[j].Line
	})
}

func buildGrepFacts(resultsCount int, skippedFiles int, skippedIgnoredDirs int, scannedFiles int, timeoutMs int64, timedOut bool, truncated bool) []resultFact {
	facts := []resultFact{
		intFact("resultsCount", resultsCount),
	}
	if skippedFiles > 0 {
		facts = append(facts, intFact("skippedFiles", skippedFiles))
	}
	if skippedIgnoredDirs > 0 {
		facts = append(facts, intFact("skippedIgnoredDirs", skippedIgnoredDirs))
	}
	if timedOut {
		facts = append(facts,
			boolFact("timedOut", true),
			int64Fact("searchTimeoutMs", timeoutMs),
			intFact("scannedFiles", scannedFiles),
		)
	}
	facts = append(facts, boolFact("truncated", truncated))
	return facts
}

func formatSearchTimeoutWarning(action string, timeoutMs int64, scanned int) string {
	return fmt.Sprintf(
		"[file_reader warning] %s stopped after reaching searchTimeoutMs (%dms) protection limit; returning partial results after scanning %d entries. Narrow path/include or adjust searchTimeoutMs to continue.",
		action, timeoutMs, scanned,
	)
}
