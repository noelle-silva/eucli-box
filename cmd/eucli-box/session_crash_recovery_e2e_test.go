package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/types"
	agentruntime "eucli-box/src/agent-runtime-system"
	datastorage "eucli-box/src/data-storage-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	requestrecord "eucli-box/src/request-record-system"
)

type crashRecoveryE2EStubs struct {
	parallelLimitE2EStubs
	coordinate types.ModelCoordinate
}

func (s crashRecoveryE2EStubs) BuildContext(ctx context.Context, roleID string, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error) {
	return types.RoleContext{
		RoleID: roleID,
		ModelConfig: types.ModelConfig{
			DefaultCandidateID: "default",
			Candidates:         []types.RoleModelCandidate{{ID: "default", Coordinate: s.coordinate}},
		},
		Messages: session.Messages,
	}, nil
}

// TestSessionCrashRecoveryEndToEndWithRealStorageAndProvider 串联真实落盘存储、
// 真实模型协议适配（含 OpenAI 与 Anthropic 的严格工具历史校验）与运行时重启：
// 模拟工具执行途中宿主被强杀后重启，确认磁盘上的未决工具部件与僵尸状态自动收口，
// 且重启后直接发新消息不会再触发 assistant tool history is missing tool result。
func TestSessionCrashRecoveryEndToEndWithRealStorageAndProvider(t *testing.T) {
	cases := []struct {
		name           string
		protocol       types.ProviderProtocol
		responseBody   string
		assertBodyFunc func(t *testing.T, body string)
	}{
		{
			name:         "openai",
			protocol:     types.ProviderProtocolOpenAI,
			responseBody: `{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"recovered ok"},"finish_reason":"stop"}]}`,
			assertBodyFunc: func(t *testing.T, body string) {
				t.Helper()
				if !strings.Contains(body, `"role":"tool"`) || !strings.Contains(body, `"tool_call_id":"call-crashed"`) {
					t.Fatalf("openai request missing recovered tool message: %s", body)
				}
				if !strings.Contains(body, types.ToolExecutionNoticeHostProcessGone) {
					t.Fatalf("openai request missing host process gone notice: %s", body)
				}
			},
		},
		{
			name:         "anthropic",
			protocol:     types.ProviderProtocolAnthropicLatest,
			responseBody: `{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"text","text":"recovered ok"}],"stop_reason":"end_turn"}`,
			assertBodyFunc: func(t *testing.T, body string) {
				t.Helper()
				if !strings.Contains(body, `"type":"tool_result"`) || !strings.Contains(body, `"tool_use_id":"call-crashed"`) {
					t.Fatalf("anthropic request missing recovered tool_result block: %s", body)
				}
				if !strings.Contains(body, types.ToolExecutionNoticeHostProcessGone) {
					t.Fatalf("anthropic request missing host process gone notice: %s", body)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			now := time.Now().UTC()
			if err := datastorage.WriteStorageVersion(ctx, root, datastorage.StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatalf("WriteStorageVersion() error = %v", err)
			}

			var bodyMu sync.Mutex
			var capturedBody string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				bodyMu.Lock()
				capturedBody = string(raw)
				bodyMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.responseBody))
			}))
			defer upstream.Close()

			storage, err := datastorage.NewSystem(datastorage.Config{RootDir: root})
			if err != nil {
				t.Fatalf("datastorage.NewSystem() error = %v", err)
			}
			if err := storage.Initialize(ctx); err != nil {
				t.Fatalf("storage.Initialize() error = %v", err)
			}
			if err := storage.SaveRole(ctx, types.Role{ID: "developer", Name: "Developer", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatalf("SaveRole() error = %v", err)
			}
			if err := storage.SaveProvider(ctx, types.Provider{
				ID:               "mock-provider",
				Name:             "Mock",
				ConnectionMode:   types.ProviderConnectionModeAPI,
				BaseURL:          upstream.URL,
				Protocol:         tc.protocol,
				APIKeys:          []types.ProviderAPIKey{{ID: "k1", Name: "Primary", Key: "sk-test", Enabled: true, Weight: 1}},
				RegisteredModels: []types.ProviderRegisteredModel{{ID: "model-1", SourceModelID: "model-1"}},
			}); err != nil {
				t.Fatalf("SaveProvider() error = %v", err)
			}

			// 模拟上一代宿主进程在工具执行期间被强杀后留下的落盘会话。
			crashedSession := types.Session{
				ID:         "session-crashed",
				RoleID:     "developer",
				Title:      "Crash Test",
				Status:     string(types.RunStatusRunning),
				CreatedAt:  now,
				UpdatedAt:  now,
				LastActive: now,
				Messages: []types.Message{
					{ID: "u1", Type: "user", Content: "check status", BranchID: "main", CreatedAt: now, UpdatedAt: now},
					{
						ID:              "a1",
						Type:            "assistant",
						Content:         "running tool",
						BranchID:        "main",
						ParentMessageID: "u1",
						Parts: []types.MessagePart{{
							ID:        "part-1",
							Type:      "tool",
							CallID:    "call-crashed",
							ToolName:  "shell_command",
							Input:     map[string]any{"command": "sleep 60"},
							State:     "running",
							CreatedAt: now,
							UpdatedAt: now,
						}},
						CreatedAt: now,
						UpdatedAt: now,
					},
				},
			}
			if err := storage.SaveSession(ctx, crashedSession); err != nil {
				t.Fatalf("SaveSession() error = %v", err)
			}

			// 模拟宿主重启：用同一数据目录新建存储、模型供应商与运行时。
			restartedStorage, err := datastorage.NewSystem(datastorage.Config{RootDir: root})
			if err != nil {
				t.Fatalf("restarted datastorage.NewSystem() error = %v", err)
			}
			if err := restartedStorage.Initialize(ctx); err != nil {
				t.Fatalf("restarted storage.Initialize() error = %v", err)
			}
			network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: time.Millisecond * time.Duration(types.ModelRequestCompletionTimeoutMaxMs)})
			if err != nil {
				t.Fatalf("networkrequest.NewSystem() error = %v", err)
			}
			records, err := requestrecord.NewSystem(network, restartedStorage)
			if err != nil {
				t.Fatalf("requestrecord.NewSystem() error = %v", err)
			}
			provider, err := modelprovider.NewSystem(modelprovider.Config{}, records, restartedStorage)
			if err != nil {
				t.Fatalf("modelprovider.NewSystem() error = %v", err)
			}
			stubs := crashRecoveryE2EStubs{
				coordinate: types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "mock-provider", ModelID: "model-1"},
			}
			runtime, err := agentruntime.NewSystem(agentruntime.Config{}, restartedStorage, stubs, provider, stubs, stubs)
			if err != nil {
				t.Fatalf("agentruntime.NewSystem() error = %v", err)
			}
			// 触发就绪后的启动维护链路：增量校验索引 + 按索引精准崩溃自愈。
			if err := restartedStorage.SyncIndexes(ctx); err != nil {
				t.Fatalf("restartedStorage.SyncIndexes() error = %v", err)
			}
			runtime.RecoverPersistedSessions(ctx)

			// 1. 重启后未发消息前，磁盘事实已经收口。
			recovered, err := restartedStorage.LoadSession(ctx, "developer", "session-crashed")
			if err != nil {
				t.Fatalf("LoadSession() error = %v", err)
			}
			if recovered.Status != string(types.RunStatusFailed) {
				t.Fatalf("recovered status = %q, want failed", recovered.Status)
			}
			if len(recovered.Messages) != 2 {
				t.Fatalf("recovered messages = %#v", recovered.Messages)
			}
			var part *types.MessagePart
			for idx := range recovered.Messages[1].Parts {
				candidate := &recovered.Messages[1].Parts[idx]
				if candidate.Type == "tool" && candidate.CallID == "call-crashed" {
					part = candidate
					break
				}
			}
			if part == nil || part.State != "error" || part.Result == nil || part.Result.Status != types.ToolStatusFailed {
				t.Fatalf("recovered tool part = %#v", part)
			}

			// 2. 重启后直接在同一会话发新消息：必须通过真实 model-provider-system 校验并正常完成。
			events, unsubscribe, err := runtime.Subscribe(ctx)
			if err != nil {
				t.Fatalf("Subscribe() error = %v", err)
			}
			defer unsubscribe()

			state, err := runtime.StartRun(ctx, types.RunRequest{
				RoleID:    "developer",
				SessionID: "session-crashed",
				Stream:    types.BoolPtr(false),
				Message:   "continue after restart",
			})
			if err != nil {
				t.Fatalf("StartRun() error = %v", err)
			}

			deadline := time.After(5 * time.Second)
			for {
				select {
				case event := <-events:
					if event.RunID != state.ID {
						continue
					}
					switch event.Type {
					case "run_completed":
						goto runFinished
					case "run_failed", "run_cancelled":
						current, _ := runtime.GetRun(ctx, state.ID)
						raw, _ := json.Marshal(current)
						t.Fatalf("run did not complete (%s): %s", event.Type, string(raw))
					}
				case <-deadline:
					t.Fatal("timed out waiting for post-recovery run to complete")
				}
			}
		runFinished:

			bodyMu.Lock()
			body := capturedBody
			bodyMu.Unlock()
			tc.assertBodyFunc(t, body)
		})
	}
}
