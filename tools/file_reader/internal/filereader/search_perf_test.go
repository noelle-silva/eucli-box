package filereader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"eucli-box/tools/file_reader/internal/types"
)

func TestGrepDefaultIgnoresHeavyDirsAndIncludeIgnoredForcesFullScan(t *testing.T) {
	root := t.TempDir()
	heavyDirs := []string{
		"node_modules",
		"build",
		"dist",
		"target",
		"vendor",
		"deps",
		"build-cache",
		"quick-build",
		"__pycache__",
		"venv",
		"Pods",
		"coverage",
	}
	for _, dir := range heavyDirs {
		writeTestFile(t, filepath.Join(root, dir, "nested", "hit.txt"), "needle-token\n")
	}
	writeTestFile(t, filepath.Join(root, "src", "app.go"), "needle-token\n")
	writeTestFile(t, filepath.Join(root, "pkg", "core.go"), "needle-token\n")

	defaultOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle-token",
	}))
	if defaultOut.Status != types.ToolStatusSuccess {
		t.Fatalf("default status = %s, error = %s", defaultOut.Status, defaultOut.Error)
	}
	if defaultOut.Metadata["resultsCount"] != 2 {
		t.Fatalf("default resultsCount = %#v, want 2 (content=%q)", defaultOut.Metadata["resultsCount"], defaultOut.Content)
	}
	if !strings.Contains(defaultOut.Content, "src/app.go") || !strings.Contains(defaultOut.Content, "pkg/core.go") {
		t.Fatalf("default output missing src/pkg hits: %q", defaultOut.Content)
	}
	skippedDirs, _ := defaultOut.Metadata["skippedIgnoredDirs"].(int)
	if skippedDirs != len(heavyDirs) {
		t.Fatalf("skippedIgnoredDirs = %#v, want %d", defaultOut.Metadata["skippedIgnoredDirs"], len(heavyDirs))
	}
	if !strings.Contains(lastEnvelopeLine(defaultOut.Content), fmt.Sprintf("skippedIgnoredDirs=%d", len(heavyDirs))) {
		t.Fatalf("envelope missing skippedIgnoredDirs: %q", lastEnvelopeLine(defaultOut.Content))
	}

	forcedOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "grep",
		"path":           ".",
		"query":          "needle-token",
		"includeIgnored": true,
	}))
	if forcedOut.Status != types.ToolStatusSuccess {
		t.Fatalf("forced status = %s, error = %s", forcedOut.Status, forcedOut.Error)
	}
	wantForced := len(heavyDirs) + 2
	if forcedOut.Metadata["resultsCount"] != wantForced {
		t.Fatalf("forced resultsCount = %#v, want %d", forcedOut.Metadata["resultsCount"], wantForced)
	}
	if forcedSkipped, _ := forcedOut.Metadata["skippedIgnoredDirs"].(int); forcedSkipped != 0 {
		t.Fatalf("forced skippedIgnoredDirs = %d, want 0", forcedSkipped)
	}
}

func TestGrepRespectsGitignoreAndAllowsForceScanOverride(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ".gitignore"), strings.Join([]string{
		"# comment line",
		"generated/",
		"*.gen.txt",
		"logs/*",
		"!logs/keep.txt",
		"/rootonly.txt",
	}, "\n")+"\n")
	writeTestFile(t, filepath.Join(root, "generated", "a.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "src", "foo.gen.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "src", "rootonly.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "rootonly.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "logs", "drop.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "logs", "keep.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "sub", ".gitignore"), "tmp_out/\n")
	writeTestFile(t, filepath.Join(root, "sub", "tmp_out", "b.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "sub", "real.txt"), "needle\n")

	defaultOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle",
	}))
	if defaultOut.Status != types.ToolStatusSuccess {
		t.Fatalf("default status = %s, error = %s", defaultOut.Status, defaultOut.Error)
	}
	for _, mustHave := range []string{"src/rootonly.txt", "logs/keep.txt", "sub/real.txt"} {
		if !strings.Contains(defaultOut.Content, mustHave) {
			t.Fatalf("expected %q in default output, got %q", mustHave, defaultOut.Content)
		}
	}
	for _, mustSkip := range []string{"generated/a.txt", "src/foo.gen.txt", "logs/drop.txt", "sub/tmp_out/b.txt", ": rootonly.txt:"} {
		if strings.Contains(defaultOut.Content, mustSkip) {
			t.Fatalf("expected %q to be ignored by .gitignore, got %q", mustSkip, defaultOut.Content)
		}
	}

	forcedOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "grep",
		"path":           ".",
		"query":          "needle",
		"includeIgnored": true,
	}))
	if forcedOut.Status != types.ToolStatusSuccess {
		t.Fatalf("forced status = %s, error = %s", forcedOut.Status, forcedOut.Error)
	}
	for _, mustHave := range []string{"generated/a.txt", "src/foo.gen.txt", "logs/drop.txt", "sub/tmp_out/b.txt", "rootonly.txt"} {
		if !strings.Contains(forcedOut.Content, mustHave) {
			t.Fatalf("expected %q in includeIgnored=true output, got %q", mustHave, forcedOut.Content)
		}
	}
}

func TestGrepSearchesExplicitIgnoredRootWithoutFlag(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "needle\n")

	output := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   filepath.Join("node_modules", "pkg"),
		"query":  "needle",
	}))
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", output.Status, output.Error)
	}
	if !strings.Contains(output.Content, "node_modules/pkg/index.js") {
		t.Fatalf("explicitly targeted ignored root should still be searched, got %q", output.Content)
	}
}

func TestIncludeIgnoredStaysOrthogonalToShowHidden(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ".secret", "hidden.txt"), "needle\n")
	writeTestFile(t, filepath.Join(root, "node_modules", "visible.txt"), "needle\n")

	out := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "grep",
		"path":           ".",
		"query":          "needle",
		"includeIgnored": true,
	}))
	if out.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", out.Status, out.Error)
	}
	if !strings.Contains(out.Content, "node_modules/visible.txt") {
		t.Fatalf("expected node_modules/visible.txt, got %q", out.Content)
	}
	if strings.Contains(out.Content, ".secret/hidden.txt") {
		t.Fatalf("includeIgnored=true should not expose hidden dir without showHidden=true: %q", out.Content)
	}

	both := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "grep",
		"path":           ".",
		"query":          "needle",
		"includeIgnored": true,
		"showHidden":     true,
	}))
	if both.Status != types.ToolStatusSuccess {
		t.Fatalf("both status = %s, error = %s", both.Status, both.Error)
	}
	if !strings.Contains(both.Content, ".secret/hidden.txt") || !strings.Contains(both.Content, "node_modules/visible.txt") {
		t.Fatalf("expected both hidden and ignored hits, got %q", both.Content)
	}
}

func TestGlobRespectsDefaultIgnoreAndIncludeIgnored(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "node_modules", "lib", "a.go"), "package lib\n")
	writeTestFile(t, filepath.Join(root, "src", "b.go"), "package src\n")

	defaultOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action":  "glob",
		"path":    ".",
		"pattern": "**/*.go",
	}))
	if defaultOut.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", defaultOut.Status, defaultOut.Error)
	}
	if strings.Contains(defaultOut.Content, "node_modules/lib/a.go") || !strings.Contains(defaultOut.Content, "src/b.go") {
		t.Fatalf("default glob output = %q", defaultOut.Content)
	}
	if skipped, _ := defaultOut.Metadata["skippedIgnoredDirs"].(int); skipped != 1 {
		t.Fatalf("glob skippedIgnoredDirs = %#v, want 1", defaultOut.Metadata["skippedIgnoredDirs"])
	}

	forcedOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "glob",
		"path":           ".",
		"pattern":        "**/*.go",
		"includeIgnored": true,
	}))
	if forcedOut.Status != types.ToolStatusSuccess {
		t.Fatalf("forced status = %s, error = %s", forcedOut.Status, forcedOut.Error)
	}
	if !strings.Contains(forcedOut.Content, "node_modules/lib/a.go") || !strings.Contains(forcedOut.Content, "src/b.go") {
		t.Fatalf("forced glob output = %q", forcedOut.Content)
	}
}

func TestSearchTimeoutConfigDefaultOverrideAndValidation(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "a.txt"), "needle\n")

	// Default config is 3 minutes (180000 ms).
	cfg, err := loadConfig(toolInput(root, map[string]any{"action": "grep", "query": "needle"}))
	if err != nil {
		t.Fatalf("loadConfig default failed: %v", err)
	}
	if cfg.SearchTimeoutMs != 180000 {
		t.Fatalf("default SearchTimeoutMs = %d, want 180000", cfg.SearchTimeoutMs)
	}

	// User config can customize searchTimeoutMs (e.g. 5 minutes).
	customInput := toolInput(root, map[string]any{"action": "grep", "query": "needle"})
	customInput.UserConfig = map[string]any{"searchTimeoutMs": 300000}
	cfg, err = loadConfig(customInput)
	if err != nil {
		t.Fatalf("loadConfig custom failed: %v", err)
	}
	if cfg.SearchTimeoutMs != 300000 {
		t.Fatalf("custom SearchTimeoutMs = %d, want 300000", cfg.SearchTimeoutMs)
	}

	// Non-positive config value is rejected.
	badCfgInput := toolInput(root, map[string]any{"action": "grep", "query": "needle"})
	badCfgInput.UserConfig = map[string]any{"searchTimeoutMs": 0}
	if out := Execute(context.Background(), badCfgInput); out.Status != types.ToolStatusFailed {
		t.Fatalf("expected zero searchTimeoutMs config to fail, got %s", out.Status)
	}

	// Passing searchTimeoutMs as a call argument is rejected as configuration-only.
	argOverride := toolInput(root, map[string]any{
		"action":          "grep",
		"path":            ".",
		"query":           "needle",
		"searchTimeoutMs": 60000,
	})
	if out := Execute(context.Background(), argOverride); out.Status != types.ToolStatusFailed || !strings.Contains(out.Error, "configuration-only") {
		t.Fatalf("expected configuration-only failure, got status=%s err=%q", out.Status, out.Error)
	}

	// Passing non-positive timeoutMs argument is rejected.
	badTimeoutArg := toolInput(root, map[string]any{
		"action":    "grep",
		"path":      ".",
		"query":     "needle",
		"timeoutMs": 0,
	})
	if out := Execute(context.Background(), badTimeoutArg); out.Status != types.ToolStatusFailed {
		t.Fatalf("expected timeoutMs=0 to fail, got %s", out.Status)
	}

	// Per-call timeoutMs cannot exceed user-configured searchTimeoutMs ceiling.
	clampedInput := toolInput(root, map[string]any{
		"action":    "grep",
		"path":      ".",
		"query":     "needle",
		"timeoutMs": 999999,
	})
	clampedInput.UserConfig = map[string]any{"searchTimeoutMs": 120000}
	out := Execute(context.Background(), clampedInput)
	if out.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", out.Status, out.Error)
	}
	if out.Metadata["searchTimeoutMs"] != int64(120000) {
		t.Fatalf("clamped searchTimeoutMs = %#v, want 120000", out.Metadata["searchTimeoutMs"])
	}
}

func TestGrepGracefulTimeoutReturnsPartialResultAndProtectionNotice(t *testing.T) {
	root := t.TempDir()
	// Populate enough files so a 1ms timeout triggers mid-scan.
	for dirIndex := 0; dirIndex < 25; dirIndex++ {
		for fileIndex := 0; fileIndex < 40; fileIndex++ {
			name := filepath.Join(root, fmt.Sprintf("dir_%02d", dirIndex), fmt.Sprintf("file_%02d.txt", fileIndex))
			body := "ordinary line\n"
			if dirIndex == 0 && fileIndex == 0 {
				body = "needle-early\n"
			}
			writeTestFile(t, name, body)
		}
	}

	input := toolInput(root, map[string]any{
		"action":    "grep",
		"path":      ".",
		"query":     "needle-early",
		"timeoutMs": 1,
	})
	output := Execute(context.Background(), input)
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("expected graceful partial success on timeout, got status=%s err=%q", output.Status, output.Error)
	}
	if output.Metadata["timedOut"] != true {
		t.Fatalf("expected metadata timedOut=true, got %#v", output.Metadata)
	}
	if output.Metadata["truncated"] != true {
		t.Fatalf("expected metadata truncated=true on timeout, got %#v", output.Metadata)
	}
	if output.Metadata["timeoutReason"] != "search_timeout_protection" {
		t.Fatalf("expected metadata timeoutReason=search_timeout_protection, got %#v", output.Metadata["timeoutReason"])
	}
	if !strings.Contains(output.Content, "[file_reader warning]") {
		t.Fatalf("expected protection warning banner in content, got %q", output.Content)
	}
	envelope := lastEnvelopeLine(output.Content)
	for _, want := range []string{"timedOut=true", "searchTimeoutMs=1", "truncated=true"} {
		if !strings.Contains(envelope, want) {
			t.Fatalf("envelope %q missing %q", envelope, want)
		}
	}
}

func TestGlobGracefulTimeoutReturnsPartialResult(t *testing.T) {
	root := t.TempDir()
	for dirIndex := 0; dirIndex < 30; dirIndex++ {
		for fileIndex := 0; fileIndex < 40; fileIndex++ {
			writeTestFile(t, filepath.Join(root, fmt.Sprintf("d_%02d", dirIndex), fmt.Sprintf("f_%02d.txt", fileIndex)), "x\n")
		}
	}

	output := Execute(context.Background(), toolInput(root, map[string]any{
		"action":    "glob",
		"path":      ".",
		"pattern":   "**/*.txt",
		"timeoutMs": 1,
	}))
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("expected graceful partial success on glob timeout, got status=%s err=%q", output.Status, output.Error)
	}
	if output.Metadata["timedOut"] != true || output.Metadata["truncated"] != true {
		t.Fatalf("expected timedOut & truncated on glob timeout, got %#v", output.Metadata)
	}
	if !strings.Contains(output.Content, "[file_reader warning]") {
		t.Fatalf("expected warning banner on glob timeout, got %q", output.Content)
	}
}

func TestGrepExternalCancellationStillFails(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "a.txt"), "needle\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	output := Execute(ctx, toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle",
	}))
	if output.Status != types.ToolStatusFailed {
		t.Fatalf("external cancellation must fail, got status=%s content=%q", output.Status, output.Content)
	}
}

func TestGrepBinaryEarlyAndLateNullBytesAndEncodings(t *testing.T) {
	root := t.TempDir()

	// Early NUL byte (within 8KB header probe).
	earlyBin := append([]byte{0x89, 'P', 'N', 'G', 0x00}, []byte("needle\n")...)
	writeTestFileBytes(t, filepath.Join(root, "early.bin"), earlyBin)

	// Late NUL byte (past 8KB header probe, still must be rejected as binary).
	lateBin := bytes.Repeat([]byte("a"), 16*1024)
	lateBin = append(lateBin, 0x00)
	lateBin = append(lateBin, []byte("needle\n")...)
	writeTestFileBytes(t, filepath.Join(root, "late.bin"), lateBin)

	// Empty file (must not crash or count as skipped).
	writeTestFileBytes(t, filepath.Join(root, "empty.txt"), nil)

	// UTF-8 BOM.
	writeTestFileBytes(t, filepath.Join(root, "utf8bom.txt"), append([]byte{0xEF, 0xBB, 0xBF}, []byte("first\nneedle-bom\n")...))

	// UTF-16 LE BOM.
	writeTestFileBytes(t, filepath.Join(root, "utf16le.txt"), utf16LEBytes("line1\nneedle-le\n"))

	// UTF-16 BE BOM.
	units := utf16.Encode([]rune("line1\nneedle-be\n"))
	utf16BE := []byte{0xFE, 0xFF}
	for _, u := range units {
		utf16BE = append(utf16BE, byte(u>>8), byte(u))
	}
	writeTestFileBytes(t, filepath.Join(root, "utf16be.txt"), utf16BE)

	// Invalid UTF-8 (no NUL byte) still searchable.
	writeTestFileBytes(t, filepath.Join(root, "gbk.txt"), []byte{0xC4, 0xE3, ' ', 'n', 'e', 'e', 'd', 'l', 'e', '-', 'g', 'b', 'k', '\n'})

	output := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle",
	}))
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", output.Status, output.Error)
	}
	for _, want := range []string{"utf8bom.txt:2: needle-bom", "utf16le.txt:2: needle-le", "utf16be.txt:2: needle-be", "gbk.txt:1:"} {
		if !strings.Contains(output.Content, want) {
			t.Fatalf("missing expected match %q in %q", want, output.Content)
		}
	}
	for _, forbidden := range []string{"early.bin", "late.bin"} {
		if strings.Contains(output.Content, forbidden) {
			t.Fatalf("binary file %q must not match: %q", forbidden, output.Content)
		}
	}
	if output.Metadata["skippedFiles"] != 2 {
		t.Fatalf("skippedFiles = %#v, want 2 (early.bin + late.bin)", output.Metadata["skippedFiles"])
	}
}

func TestGrepLineEndingsAnchorsAndCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	// Mix LF, CRLF, bare CR, empty lines, and multibyte characters.
	writeTestFileBytes(t, filepath.Join(root, "lf.txt"), []byte("alpha\nEXACT\n中文行\n"))
	writeTestFileBytes(t, filepath.Join(root, "crlf.txt"), []byte("alpha\r\nEXACT\r\nbeta"))
	writeTestFileBytes(t, filepath.Join(root, "cr.txt"), []byte("one\r\rEXACT\r"))

	anchored := Execute(context.Background(), toolInput(root, map[string]any{
		"action":     "grep",
		"path":       ".",
		"query":      "^exact$",
		"ignoreCase": true,
	}))
	if anchored.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", anchored.Status, anchored.Error)
	}
	for _, want := range []string{"cr.txt:3: EXACT", "crlf.txt:2: EXACT", "lf.txt:2: EXACT"} {
		if !strings.Contains(anchored.Content, want) {
			t.Fatalf("missing anchored match %q in %q", want, anchored.Content)
		}
	}
	if anchored.Metadata["resultsCount"] != 3 {
		t.Fatalf("resultsCount = %#v, want 3", anchored.Metadata["resultsCount"])
	}
}

func TestGrepJunctionCycleDoesNotLoop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows junction test")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	writeTestFile(t, filepath.Join(sub, "ok.txt"), "needle\n")
	loopPath := filepath.Join(sub, "loop")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", loopPath, root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	defer func() {
		_ = exec.Command("cmd", "/c", "rmdir", loopPath).Run()
	}()

	start := time.Now()
	output := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle",
	}))
	if time.Since(start) > 5*time.Second {
		t.Fatalf("junction cycle took too long: %v", time.Since(start))
	}
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s", output.Status, output.Error)
	}
	if !strings.Contains(output.Content, "sub/ok.txt") {
		t.Fatalf("expected sub/ok.txt, got %q", output.Content)
	}
}

func TestGlobAdversarialMultipleDoubleStarCompletesFast(t *testing.T) {
	matcher, err := compileGlob("**/**/**/**/**/**/**/**/nope.go")
	if err != nil {
		t.Fatalf("compileGlob error: %v", err)
	}
	deepPath := strings.Repeat("a/", 28) + "file.txt"
	start := time.Now()
	if matcher.Match(deepPath) {
		t.Fatalf("unexpected match")
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("adversarial glob took %v (exponential backtracking detected)", elapsed)
	}
}

func TestGrepParallelDeterminismAndTruncationLimit(t *testing.T) {
	root := t.TempDir()
	for d := 0; d < 20; d++ {
		for f := 0; f < 15; f++ {
			writeTestFile(t, filepath.Join(root, fmt.Sprintf("p_%02d", d), fmt.Sprintf("f_%02d.txt", f)), "match-line\n")
		}
	}

	// Deterministic full scan across multiple iterations.
	var firstContent string
	for run := 0; run < 3; run++ {
		input := toolInput(root, map[string]any{
			"action": "grep",
			"path":   ".",
			"query":  "match-line",
		})
		input.DefaultConfig["maxSearchResults"] = 500
		out := Execute(context.Background(), input)
		if out.Status != types.ToolStatusSuccess {
			t.Fatalf("run %d status = %s, err = %s", run, out.Status, out.Error)
		}
		if out.Metadata["resultsCount"] != 300 || out.Metadata["truncated"] != false {
			t.Fatalf("run %d metadata = %#v", run, out.Metadata)
		}
		if run == 0 {
			firstContent = out.Content
		} else if out.Content != firstContent {
			t.Fatalf("run %d output differed from run 0 (non-deterministic ordering)", run)
		}
	}

	// Truncation under concurrency never exceeds MaxSearchResults.
	truncInput := toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "match-line",
	})
	truncInput.DefaultConfig["maxSearchResults"] = 25
	truncOut := Execute(context.Background(), truncInput)
	if truncOut.Status != types.ToolStatusSuccess {
		t.Fatalf("trunc status = %s, err = %s", truncOut.Status, truncOut.Error)
	}
	if truncOut.Metadata["resultsCount"] != 25 || truncOut.Metadata["truncated"] != true {
		t.Fatalf("trunc metadata = %#v, want count=25 truncated=true", truncOut.Metadata)
	}
}

func TestToolManifestDeclaresSearchTimeoutAndIncludeIgnored(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "tool.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read tool.json: %v", err)
	}
	var manifest struct {
		Version          string         `json:"version"`
		DefaultConfig    map[string]any `json:"defaultConfig"`
		UserConfigSchema struct {
			Properties map[string]any `json:"properties"`
		} `json:"userConfigSchema"`
		InputSchema struct {
			Properties map[string]any `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("unmarshal tool.json: %v", err)
	}
	if got, ok := manifest.DefaultConfig["searchTimeoutMs"].(float64); !ok || int64(got) != 180000 {
		t.Fatalf("tool.json defaultConfig.searchTimeoutMs = %#v, want 180000", manifest.DefaultConfig["searchTimeoutMs"])
	}
	if _, ok := manifest.UserConfigSchema.Properties["searchTimeoutMs"]; !ok {
		t.Fatalf("tool.json userConfigSchema missing searchTimeoutMs")
	}
	if _, ok := manifest.InputSchema.Properties["includeIgnored"]; !ok {
		t.Fatalf("tool.json inputSchema missing includeIgnored")
	}
	if _, ok := manifest.InputSchema.Properties["timeoutMs"]; !ok {
		t.Fatalf("tool.json inputSchema missing timeoutMs")
	}
}

// TestGrepPerformanceGateForceScanLargeMixedTree verifies that even when
// force-scanning (includeIgnored=true) a large tree dominated by heavy binary
// artifacts and nested text files, binary header sniffing + zero per-file
// EvalSymlinks + zero wasted SHA-256 + parallel workers complete rapidly.
func TestGrepPerformanceGateForceScanLargeMixedTree(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping performance gate in -short mode")
	}
	root := t.TempDir()

	// 150 x 1 MB binary artifacts (~150 MB total) inside ignored heavy dirs.
	binPayload := make([]byte, 1024*1024)
	copy(binPayload[:8], []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01, 0x02, 0x03})
	for i := 0; i < 150; i++ {
		dir := "target"
		if i%2 == 0 {
			dir = "node_modules"
		}
		p := filepath.Join(root, dir, fmt.Sprintf("pkg_%02d", i%10), fmt.Sprintf("blob_%03d.rlib", i))
		writeTestFileBytes(t, p, binPayload)
	}

	// 1,500 nested text files across realistic subdirectories.
	textPayload := []byte("package demo\nfunc sample() string { return \"ordinary\" }\n")
	for d := 0; d < 30; d++ {
		for f := 0; f < 50; f++ {
			p := filepath.Join(root, "src", fmt.Sprintf("mod_%02d", d), fmt.Sprintf("file_%02d.go", f))
			writeTestFileBytes(t, p, textPayload)
		}
	}
	writeTestFile(t, filepath.Join(root, "node_modules", "pkg_00", "found.txt"), "needle-in-forced-dir\n")

	// Warm OS metadata slightly with one default scan, then measure both default and forced scans.
	defaultStart := time.Now()
	defaultOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action": "grep",
		"path":   ".",
		"query":  "needle-in-forced-dir",
	}))
	defaultDur := time.Since(defaultStart)
	if defaultOut.Status != types.ToolStatusSuccess {
		t.Fatalf("default status = %s, err = %s", defaultOut.Status, defaultOut.Error)
	}
	if defaultOut.Metadata["resultsCount"] != 0 {
		t.Fatalf("default resultsCount = %#v, want 0", defaultOut.Metadata["resultsCount"])
	}

	forcedStart := time.Now()
	forcedOut := Execute(context.Background(), toolInput(root, map[string]any{
		"action":         "grep",
		"path":           ".",
		"query":          "needle-in-forced-dir",
		"includeIgnored": true,
	}))
	forcedDur := time.Since(forcedStart)
	if forcedOut.Status != types.ToolStatusSuccess {
		t.Fatalf("forced status = %s, err = %s", forcedOut.Status, forcedOut.Error)
	}
	if forcedOut.Metadata["resultsCount"] != 1 {
		t.Fatalf("forced resultsCount = %#v, want 1", forcedOut.Metadata["resultsCount"])
	}
	if forcedOut.Metadata["skippedFiles"] != 150 {
		t.Fatalf("forced skippedFiles = %#v, want 150", forcedOut.Metadata["skippedFiles"])
	}
	t.Logf("perf gate: default=%v, forceScan(150MB bin + 1500 text)=%v", defaultDur, forcedDur)
	if defaultDur > 1500*time.Millisecond {
		t.Fatalf("default scan too slow: %v (limit 1.5s)", defaultDur)
	}
	if forcedDur > 2000*time.Millisecond {
		t.Fatalf("force scan over 150MB binaries + 1500 text files too slow: %v (limit 2s)", forcedDur)
	}
}
