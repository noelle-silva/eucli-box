package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
	agentruntime "eucli-box/src/agent-runtime-system"
	datastorage "eucli-box/src/data-storage-system"
	gateway "eucli-box/src/gateway-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	permission "eucli-box/src/permission-system"
	placeholdersystem "eucli-box/src/placeholder-system"
	requestrecord "eucli-box/src/request-record-system"
	roleprompt "eucli-box/src/role-prompt-system"
	toolcalling "eucli-box/src/tool-calling-system"
)

const timingE2EProbeSource = `package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type probeInput struct {
	Arguments map[string]any ` + "`json:\"arguments\"`" + `
}

type controlMessage struct {
	Version  int    ` + "`json:\"version\"`" + `
	Type     string ` + "`json:\"type\"`" + `
	Token    string ` + "`json:\"token,omitempty\"`" + `
	Sequence uint64 ` + "`json:\"sequence,omitempty\"`" + `
}

type toolControl struct {
	conn    net.Conn
	token   string
	decoder *json.Decoder
	encoder *json.Encoder
	writeMu sync.Mutex
}

func adoptControl(ctx context.Context) (*toolControl, error) {
	address := strings.TrimSpace(os.Getenv("EUCLI_TOOL_CONTROL_ADDR"))
	token := strings.TrimSpace(os.Getenv("EUCLI_TOOL_CONTROL_TOKEN"))
	version := strings.TrimSpace(os.Getenv("EUCLI_TOOL_CONTROL_VERSION"))
	if address == "" || token == "" || version == "" {
		return nil, nil
	}
	parsed, err := strconv.Atoi(version)
	if err != nil || parsed != 1 {
		return nil, errors.New("invalid control protocol version")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	ctrl := &toolControl{conn: conn, token: token, decoder: json.NewDecoder(conn), encoder: json.NewEncoder(conn)}
	if err := ctrl.write(controlMessage{Version: 1, Type: "hello", Token: token}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var ready controlMessage
	if err := ctrl.decoder.Decode(&ready); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if ready.Version != 1 || ready.Type != "ready" || ready.Token != token {
		_ = conn.Close()
		return nil, errors.New("handshake failed")
	}
	return ctrl, nil
}

func (c *toolControl) serve(ctx context.Context) {
	for {
		var msg controlMessage
		if err := c.decoder.Decode(&msg); err != nil {
			return
		}
		if msg.Type != "ping" || msg.Token != c.token {
			return
		}
		if err := c.write(controlMessage{Version: 1, Type: "pong", Token: c.token, Sequence: msg.Sequence}); err != nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func (c *toolControl) write(msg controlMessage) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := c.encoder.Encode(msg); err != nil {
		return err
	}
	return c.conn.SetWriteDeadline(time.Time{})
}

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctrl, err := adoptControl(ctx)
	if err == nil && ctrl != nil {
		defer func() { _ = ctrl.conn.Close() }()
		go ctrl.serve(ctx)
	}
	var in probeInput
	_ = json.NewDecoder(os.Stdin).Decode(&in)
	sleepMs := 120
	if raw, ok := in.Arguments["sleepMs"].(float64); ok && raw > 0 {
		sleepMs = int(raw)
	}
	time.Sleep(time.Duration(sleepMs) * time.Millisecond)
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"status":  "success",
		"content": fmt.Sprintf("probe slept %dms", sleepMs),
	})
}
`

type timingE2EStack struct {
	dataDir        string
	toolBodiesRoot string
	storage        datastorage.System
	tools          toolcalling.System
	runtime        agentruntime.System
	gateway        gateway.System
}

func buildTimingE2EProbeBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(timingE2EProbeSource), 0o644); err != nil {
		t.Fatalf("write probe source: %v", err)
	}
	binName := "timing_probe"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build probe binary: %v\n%s", err, string(out))
	}
	return binPath
}

func installTimingE2EProbe(t *testing.T, toolBodiesRoot string, probeBin string) {
	t.Helper()
	pkgDir := t.TempDir()
	exeName := filepath.Base(probeBin)
	rawBin, err := os.ReadFile(probeBin)
	if err != nil {
		t.Fatalf("read probe binary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, exeName), rawBin, 0o755); err != nil {
		t.Fatalf("copy probe binary: %v", err)
	}
	def := types.ToolDefinition{
		ID:                    "timing_probe",
		Name:                  "timing_probe",
		Description:           "Timing E2E probe tool",
		Version:               "0.1.0",
		DefaultInvocationMode: types.ToolInvocationModeSync,
		Type:                  "local",
		BodyDirectory:         ".",
		EucliBoxCompatibility: types.EucliBoxCompatibility{
			MinimumVersion:          "0.1.0",
			MaximumVersionExclusive: "2.0.0",
		},
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"sleepMs": map[string]any{"type": "number"},
			},
		},
		Binaries: []types.ToolBinary{
			{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Path: exeName},
		},
	}
	defBytes, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		t.Fatalf("marshal definition: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "definition.json"), defBytes, 0o644); err != nil {
		t.Fatalf("write definition.json: %v", err)
	}
	product := types.ReleaseProductRecord{
		SchemaVersion: release.ReleaseManifestSchemaVersion,
		Artifact:      types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "timing_probe"},
		Version:       "0.1.0",
		Platform:      types.ReleasePlatformWindowsX64,
		Compatibility: &types.EucliBoxCompatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "2.0.0"},
	}
	productBytes, err := json.MarshalIndent(product, "", "  ")
	if err != nil {
		t.Fatalf("marshal release-product: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "release-product.json"), productBytes, 0o644); err != nil {
		t.Fatalf("write release-product.json: %v", err)
	}
	store, err := release.NewProgramStore(filepath.Join(toolBodiesRoot, "timing_probe"), product.Artifact)
	if err != nil {
		t.Fatalf("NewProgramStore: %v", err)
	}
	files, err := release.CollectFileRecords(pkgDir)
	if err != nil {
		t.Fatalf("CollectFileRecords: %v", err)
	}
	prepared, err := store.PrepareVersion(context.Background(), pkgDir, files)
	if err != nil {
		t.Fatalf("PrepareVersion: %v", err)
	}
	if err := store.Activate(context.Background(), prepared, ""); err != nil {
		t.Fatalf("Activate: %v", err)
	}
}

func startTimingE2EStack(t *testing.T, dataDir string, toolBodiesRoot string) *timingE2EStack {
	t.Helper()
	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(context.Background(), dataDir, datastorage.StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion: %v", err)
	}
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir, ToolBodiesRoot: toolBodiesRoot})
	if err != nil {
		t.Fatalf("datastorage.NewSystem: %v", err)
	}
	if err := storage.Initialize(context.Background()); err != nil {
		t.Fatalf("storage.Initialize: %v", err)
	}
	network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: time.Millisecond * time.Duration(types.ModelRequestCompletionTimeoutMaxMs)})
	if err != nil {
		t.Fatalf("networkrequest.NewSystem: %v", err)
	}
	records, err := requestrecord.NewSystem(network, storage)
	if err != nil {
		t.Fatalf("requestrecord.NewSystem: %v", err)
	}
	provider, err := modelprovider.NewSystem(modelprovider.Config{}, records, storage)
	if err != nil {
		t.Fatalf("modelprovider.NewSystem: %v", err)
	}
	roles, err := roleprompt.NewSystem(roleprompt.Config{}, storage, provider)
	if err != nil {
		t.Fatalf("roleprompt.NewSystem: %v", err)
	}
	perm, err := permission.NewSystem(permission.Config{}, roles)
	if err != nil {
		t.Fatalf("permission.NewSystem: %v", err)
	}
	officialDoer := boxOfficialHTTPDoer{network: network}
	officialChecker, err := releasecheck.New(releasecheck.Config{Client: officialDoer})
	if err != nil {
		t.Fatalf("releasecheck.New: %v", err)
	}
	install, err := loadInstallContext(context.Background(), storage, officialChecker, officialDoer)
	if err != nil {
		t.Fatalf("loadInstallContext: %v", err)
	}
	tools, err := toolcalling.NewSystem(toolcalling.Config{
		BoxVersion:  "0.1.34",
		ProgramRoot: toolBodiesRoot,
		DataRoot:    dataDir,
		Candidates:  install.toolCandidates,
		HTTPClient:  install.fetch,
	}, perm, storage)
	if err != nil {
		t.Fatalf("toolcalling.NewSystem: %v", err)
	}
	placeholders, err := placeholdersystem.NewSystem(placeholdersystem.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("placeholdersystem.NewSystem: %v", err)
	}
	rt, err := agentruntime.NewSystem(agentruntime.Config{}, storage, roles, provider, tools, placeholders)
	if err != nil {
		t.Fatalf("agentruntime.NewSystem: %v", err)
	}
	if err := tools.SetMessageSystem(rt); err != nil {
		t.Fatalf("SetMessageSystem: %v", err)
	}
	if err := tools.SetConfirmationBridge(rt); err != nil {
		t.Fatalf("SetConfirmationBridge: %v", err)
	}
	stubs := parallelLimitE2EStubs{}
	gw, err := gateway.NewSystem(gateway.Config{
		Addr:           "127.0.0.1:0",
		SessionChanges: storage,
	}, rt, storage, storage, provider, tools, storage, storage, storage, placeholders, stubs, stubs, stubs, records, storage, storage, storage)
	if err != nil {
		t.Fatalf("gateway.NewSystem: %v", err)
	}
	t.Cleanup(func() {
		_ = tools.Shutdown(context.Background())
	})
	return &timingE2EStack{
		dataDir:        dataDir,
		toolBodiesRoot: toolBodiesRoot,
		storage:        storage,
		tools:          tools,
		runtime:        rt,
		gateway:        gw,
	}
}

func (s *timingE2EStack) doJSON(t *testing.T, method string, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.gateway.Handler().ServeHTTP(rec, req)
	return rec
}

func (s *timingE2EStack) startAndWaitRun(t *testing.T, payload map[string]any) (string, types.RunState) {
	t.Helper()
	rec := s.doJSON(t, http.MethodPost, "/api/runs", payload)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusAccepted && rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runs status=%d body=%s", rec.Code, rec.Body.String())
	}
	var started struct {
		Data types.RunState `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode run start: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		getRec := s.doJSON(t, http.MethodGet, "/api/runs/"+started.Data.ID, nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET /api/runs/%s status=%d body=%s", started.Data.ID, getRec.Code, getRec.Body.String())
		}
		var stateResp struct {
			Data types.RunState `json:"data"`
		}
		if err := json.Unmarshal(getRec.Body.Bytes(), &stateResp); err != nil {
			t.Fatalf("decode run state: %v", err)
		}
		if stateResp.Data.Status == types.RunStatusCompleted || stateResp.Data.Status == types.RunStatusFailed || stateResp.Data.Status == types.RunStatusCancelled {
			return stateResp.Data.SessionID, stateResp.Data
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("run %s did not finish before deadline", started.Data.ID)
	return "", types.RunState{}
}

func (s *timingE2EStack) getSession(t *testing.T, roleID string, sessionID string) types.Session {
	t.Helper()
	rec := s.doJSON(t, http.MethodGet, "/api/roles/"+roleID+"/sessions/"+sessionID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET session status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Data types.Session `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	return resp.Data
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, payload string) {
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	flusher.Flush()
}

// TestTimingAndModelFactsFullStackE2E 串联真实网关、真实存储、真实模型供应商、真实编译工具进程
// 与真实 HTTP SSE 假模型服务，验证：
//  1. 流式思考+正文：首字、思考、输出、总耗时、缓存率、上下文与实际模型完整落盘并跨重启保留；
//  2. 连续纯工具调用回合（无正文无思考）：每轮各自独立落账（含工具增量首字与真实工具进程耗时），
//     绝不覆写上一轮，也不出现缺字段；
//  3. 自动转异步 + 后台跑完回灌：原「已转异步」卡片带同步阶段耗时，异步返回消息带真实总执行耗时；
//  4. 模型组兜底切换（慢失败候选→快成功候选）：耗时与首字只计成功候选，不混入失败候选等待。
func TestTimingAndModelFactsFullStackE2E(t *testing.T) {
	probeBin := buildTimingE2EProbeBinary(t)
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	toolBodiesRoot := filepath.Join(root, "programs", "ai-tools")
	installTimingE2EProbe(t, toolBodiesRoot, probeBin)

	var (
		mu              sync.Mutex
		scenario        string
		scenarioTurn    int
	)
	setScenario := func(name string) {
		mu.Lock()
		scenario = name
		scenarioTurn = 0
		mu.Unlock()
	}

	// 主模型假服务端：按场景提供真实 OpenAI SSE / 非流式响应。
	mainLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sc := scenario
		turn := scenarioTurn
		scenarioTurn++
		mu.Unlock()

		flusher, _ := w.(http.Flusher)
		switch sc {
		case "streaming_reasoning_text":
			w.Header().Set("Content-Type", "text/event-stream")
			time.Sleep(60 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"c1","choices":[{"delta":{"reasoning_content":"先分析"}}]}`)
			time.Sleep(60 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"c1","choices":[{"delta":{"reasoning_content":"再作答"}}]}`)
			time.Sleep(40 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"c1","choices":[{"delta":{"content":"答案是"}}]}`)
			time.Sleep(60 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"c1","choices":[{"delta":{"content":"42"}}]}`)
			writeSSE(w, flusher, `{"id":"c1","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":900}}}`)
			writeSSE(w, flusher, `[DONE]`)

		case "consecutive_pure_tool_turns":
			w.Header().Set("Content-Type", "text/event-stream")
			switch turn {
			case 0:
				time.Sleep(45 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"t1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"timing_probe","arguments":""}}]}}]}`)
				time.Sleep(45 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"t1","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"sleepMs\":120}"}}]}}]}`)
				writeSSE(w, flusher, `{"id":"t1","choices":[],"usage":{"prompt_tokens":4000,"completion_tokens":100,"total_tokens":4100,"prompt_tokens_details":{"cached_tokens":3200}}}`)
				writeSSE(w, flusher, `[DONE]`)
			case 1:
				time.Sleep(80 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"t2","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-2","function":{"name":"timing_probe","arguments":""}}]}}]}`)
				time.Sleep(160 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"t2","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"sleepMs\":140}"}}]}}]}`)
				writeSSE(w, flusher, `{"id":"t2","choices":[],"usage":{"prompt_tokens":4500,"completion_tokens":10,"total_tokens":4510,"prompt_tokens_details":{"cached_tokens":4482}}}`)
				writeSSE(w, flusher, `[DONE]`)
			default:
				time.Sleep(30 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"t3","choices":[{"delta":{"content":"两轮工具已完成"}}]}`)
				writeSSE(w, flusher, `{"id":"t3","choices":[],"usage":{"prompt_tokens":4600,"completion_tokens":50,"total_tokens":4650,"prompt_tokens_details":{"cached_tokens":4550}}}`)
				writeSSE(w, flusher, `[DONE]`)
			}

		case "auto_async_real_tool":
			w.Header().Set("Content-Type", "text/event-stream")
			switch turn {
			case 0:
				time.Sleep(30 * time.Millisecond)
				writeSSE(w, flusher, `{"id":"a1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-slow","function":{"name":"timing_probe","arguments":"{\"sleepMs\":1400}"}}]}}]}`)
				writeSSE(w, flusher, `{"id":"a1","choices":[],"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"cached_tokens":1800}}}`)
				writeSSE(w, flusher, `[DONE]`)
			case 1:
				writeSSE(w, flusher, `{"id":"a2","choices":[{"delta":{"content":"已转入后台继续跑"}}]}`)
				writeSSE(w, flusher, `{"id":"a2","choices":[],"usage":{"prompt_tokens":2100,"completion_tokens":20,"total_tokens":2120,"prompt_tokens_details":{"cached_tokens":2000}}}`)
				writeSSE(w, flusher, `[DONE]`)
			default:
				writeSSE(w, flusher, `{"id":"a3","choices":[{"delta":{"content":"后台任务已回灌完毕"}}]}`)
				writeSSE(w, flusher, `{"id":"a3","choices":[],"usage":{"prompt_tokens":2200,"completion_tokens":20,"total_tokens":2220,"prompt_tokens_details":{"cached_tokens":2100}}}`)
				writeSSE(w, flusher, `[DONE]`)
			}

		case "fallback_winner":
			w.Header().Set("Content-Type", "text/event-stream")
			time.Sleep(40 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"fb-ok","choices":[{"delta":{"content":"兜底"}}]}`)
			time.Sleep(30 * time.Millisecond)
			writeSSE(w, flusher, `{"id":"fb-ok","choices":[{"delta":{"content":"成功"}}]}`)
			writeSSE(w, flusher, `{"id":"fb-ok","choices":[],"usage":{"prompt_tokens":500,"completion_tokens":20,"total_tokens":520,"prompt_tokens_details":{"cached_tokens":400}}}`)
			writeSSE(w, flusher, `[DONE]`)
		}
	}))
	defer mainLLM.Close()

	// 慢失败模型假服务端：每次睡眠 220ms 后返回 503，用于验证模型组兜底不把失败等待算进成功候选。
	slowFailLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(220 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"slow overloaded","type":"server_error"}}`))
	}))
	defer slowFailLLM.Close()

	stack := startTimingE2EStack(t, dataDir, toolBodiesRoot)

	// 注册主供应商、慢失败供应商、模型组与角色。
	for _, provider := range []types.Provider{
		{
			ID:               "p-main",
			Name:             "智纽-gpt",
			ConnectionMode:   types.ProviderConnectionModeAPI,
			Protocol:         "openai",
			BaseURL:          mainLLM.URL,
			Key:              "test-key",
			RegisteredModels: []types.ProviderRegisteredModel{{ID: "gpt-6.3-astra", SourceModelID: "gpt-6.3-astra", SupportsReasoning: true}},
		},
		{
			ID:               "p-slow-fail",
			Name:             "慢故障线路",
			ConnectionMode:   types.ProviderConnectionModeAPI,
			Protocol:         "openai",
			BaseURL:          slowFailLLM.URL,
			Key:              "test-key",
			RegisteredModels: []types.ProviderRegisteredModel{{ID: "gpt-6.3-astra", SourceModelID: "gpt-6.3-astra"}},
		},
	} {
		rec := stack.doJSON(t, http.MethodPost, "/api/providers", provider)
		if rec.Code != http.StatusCreated && rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
			t.Fatalf("create provider %s status=%d body=%s", provider.ID, rec.Code, rec.Body.String())
		}
	}

	groupRec := stack.doJSON(t, http.MethodPut, "/api/model-groups", []types.ModelGroup{{
		ID:   "g-fallback",
		Name: "兜底组",
		Models: []types.ModelGroupModel{{
			ID:       "auto-gpt",
			Strategy: types.RotationStrategyFallback,
			Members: []types.ModelGroupMember{
				{ProviderID: "p-slow-fail", ModelID: "gpt-6.3-astra", Weight: 1},
				{ProviderID: "p-main", ModelID: "gpt-6.3-astra", Weight: 1},
			},
		}},
	}})
	if groupRec.Code != http.StatusCreated && groupRec.Code != http.StatusOK && groupRec.Code != http.StatusNoContent {
		t.Fatalf("create model group status=%d body=%s", groupRec.Code, groupRec.Body.String())
	}

	role := types.Role{
		ID:      "timing-verifier",
		Name:    "计时验收官",
		Prompts: []types.PromptMessage{{ID: "sys-1", Role: "system", Content: "你是一个严格核验耗时事实的测试助手。"}},
		ModelConfig: types.ModelConfig{
			DefaultCandidateID: "cand-1",
			Candidates: []types.RoleModelCandidate{{
				ID:         "cand-1",
				Coordinate: types.ModelCoordinate{ProviderID: "p-main", ModelID: "gpt-6.3-astra"},
			}},
		},
		ToolPolicy: types.ToolPolicy{
			Tools:    []string{"timing_probe"},
			RunModes: map[string]types.ToolRunMode{"timing_probe": types.ToolRunDirect},
		},
	}
	roleRec := stack.doJSON(t, http.MethodPost, "/api/roles", role)
	if roleRec.Code != http.StatusCreated && roleRec.Code != http.StatusOK && roleRec.Code != http.StatusNoContent {
		t.Fatalf("create role status=%d body=%s", roleRec.Code, roleRec.Body.String())
	}

	// 场景 1：流式思考 + 多帧正文。
	setScenario("streaming_reasoning_text")
	s1ID, st1 := stack.startAndWaitRun(t, map[string]any{"roleId": role.ID, "message": "讲讲答案", "stream": true})
	if st1.Status != types.RunStatusCompleted {
		t.Fatalf("scenario 1 status=%s reason=%s", st1.Status, st1.Reason)
	}
	s1 := stack.getSession(t, role.ID, s1ID)
	var s1Assistant types.Message
	for _, m := range s1.Messages {
		if m.Type == "assistant" {
			s1Assistant = m
		}
	}
	if s1Assistant.FirstTokenMs < 40 || s1Assistant.ModelDurationMs < 180 {
		t.Fatalf("scenario 1 timing invalid: firstToken=%d model=%d", s1Assistant.FirstTokenMs, s1Assistant.ModelDurationMs)
	}
	if s1Assistant.RequestModel == nil || s1Assistant.RequestModel.ProviderName != "智纽-gpt" || s1Assistant.CacheRate == nil || *s1Assistant.CacheRate != 0.9 || s1Assistant.ContextTokens == nil || *s1Assistant.ContextTokens != 1200 {
		t.Fatalf("scenario 1 model facts invalid: %#v", s1Assistant)
	}
	var reasoningMs, textMs int64
	for _, p := range s1Assistant.Parts {
		if p.Type == "reasoning" {
			reasoningMs = p.DurationMs
		}
		if p.Type == "text" {
			textMs = p.DurationMs
		}
	}
	if reasoningMs < 40 || textMs < 40 {
		t.Fatalf("scenario 1 part durations invalid: reasoning=%d text=%d", reasoningMs, textMs)
	}

	// 场景 2：连续纯工具调用回合（精确复现截图问题，走真实编译工具进程）。
	setScenario("consecutive_pure_tool_turns")
	s2ID, st2 := stack.startAndWaitRun(t, map[string]any{"roleId": role.ID, "message": "连续跑两个探针工具", "stream": true})
	if st2.Status != types.RunStatusCompleted {
		t.Fatalf("scenario 2 status=%s reason=%s", st2.Status, st2.Reason)
	}
	s2 := stack.getSession(t, role.ID, s2ID)
	s2Assistants := make([]types.Message, 0, 3)
	for _, m := range s2.Messages {
		if m.Type == "assistant" {
			s2Assistants = append(s2Assistants, m)
		}
	}
	if len(s2Assistants) != 3 {
		t.Fatalf("scenario 2 assistants = %d, want 3", len(s2Assistants))
	}
	turn1, turn2 := s2Assistants[0], s2Assistants[1]
	if turn1.CacheRate == nil || *turn1.CacheRate != 0.80 || turn1.ContextTokens == nil || *turn1.ContextTokens != 4100 || turn1.RequestModel == nil || turn1.FirstTokenMs < 30 || turn1.ModelDurationMs >= 180 {
		t.Fatalf("scenario 2 turn 1 facts polluted or missing: %#v", turn1)
	}
	if turn2.CacheRate == nil || *turn2.CacheRate < 0.99 || turn2.ContextTokens == nil || *turn2.ContextTokens != 4510 || turn2.RequestModel == nil || turn2.FirstTokenMs < 50 || turn2.ModelDurationMs < 200 {
		t.Fatalf("scenario 2 turn 2 facts missing or invalid: %#v", turn2)
	}
	for idx, msg := range []types.Message{turn1, turn2} {
		var toolPart *types.MessagePart
		for i := range msg.Parts {
			if msg.Parts[i].Type == "tool" {
				toolPart = &msg.Parts[i]
			}
		}
		if toolPart == nil || toolPart.Result == nil || toolPart.Result.Status != "success" || toolPart.Result.DurationMs < 100 {
			var res any
			if toolPart != nil && toolPart.Result != nil {
				res = *toolPart.Result
			}
			t.Fatalf("scenario 2 turn %d real tool process part invalid: state=%v result=%#v", idx+1, toolPart.State, res)
		}
	}

	// 场景 3：自动转异步（1s 阈值）+ 真实慢工具（1.4s）后台跑完回灌。
	autoCfgRec := stack.doJSON(t, http.MethodPut, "/api/tools/auto-async/config", map[string]any{"enabled": true, "timeoutMs": 1000})
	if autoCfgRec.Code != http.StatusOK {
		t.Fatalf("PUT auto-async config status=%d body=%s", autoCfgRec.Code, autoCfgRec.Body.String())
	}
	setScenario("auto_async_real_tool")
	s3ID, st3 := stack.startAndWaitRun(t, map[string]any{"roleId": role.ID, "message": "跑慢工具触发自动转异步", "stream": true})
	if st3.Status != types.RunStatusCompleted {
		t.Fatalf("scenario 3 status=%s reason=%s", st3.Status, st3.Reason)
	}
	// 等待后台任务跑完并完成自动续跑回灌。
	var s3 types.Session
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s3 = stack.getSession(t, role.ID, s3ID)
		if len(s3.Messages) > 0 && strings.Contains(s3.Messages[len(s3.Messages)-1].Content, "后台任务已回灌完毕") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var takeoverPart *types.MessagePart
	var asyncResultMsg *types.Message
	for i := range s3.Messages {
		msg := &s3.Messages[i]
		if msg.Type == types.MessageTypeAsyncToolResult {
			asyncResultMsg = msg
		}
		for j := range msg.Parts {
			if msg.Parts[j].CallID == "call-slow" {
				takeoverPart = &msg.Parts[j]
			}
		}
	}
	if takeoverPart == nil || takeoverPart.State != "async_pending" || takeoverPart.Result == nil || takeoverPart.Result.DurationMs < 950 {
		t.Fatalf("scenario 3 takeover card must record >=950ms sync elapsed duration: %#v", takeoverPart)
	}
	if asyncResultMsg == nil || asyncResultMsg.ToolDurationMs < 1200 || asyncResultMsg.ModelDurationMs != 0 {
		t.Fatalf("scenario 3 async_tool_result must carry real total ToolDurationMs>=1200 and ModelDurationMs=0: %#v", asyncResultMsg)
	}

	// 场景 4：模型组兜底切换（220ms 慢失败候选 → 70ms 成功候选）。
	setScenario("fallback_winner")
	s4ID, st4 := stack.startAndWaitRun(t, map[string]any{
		"roleId":        role.ID,
		"message":       "走兜底组",
		"stream":        true,
		"modelOverride": map[string]any{"kind": "group", "groupId": "g-fallback", "modelId": "auto-gpt"},
	})
	if st4.Status != types.RunStatusCompleted {
		t.Fatalf("scenario 4 status=%s reason=%s", st4.Status, st4.Reason)
	}
	s4 := stack.getSession(t, role.ID, s4ID)
	s4Last := s4.Messages[len(s4.Messages)-1]
	if s4Last.RequestModel == nil || s4Last.RequestModel.ProviderID != "p-main" {
		t.Fatalf("scenario 4 requestModel = %#v, want p-main", s4Last.RequestModel)
	}
	if s4Last.ModelDurationMs <= 0 || s4Last.ModelDurationMs >= 200 {
		t.Fatalf("scenario 4 ModelDurationMs = %d, want < 200ms (must exclude 220ms failed candidate)", s4Last.ModelDurationMs)
	}
	if s4Last.FirstTokenMs <= 0 || s4Last.FirstTokenMs >= 180 {
		t.Fatalf("scenario 4 FirstTokenMs = %d, want < 180ms (must exclude 220ms failed candidate)", s4Last.FirstTokenMs)
	}

	// 模拟进程重启：用同一数据目录新建全栈实例，确认所有耗时与模型事实真实落盘不丢失。
	restarted := startTimingE2EStack(t, dataDir, toolBodiesRoot)
	reloadedS2 := restarted.getSession(t, role.ID, s2ID)
	if len(reloadedS2.Messages) != len(s2.Messages) {
		t.Fatalf("restarted s2 messages = %d, want %d", len(reloadedS2.Messages), len(s2.Messages))
	}
	reloadedS3 := restarted.getSession(t, role.ID, s3ID)
	foundAsyncAfterRestart := false
	for _, msg := range reloadedS3.Messages {
		if msg.Type == types.MessageTypeAsyncToolResult && msg.ToolDurationMs >= 1200 {
			foundAsyncAfterRestart = true
		}
	}
	if !foundAsyncAfterRestart {
		t.Fatalf("restarted s3 lost async_tool_result ToolDurationMs: %#v", reloadedS3.Messages)
	}
}
