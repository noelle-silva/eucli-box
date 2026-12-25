package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"devtools/common/localinst"
	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/presets"
)

func TestHelpFlag(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"-h", "--help"} {
		t.Run(arg, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			code := run(context.Background(), []string{arg}, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("run(%q) exit code = %d, stderr = %q", arg, code, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("expected empty stderr, got %q", stderr.String())
			}
			usage := stdout.String()
			for _, required := range []string{"--root", "--preset", "--instance", "--data-dir", "--keep-data", "--port", "--no-build", "--exe", "--ready-file", "--stop-on-stdin-eof", presets.StudioShowcase, presets.ProviderPluginsReady, presets.Minimal, PresetNone} {
				if !strings.Contains(usage, required) {
					t.Fatalf("usage missing %q:\n%s", required, usage)
				}
			}
			for _, forbidden := range []string{"--describe", "--dep", "--headless", presets.MigrationHeavyV130} {
				if strings.Contains(usage, forbidden) {
					t.Fatalf("usage must not mention %q:\n%s", forbidden, usage)
				}
			}
		})
	}
}

func TestParseOptionsDefaultsAndValidFlags(t *testing.T) {
	t.Parallel()

	defaults, err := ParseOptions(nil)
	if err != nil {
		t.Fatalf("zero-arg ParseOptions failed: %v", err)
	}
	if defaults.Root != "." || defaults.Preset != DefaultPreset || defaults.Port != 0 {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
	if defaults.KeepData || defaults.NoBuild || defaults.StopOnStdinEOF || defaults.Instance != "" || defaults.DataDir != "" || defaults.Exe != "" || defaults.ReadyFile != "" {
		t.Fatalf("unexpected non-zero default options: %+v", defaults)
	}

	for _, preset := range []string{presets.Minimal, presets.StudioShowcase, presets.DevRich, presets.Stress, presets.ProviderPluginsReady, PresetNone} {
		opts, err := ParseOptions([]string{"--preset", preset})
		if err != nil {
			t.Fatalf("ParseOptions(--preset %q) failed: %v", preset, err)
		}
		if opts.Preset != preset {
			t.Fatalf("Preset = %q, want %q", opts.Preset, preset)
		}
	}

	fakeExe := filepath.Join(t.TempDir(), "eucli-box-fake")
	if err := os.WriteFile(fakeExe, []byte("stub"), 0o600); err != nil {
		t.Fatalf("create fake exe failed: %v", err)
	}
	dataDir := filepath.Join(t.TempDir(), "preview-root")
	readyFile := filepath.Join(t.TempDir(), "ready.json")

	opts, err := ParseOptions([]string{
		"-root", "..",
		"--preset", "dev-rich",
		"--instance", "preview-box_1.0",
		"--data-dir", dataDir,
		"--keep-data",
		"--port", "18080",
		"--no-build",
		"--exe", fakeExe,
		"--ready-file", readyFile,
		"--stop-on-stdin-eof",
	})
	if err != nil {
		t.Fatalf("ParseOptions valid args failed: %v", err)
	}
	if opts.Root != ".." || opts.Preset != "dev-rich" || opts.Instance != "preview-box_1.0" || opts.Port != 18080 {
		t.Fatalf("unexpected parsed options: %+v", opts)
	}
	if !opts.KeepData || !opts.NoBuild || !opts.StopOnStdinEOF {
		t.Fatalf("expected boolean flags to be true: %+v", opts)
	}
	if opts.Exe != fakeExe || opts.DataDir != dataDir || opts.ReadyFile != readyFile {
		t.Fatalf("normalized paths mismatch: exe=%q dataDir=%q readyFile=%q", opts.Exe, opts.DataDir, opts.ReadyFile)
	}
}

func TestParseOptionsRejectsInvalidArgs(t *testing.T) {
	t.Parallel()

	existingDir := t.TempDir()
	cases := []struct {
		name string
		args []string
	}{
		{name: "removed_describe_flag", args: []string{"--describe"}},
		{name: "removed_dep_flag", args: []string{"--dep", "llm=http://127.0.0.1:9000"}},
		{name: "removed_headless_flag", args: []string{"--headless"}},
		{name: "port_negative", args: []string{"--port", "-1"}},
		{name: "port_privileged", args: []string{"--port", "80"}},
		{name: "port_below_1024", args: []string{"--port", "1023"}},
		{name: "port_above_65535", args: []string{"--port", "65536"}},
		{name: "no_build_without_exe", args: []string{"--no-build"}},
		{name: "exe_missing", args: []string{"--no-build", "--exe", filepath.Join(existingDir, "does-not-exist")}},
		{name: "exe_is_dir", args: []string{"--no-build", "--exe", existingDir}},
		{name: "empty_preset", args: []string{"--preset", ""}},
		{name: "legacy_migration_preset_rejected", args: []string{"--preset", presets.MigrationHeavyV130}},
		{name: "unknown_preset", args: []string{"--preset", "nonexistent-preset"}},
		{name: "invalid_instance", args: []string{"--instance", "-starts-with-dash"}},
		{name: "positional_arg", args: []string{"extra-positional"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseOptions(tc.args); err == nil {
				t.Fatalf("ParseOptions(%v) succeeded, expected error", tc.args)
			}
		})
	}
}

func TestSupportedPreviewPresetsDerivedFromTestdataRegistry(t *testing.T) {
	t.Parallel()

	got := supportedPreviewPresets()
	wantSet := map[string]bool{
		presets.Minimal:              true,
		presets.DevRich:              true,
		presets.Stress:               true,
		presets.StudioShowcase:       true,
		presets.ProviderPluginsReady: true,
		PresetNone:                   true,
	}
	if len(got) != len(wantSet) {
		t.Fatalf("supportedPreviewPresets() = %v, want %d presets", got, len(wantSet))
	}
	for _, name := range got {
		if !wantSet[name] {
			t.Fatalf("unexpected preset %q in supportedPreviewPresets() = %v", name, got)
		}
		if name == PresetNone {
			continue
		}
		plan, err := engine.DefaultRegistry.ResolvePlan(engine.GenerateRequest{Preset: name})
		if err != nil {
			t.Fatalf("preset %q registered in dev-preview failed ResolvePlan: %v", name, err)
		}
		if planHasLegacyOrRaw(plan) {
			t.Fatalf("legacy/raw preset %q must not be listed in supportedPreviewPresets()", name)
		}
	}

	// 验证历史迁移/原始落盘预设给出清晰可操作的拒绝指引
	_, err := ParseOptions([]string{"--preset", presets.MigrationHeavyV130})
	if err == nil {
		t.Fatalf("expected legacy preset %q to be rejected", presets.MigrationHeavyV130)
	}
	if !strings.Contains(err.Error(), "--preset none") {
		t.Fatalf("expected legacy preset error to mention --preset none guidance, got: %v", err)
	}
}

func TestReadyStatusFormatAndAtomicReadyFile(t *testing.T) {
	t.Parallel()

	status := ReadyStatus{
		App:       AppName,
		Branch:    "feat/dev-preview-atom",
		Instance:  "preview-1234abcd",
		PID:       4242,
		DataDir:   `C:\tmp\eucli-box\data`,
		URL:       "http://127.0.0.1:18080",
		Port:      18080,
		AccessKey: "k&1=2<3>",
		Preset:    DefaultPreset,
	}

	payload, err := MarshalStatusCompact(status)
	if err != nil {
		t.Fatalf("MarshalStatusCompact failed: %v", err)
	}
	line := string(payload)
	if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
		t.Fatalf("expected plain JSON object without prefix, got %q", line)
	}
	if strings.ContainsAny(line, "\r\n") {
		t.Fatalf("expected single-line JSON, got %q", line)
	}
	if strings.Contains(line, `\u0026`) || strings.Contains(line, `\u003c`) {
		t.Fatalf("expected unescaped HTML characters in compact JSON, got %q", line)
	}

	assertExactStatusJSONKeys(t, payload)

	var decoded ReadyStatus
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("unmarshal compact JSON failed: %v", err)
	}
	if !reflect.DeepEqual(decoded, status) {
		t.Fatalf("decoded status = %+v, want %+v", decoded, status)
	}

	readyDir := filepath.Join(t.TempDir(), "nested", "dir")
	readyPath := filepath.Join(readyDir, "ready.json")
	if err := WriteReadyFileAtomic(readyPath, status); err != nil {
		t.Fatalf("WriteReadyFileAtomic failed: %v", err)
	}
	fileBytes, err := os.ReadFile(readyPath)
	if err != nil {
		t.Fatalf("read ready-file failed: %v", err)
	}
	if string(fileBytes) != line+"\n" {
		t.Fatalf("ready-file content = %q, want %q", string(fileBytes), line+"\n")
	}

	// 验证原子替换且不遗留临时文件
	status.Port = 19090
	status.URL = "http://127.0.0.1:19090"
	if err := WriteReadyFileAtomic(readyPath, status); err != nil {
		t.Fatalf("second WriteReadyFileAtomic failed: %v", err)
	}
	var updated ReadyStatus
	updatedBytes, err := os.ReadFile(readyPath)
	if err != nil {
		t.Fatalf("read updated ready-file failed: %v", err)
	}
	if err := json.Unmarshal(updatedBytes, &updated); err != nil {
		t.Fatalf("unmarshal updated ready-file failed: %v", err)
	}
	if !reflect.DeepEqual(updated, status) {
		t.Fatalf("updated ready-file = %+v, want %+v", updated, status)
	}

	entries, err := os.ReadDir(readyDir)
	if err != nil {
		t.Fatalf("readdir %s failed: %v", readyDir, err)
	}
	if len(entries) != 1 || entries[0].Name() != "ready.json" {
		t.Fatalf("unexpected files in ready-file dir: %v", entries)
	}

	if err := WriteReadyFileAtomic("   ", status); err == nil {
		t.Fatal("expected error for blank ready-file path")
	}
}

func assertExactStatusJSONKeys(t *testing.T, payload []byte) {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		t.Fatalf("unmarshal raw JSON failed: %v\npayload: %s", err, string(payload))
	}
	expectedKeys := []string{
		"app",
		"branch",
		"instance",
		"pid",
		"dataDir",
		"url",
		"port",
		"accessKey",
		"preset",
	}
	if len(raw) != len(expectedKeys) {
		t.Fatalf("unexpected key count: got %d (%v), want %d", len(raw), raw, len(expectedKeys))
	}
	for _, key := range expectedKeys {
		if _, ok := raw[key]; !ok {
			t.Fatalf("missing key %q in status JSON: %s", key, string(payload))
		}
	}
}

func TestPreviewEndToEnd(t *testing.T) {
	repoRoot, err := localinst.FindRepoRoot(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("locate repo root failed: %v", err)
	}

	previewExe := buildPreviewBinary(t, repoRoot)

	t.Run("studio-showcase_full_build_and_stdin_eof", func(t *testing.T) {
		readyFile := filepath.Join(t.TempDir(), "nested", "ready.json")
		session := startPreviewSubprocess(t, previewExe,
			"--root", repoRoot,
			"--preset", "studio-showcase",
			"--stop-on-stdin-eof",
			"--ready-file", readyFile,
		)

		status := session.status
		if status.App != "eucli-box" || status.Preset != "studio-showcase" {
			t.Fatalf("unexpected status metadata: %+v", status)
		}
		if status.Branch == "" || status.Instance == "" || status.PID <= 0 || status.DataDir == "" {
			t.Fatalf("status missing required runtime fields: %+v", status)
		}
		if status.URL == "" || status.Port <= 0 || status.AccessKey == "" {
			t.Fatalf("status endpoint/auth fields invalid: %+v", status)
		}
		parsedPort, ok := parsePortFromEndpoint(status.URL)
		if !ok || parsedPort != status.Port {
			t.Fatalf("status port %d does not match url %q", status.Port, status.URL)
		}

		readyPayload, err := os.ReadFile(readyFile)
		if err != nil {
			t.Fatalf("read ready-file failed: %v", err)
		}
		var fileStatus ReadyStatus
		if err := json.Unmarshal(readyPayload, &fileStatus); err != nil {
			t.Fatalf("unmarshal ready-file failed: %v", err)
		}
		if !reflect.DeepEqual(fileStatus, status) {
			t.Fatalf("ready-file status = %+v, stdout status = %+v", fileStatus, status)
		}

		// 验证无鉴权请求被拒绝
		unauthStatus, _ := httpGet(t, status.URL+"/api/release", "")
		if unauthStatus != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET /api/release status = %d, want 401", unauthStatus)
		}

		// 验证 studio-showcase 数据可通过输出的 accessKey 真实读取且角色列表非空
		rolesStatus, rolesBody := httpGet(t, status.URL+"/api/roles", status.AccessKey)
		if rolesStatus != http.StatusOK {
			t.Fatalf("GET /api/roles status = %d, body = %s", rolesStatus, string(rolesBody))
		}
		var rolesEnvelope struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rolesBody, &rolesEnvelope); err != nil {
			t.Fatalf("unmarshal /api/roles response failed: %v", err)
		}
		if len(rolesEnvelope.Data) == 0 {
			t.Fatalf("expected non-empty roles for studio-showcase preset, got empty list: %s", string(rolesBody))
		}

		// 关闭 stdin 触发优雅退出
		session.closeStdinAndWaitExit0(t)

		if portAcceptsTCP(status.Port) {
			t.Fatalf("port %d is still accepting connections after dev-preview exit", status.Port)
		}

		// 核验自动创建的临时预览根目录与 data 目录均已删除
		tempRoot := filepath.Dir(status.DataDir)
		if _, err := os.Stat(status.DataDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected dataDir %s to be deleted, stat err = %v", status.DataDir, err)
		}
		if _, err := os.Stat(tempRoot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected temp root %s to be deleted, stat err = %v", tempRoot, err)
		}
	})

	boxExe, cleanupBox, err := localinst.BuildTempBox(repoRoot, "dev-preview-test-box")
	if err != nil {
		t.Fatalf("BuildTempBox failed: %v", err)
	}
	t.Cleanup(cleanupBox)

	t.Run("preset_none_stop_command_and_cleanup", func(t *testing.T) {
		session := startPreviewSubprocess(t, previewExe,
			"--root", repoRoot,
			"--preset", "none",
			"--no-build",
			"--exe", boxExe,
			"--stop-on-stdin-eof",
		)

		status := session.status
		if status.App != "eucli-box" || status.Preset != "none" || status.AccessKey == "" || status.URL == "" || status.Port <= 0 {
			t.Fatalf("unexpected none-preset status: %+v", status)
		}

		code, body := httpGet(t, status.URL+"/api/release", status.AccessKey)
		if code != http.StatusOK {
			t.Fatalf("GET /api/release with accessKey returned %d: %s", code, string(body))
		}

		// 发送 "stop\n" 指令触发优雅退出
		session.sendStopLineAndWaitExit0(t)

		if portAcceptsTCP(status.Port) {
			t.Fatalf("port %d is still open after stop", status.Port)
		}
		tempRoot := filepath.Dir(status.DataDir)
		if _, err := os.Stat(tempRoot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected auto temp root %s to be deleted, stat err = %v", tempRoot, err)
		}
	})

	t.Run("provider-plugins-ready_seeds_and_serves_dual_mode_providers", func(t *testing.T) {
		session := startPreviewSubprocess(t, previewExe,
			"--root", repoRoot,
			"--preset", presets.ProviderPluginsReady,
			"--no-build",
			"--exe", boxExe,
			"--stop-on-stdin-eof",
		)

		status := session.status
		if status.App != "eucli-box" || status.Preset != presets.ProviderPluginsReady || status.AccessKey == "" {
			t.Fatalf("unexpected provider-plugins-ready status: %+v", status)
		}

		code, body := httpGet(t, status.URL+"/api/providers", status.AccessKey)
		if code != http.StatusOK {
			t.Fatalf("GET /api/providers status = %d, body = %s", code, string(body))
		}
		var env struct {
			Data []struct {
				ID             string `json:"id"`
				ConnectionMode string `json:"connectionMode"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("unmarshal /api/providers failed: %v", err)
		}
		sawAPI, sawPlugin := false, false
		for _, p := range env.Data {
			switch p.ConnectionMode {
			case "api":
				sawAPI = true
			case "provider_plugin":
				sawPlugin = true
			}
		}
		if !sawAPI || !sawPlugin {
			t.Fatalf("expected both api and provider_plugin providers for %s, got: %+v", presets.ProviderPluginsReady, env.Data)
		}

		session.closeStdinAndWaitExit0(t)
	})

	t.Run("explicit_data_dir_never_deleted_and_preset_none_reuses_prepopulated_data", func(t *testing.T) {
		explicitRoot := filepath.Join(t.TempDir(), "caller-owned-preview")
		seeded := startPreviewSubprocess(t, previewExe,
			"--root", repoRoot,
			"--preset", presets.Minimal,
			"--no-build",
			"--exe", boxExe,
			"--data-dir", explicitRoot,
			"--stop-on-stdin-eof",
		)

		wantDataDir := filepath.Join(explicitRoot, "data")
		if seeded.status.DataDir != wantDataDir {
			t.Fatalf("status.DataDir = %q, want %q", seeded.status.DataDir, wantDataDir)
		}
		seeded.closeStdinAndWaitExit0(t)

		if _, err := os.Stat(explicitRoot); err != nil {
			t.Fatalf("caller-provided --data-dir %s must NOT be deleted on exit: %v", explicitRoot, err)
		}

		// 以 --preset none 复用同一个预置 --data-dir：既有角色数据必须原样保留且可读
		reused := startPreviewSubprocess(t, previewExe,
			"--root", repoRoot,
			"--preset", PresetNone,
			"--no-build",
			"--exe", boxExe,
			"--data-dir", explicitRoot,
			"--stop-on-stdin-eof",
		)
		code, body := httpGet(t, reused.status.URL+"/api/roles", reused.status.AccessKey)
		if code != http.StatusOK {
			t.Fatalf("reused --preset none GET /api/roles status = %d, body = %s", code, string(body))
		}
		var rolesEnv struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &rolesEnv); err != nil {
			t.Fatalf("unmarshal reused /api/roles failed: %v", err)
		}
		if len(rolesEnv.Data) == 0 {
			t.Fatalf("expected pre-populated roles to be preserved with --preset none, got empty: %s", string(body))
		}
		reused.closeStdinAndWaitExit0(t)

		if _, err := os.Stat(explicitRoot); err != nil {
			t.Fatalf("caller-provided --data-dir %s must NOT be deleted after --preset none reuse: %v", explicitRoot, err)
		}
	})
}

func buildPreviewBinary(t *testing.T, repoRoot string) string {
	t.Helper()
	exeName := "dev-preview"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(t.TempDir(), exeName)
	cmd := exec.Command("go", "build", "-trimpath", "-o", exePath, "./dev-preview")
	cmd.Dir = filepath.Join(repoRoot, ".dev-tools")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build dev-preview failed: %v\n%s", err, string(output))
	}
	return exePath
}

type runningPreview struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stderr  *bytes.Buffer
	done    chan error
	status  ReadyStatus
	stopped bool
}

func startPreviewSubprocess(t *testing.T, previewExe string, args ...string) *runningPreview {
	t.Helper()
	cmd := exec.Command(previewExe, args...)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open stdin pipe failed: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open stdout pipe failed: %v", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("start dev-preview failed: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	rp := &runningPreview{
		cmd:    cmd,
		stdin:  stdinPipe,
		stderr: &stderrBuf,
		done:   done,
	}
	t.Cleanup(func() {
		if rp.stopped {
			return
		}
		_ = rp.stdin.Close()
		select {
		case <-rp.done:
			rp.stopped = true
		case <-time.After(10 * time.Second):
			if rp.cmd.Process != nil {
				_ = rp.cmd.Process.Kill()
			}
			<-rp.done
			rp.stopped = true
		}
	})

	lineCh := make(chan string, 4)
	scanErrCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdoutPipe)
		for scanner.Scan() {
			lineCh <- scanner.Text()
		}
		scanErrCh <- scanner.Err()
		close(lineCh)
	}()

	timeout := time.NewTimer(90 * time.Second)
	defer timeout.Stop()

	select {
	case line, ok := <-lineCh:
		if !ok {
			waitErr := <-done
			rp.stopped = true
			t.Fatalf("dev-preview exited before ready status (err=%v, scanErr=%v)\nstderr:\n%s", waitErr, <-scanErrCh, stderrBuf.String())
		}
		if !strings.HasPrefix(line, "{") {
			t.Fatalf("expected plain JSON line on stdout without prefix, got: %q\nstderr:\n%s", line, stderrBuf.String())
		}
		assertExactStatusJSONKeys(t, []byte(line))
		if err := json.Unmarshal([]byte(line), &rp.status); err != nil {
			t.Fatalf("parse ready status JSON failed: %v\nline: %s", err, line)
		}
		return rp
	case err := <-done:
		rp.stopped = true
		t.Fatalf("dev-preview exited prematurely: %v\nstderr:\n%s", err, stderrBuf.String())
		return nil
	case <-timeout.C:
		t.Fatalf("timed out waiting for dev-preview ready status\nstderr:\n%s", stderrBuf.String())
		return nil
	}
}

func (rp *runningPreview) closeStdinAndWaitExit0(t *testing.T) {
	t.Helper()
	_ = rp.stdin.Close()
	rp.waitExit0(t)
}

func (rp *runningPreview) sendStopLineAndWaitExit0(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(rp.stdin, "stop\n"); err != nil {
		t.Fatalf("write stop line to stdin failed: %v", err)
	}
	rp.waitExit0(t)
}

func (rp *runningPreview) waitExit0(t *testing.T) {
	t.Helper()
	select {
	case err := <-rp.done:
		rp.stopped = true
		if err != nil {
			t.Fatalf("dev-preview exited with error: %v\nstderr:\n%s", err, rp.stderr.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for dev-preview graceful exit\nstderr:\n%s", rp.stderr.String())
	}
}

func httpGet(t *testing.T, targetURL string, accessKey string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		t.Fatalf("build GET %s failed: %v", targetURL, err)
	}
	if accessKey != "" {
		req.Header.Set("Authorization", "Bearer "+accessKey)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s failed: %v", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET %s body failed: %v", targetURL, err)
	}
	return resp.StatusCode, body
}
