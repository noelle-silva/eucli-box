package providerplugin

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

var (
	stubBinaryOnce sync.Once
	stubBinaryPath string
	stubBinaryErr  error
)

func buildStubProviderBinary(t *testing.T) string {
	t.Helper()
	stubBinaryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "eucli-provider-plugin-stub-*")
		if err != nil {
			stubBinaryErr = err
			return
		}
		src := filepath.Join(dir, "main.go")
		if err := os.WriteFile(src, []byte(stubProviderPluginSource), 0o644); err != nil {
			stubBinaryErr = err
			return
		}
		name := "stub-provider-plugin"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		out := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", out, src)
		if output, err := cmd.CombinedOutput(); err != nil {
			stubBinaryErr = fmt.Errorf("build stub provider plugin: %w: %s", err, string(output))
			return
		}
		stubBinaryPath = out
	})
	if stubBinaryErr != nil {
		t.Fatalf("%v", stubBinaryErr)
	}
	return stubBinaryPath
}

func installStubProviderPlugin(t *testing.T, root string, id string, version string, resident bool) string {
	t.Helper()
	binSrc := buildStubProviderBinary(t)
	pluginDir := filepath.Join(root, id)
	binDir := filepath.Join(pluginDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binName := id
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	relBin := "bin/" + binName
	dst := filepath.Join(pluginDir, filepath.FromSlash(relBin))
	copyFileForTest(t, binSrc, dst)
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dst, 0o755)
	}
	start := types.ProviderPluginStartLazy
	if resident {
		start = types.ProviderPluginStartBoot
	}
	manifest := types.ProviderPluginManifest{
		ProtocolVersion: 1,
		ID:              id,
		Name:            "Demo " + id,
		Description:     "Stub provider plugin for testing",
		Version:         version,
		EucliBoxCompatibility: types.EucliBoxCompatibility{
			MinimumVersion:          "0.1.0",
			MaximumVersionExclusive: "0.2.0",
		},
		Hosting: types.ProviderPluginHosting{
			Start:         start,
			Resident:      resident,
			Restart:       types.ProviderPluginRestartOnFailure,
			StopTimeoutMs: 2000,
		},
		Binaries: []types.ProviderPluginBinary{
			{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Path: relBin},
		},
		DefaultProtocol: types.ProviderProtocolOpenAI,
		ConfigSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"region": map[string]any{
					"type":        "string",
					"title":       "区域",
					"enum":        []string{"cn", "intl"},
					"description": "服务区域",
				},
			},
		},
		AuthMethods: []types.ProviderPluginAuthMethod{
			{
				ID:          "browser",
				Type:        types.ProviderPluginAuthTypeBrowser,
				Label:       "浏览器登录",
				Description: "打开浏览器完成授权",
			},
		},
	}
	writeJSONForTest(t, filepath.Join(pluginDir, "manifest.json"), manifest)
	writeJSONForTest(t, filepath.Join(pluginDir, "config.json"), map[string]any{"region": "cn"})
	return pluginDir
}

func buildStubProviderPluginArchive(t *testing.T, id string, version string) string {
	t.Helper()
	stage := t.TempDir()
	pluginDir := installStubProviderPlugin(t, stage, id, version, true)
	archivePath := filepath.Join(t.TempDir(), fmt.Sprintf("provider-plugin-%s_%s_windows-x64.zip", id, version))
	out, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(out)
	err = filepath.WalkDir(pluginDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(pluginDir, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(w, f)
		return err
	})
	if err != nil {
		t.Fatalf("zip plugin: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}
	return archivePath
}

func copyFileForTest(t *testing.T, src string, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
}

func writeJSONForTest(t *testing.T, path string, value any) {
	t.Helper()
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(payload, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type stubCandidateReader struct{}

func (stubCandidateReader) LatestCandidate(_ context.Context, _ types.ReleaseArtifactIdentity) (*releasecheck.ReleaseCandidate, error) {
	return nil, fmt.Errorf("not configured")
}

const stubProviderPluginSource = `package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type modelEntry struct {
	ID                     string ` + "`json:\"id\"`" + `
	Name                   string ` + "`json:\"name,omitempty\"`" + `
	Protocol               string ` + "`json:\"protocol,omitempty\"`" + `
	SupportsReasoning      bool   ` + "`json:\"supportsReasoning,omitempty\"`" + `
	DefaultReasoningEffort string ` + "`json:\"defaultReasoningEffort,omitempty\"`" + `
}

type authResult struct {
	Status          string ` + "`json:\"status,omitempty\"`" + `
	AuthSessionID   string ` + "`json:\"authSessionId,omitempty\"`" + `
	MethodID        string ` + "`json:\"methodId,omitempty\"`" + `
	VerificationURL string ` + "`json:\"verificationUrl,omitempty\"`" + `
	Authenticated   bool   ` + "`json:\"authenticated,omitempty\"`" + `
	AccountLabel    string ` + "`json:\"accountLabel,omitempty\"`" + `
	Message         string ` + "`json:\"message,omitempty\"`" + `
}

type message struct {
	ProtocolVersion int                 ` + "`json:\"protocolVersion\"`" + `
	Type            string              ` + "`json:\"type\"`" + `
	RequestID       string              ` + "`json:\"requestId,omitempty\"`" + `
	Sequence        uint64              ` + "`json:\"sequence,omitempty\"`" + `
	PluginID        string              ` + "`json:\"pluginId,omitempty\"`" + `
	InstanceID      string              ` + "`json:\"instanceId,omitempty\"`" + `
	InstanceDataDir string              ` + "`json:\"instanceDataDir,omitempty\"`" + `
	InstanceConfig  map[string]any      ` + "`json:\"instanceConfig,omitempty\"`" + `
	ModelID         string              ` + "`json:\"modelId,omitempty\"`" + `
	Protocol        string              ` + "`json:\"protocol,omitempty\"`" + `
	Stream          bool                ` + "`json:\"stream,omitempty\"`" + `
	BodyBase64      string              ` + "`json:\"bodyBase64,omitempty\"`" + `
	StatusCode      int                 ` + "`json:\"statusCode,omitempty\"`" + `
	ResponseHeaders map[string][]string ` + "`json:\"responseHeaders,omitempty\"`" + `
	DataBase64      string              ` + "`json:\"dataBase64,omitempty\"`" + `
	Status          string              ` + "`json:\"status,omitempty\"`" + `
	Error           string              ` + "`json:\"error,omitempty\"`" + `
	Models          []modelEntry        ` + "`json:\"models,omitempty\"`" + `
	MethodID        string              ` + "`json:\"methodId,omitempty\"`" + `
	AuthSessionID   string              ` + "`json:\"authSessionId,omitempty\"`" + `
	Auth            *authResult         ` + "`json:\"auth,omitempty\"`" + `
}

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "--data-migration" {
		_ = os.MkdirAll(os.Args[2], 0o755)
		_, _ = fmt.Fprintln(os.Stdout, ` + "`{\"status\":\"success\",\"migrationState\":\"data-unchanged\"}`" + `)
		return
	}
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var writeMu sync.Mutex
	send := func(msg message) {
		msg.ProtocolVersion = 1
		writeMu.Lock()
		_ = enc.Encode(msg)
		writeMu.Unlock()
	}
	var cancelMu sync.Mutex
	cancels := map[string]chan struct{}{}
	sessions := map[string]string{}

	for {
		var req message
		if err := dec.Decode(&req); err != nil {
			return
		}
		switch req.Type {
		case "hello":
			send(message{Type: "ready", PluginID: req.PluginID})
		case "ping":
			send(message{Type: "pong", Sequence: req.Sequence})
		case "stop":
			return
		case "cancel":
			cancelMu.Lock()
			if ch := cancels[req.RequestID]; ch != nil {
				close(ch)
				delete(cancels, req.RequestID)
			}
			cancelMu.Unlock()
		case "auth_status":
			tokenFile := filepath.Join(req.InstanceDataDir, "auth.json")
			raw, err := os.ReadFile(tokenFile)
			if err != nil {
				send(message{Type: "auth_result", RequestID: req.RequestID, Status: "success", Auth: &authResult{Authenticated: false}})
			} else {
				var saved map[string]string
				_ = json.Unmarshal(raw, &saved)
				send(message{Type: "auth_result", RequestID: req.RequestID, Status: "success", Auth: &authResult{Authenticated: true, AccountLabel: saved["label"], MethodID: "browser"}})
			}
		case "auth_start":
			sid := "sess-" + req.InstanceID
			region, _ := req.InstanceConfig["region"].(string)
			if region == "" {
				region = "cn"
			}
			sessions[sid] = region
			send(message{Type: "auth_result", RequestID: req.RequestID, Status: "success", Auth: &authResult{
				Status:          "pending",
				AuthSessionID:   sid,
				MethodID:        req.MethodID,
				VerificationURL: "https://example.test/login?sid=" + sid,
			}})
		case "auth_poll":
			region := sessions[req.AuthSessionID]
			if region == "" {
				region = "cn"
			}
			_ = os.MkdirAll(req.InstanceDataDir, 0o755)
			label := "tester@" + region
			_ = os.WriteFile(filepath.Join(req.InstanceDataDir, "auth.json"), []byte(fmt.Sprintf(` + "`{\"label\":%q}`" + `, label)), 0o600)
			send(message{Type: "auth_result", RequestID: req.RequestID, Status: "success", Auth: &authResult{
				Status:        "completed",
				AuthSessionID: req.AuthSessionID,
				MethodID:      "browser",
				Authenticated: true,
				AccountLabel:  label,
			}})
		case "auth_logout":
			_ = os.Remove(filepath.Join(req.InstanceDataDir, "auth.json"))
			send(message{Type: "auth_result", RequestID: req.RequestID, Status: "success", Auth: &authResult{Authenticated: false}})
		case "list_models":
			send(message{Type: "models_result", RequestID: req.RequestID, Status: "success", Models: []modelEntry{
				{ID: "deepseek-free", Name: "DeepSeek Free", Protocol: "openai", SupportsReasoning: true, DefaultReasoningEffort: "medium"},
				{ID: "claude-sonnet", Name: "Claude Sonnet", Protocol: "anthropic_latest", SupportsReasoning: true, DefaultReasoningEffort: "high"},
			}})
		case "http_request":
			go func(r message) {
				ch := make(chan struct{})
				cancelMu.Lock()
				cancels[r.RequestID] = ch
				cancelMu.Unlock()
				defer func() {
					cancelMu.Lock()
					delete(cancels, r.RequestID)
					cancelMu.Unlock()
				}()
				region, _ := r.InstanceConfig["region"].(string)
				if region == "" {
					region = "cn"
				}
				if !r.Stream {
					body := fmt.Sprintf(` + "`{\"id\":\"resp-1\",\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"echo:%s:%s\"}}]}`" + `, r.ModelID, region)
					send(message{
						Type:            "http_response",
						RequestID:       r.RequestID,
						Status:          "success",
						StatusCode:      200,
						ResponseHeaders: map[string][]string{"Content-Type": {"application/json"}},
						BodyBase64:      base64.StdEncoding.EncodeToString([]byte(body)),
					})
					return
				}
				send(message{
					Type:            "http_head",
					RequestID:       r.RequestID,
					StatusCode:      200,
					ResponseHeaders: map[string][]string{"Content-Type": {"text/event-stream"}},
				})
				if r.ModelID == "slow-stream" {
					chunk1 := "data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"
					send(message{Type: "http_chunk", RequestID: r.RequestID, DataBase64: base64.StdEncoding.EncodeToString([]byte(chunk1))})
					select {
					case <-ch:
						send(message{Type: "http_end", RequestID: r.RequestID, Status: "error", Error: "cancelled"})
						return
					case <-time.After(3 * time.Second):
					}
				}
				chunks := []string{
					"data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n",
					"data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"content\":\"world\"}}]}\n\ndata: [DONE]\n\n",
				}
				for _, c := range chunks {
					send(message{Type: "http_chunk", RequestID: r.RequestID, DataBase64: base64.StdEncoding.EncodeToString([]byte(c))})
				}
				send(message{Type: "http_end", RequestID: r.RequestID, Status: "success"})
			}(req)
		}
	}
}
`
