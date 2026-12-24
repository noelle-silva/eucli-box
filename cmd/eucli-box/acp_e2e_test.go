package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/launchconfig"
	"eucli-box/pkg/localrun"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
	accesssystem "eucli-box/src/access-system"
	acpsystem "eucli-box/src/acp-system"
	agentruntime "eucli-box/src/agent-runtime-system"
	apirelay "eucli-box/src/api-relay-system"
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

const (
	acpE2EGatewayKey  = "acp-e2e-gateway-token"
	acpE2EUpstreamKey = "acp-e2e-upstream-token"
)

func TestACPCLIFlagsAndTargetResolution(t *testing.T) {
	t.Parallel()

	t.Run("parseCLIOptions parses ACP flags alongside existing flags", func(t *testing.T) {
		t.Parallel()

		opts, help, err := parseCLIOptions([]string{
			"-acp",
			"-acp-url", "http://127.0.0.1:9999",
			"-acp-key", "test-key",
			"-data-dir", "/tmp/box-acp-data",
			"-instance", "acp-dev",
			"-port", "18888",
		}, &bytes.Buffer{})
		if err != nil || help {
			t.Fatalf("parseCLIOptions() = %+v, help=%t, err=%v", opts, help, err)
		}
		if !opts.acp {
			t.Fatalf("expected opts.acp = true, got false")
		}
		if opts.acpURL != "http://127.0.0.1:9999" || opts.acpKey != "test-key" {
			t.Fatalf("unexpected ACP flags: url=%q key=%q", opts.acpURL, opts.acpKey)
		}
		if opts.dataDir != "/tmp/box-acp-data" || opts.instance != "acp-dev" || opts.port != "18888" {
			t.Fatalf("unexpected core flags: %+v", opts)
		}

		defaultOpts, help, err := parseCLIOptions([]string{"-instance", "plain-box"}, &bytes.Buffer{})
		if err != nil || help {
			t.Fatalf("parseCLIOptions(default) = %+v, help=%t, err=%v", defaultOpts, help, err)
		}
		if defaultOpts.acp || defaultOpts.acpURL != "" || defaultOpts.acpKey != "" {
			t.Fatalf("expected ACP flags empty by default, got %+v", defaultOpts)
		}
	})

	emptyEnv := func(string) string { return "" }

	t.Run("explicit HTTP acp-url converts to ws /ws/acp and uses explicit key", func(t *testing.T) {
		t.Parallel()

		got, err := resolveACPRelayTarget(cliOptions{
			acp:    true,
			acpURL: "http://127.0.0.1:9999",
			acpKey: "test-key",
		}, launchconfig.Config{}, t.TempDir(), emptyEnv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget() error = %v", err)
		}
		if got.WSURL != "ws://127.0.0.1:9999/ws/acp" || got.Key != "test-key" {
			t.Fatalf("resolveACPRelayTarget() = %+v, want WSURL=ws://127.0.0.1:9999/ws/acp Key=test-key", got)
		}
	})

	t.Run("explicit ws /ws/acp URL is preserved cleanly", func(t *testing.T) {
		t.Parallel()

		got, err := resolveACPRelayTarget(cliOptions{
			acp:    true,
			acpURL: "ws://127.0.0.1:9999/ws/acp",
			acpKey: "ws-explicit-token",
		}, launchconfig.Config{}, t.TempDir(), emptyEnv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget() error = %v", err)
		}
		if got.WSURL != "ws://127.0.0.1:9999/ws/acp" || got.Key != "ws-explicit-token" {
			t.Fatalf("resolveACPRelayTarget() = %+v, want WSURL=ws://127.0.0.1:9999/ws/acp Key=ws-explicit-token", got)
		}
	})

	t.Run("env vars work when flags omitted and flags override env vars", func(t *testing.T) {
		t.Parallel()

		env := map[string]string{
			envACPURL: "http://127.0.0.1:9876",
			envACPKey: "env-acp-token",
		}
		getenv := func(k string) string { return env[k] }

		fromEnv, err := resolveACPRelayTarget(cliOptions{acp: true}, launchconfig.Config{}, t.TempDir(), getenv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget(env) error = %v", err)
		}
		if fromEnv.WSURL != "ws://127.0.0.1:9876/ws/acp" || fromEnv.Key != "env-acp-token" {
			t.Fatalf("fromEnv = %+v, want WSURL=ws://127.0.0.1:9876/ws/acp Key=env-acp-token", fromEnv)
		}

		fromFlags, err := resolveACPRelayTarget(cliOptions{
			acp:    true,
			acpURL: "ws://127.0.0.1:9999/ws/acp",
			acpKey: "flag-acp-token",
		}, launchconfig.Config{}, t.TempDir(), getenv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget(flag override) error = %v", err)
		}
		if fromFlags.WSURL != "ws://127.0.0.1:9999/ws/acp" || fromFlags.Key != "flag-acp-token" {
			t.Fatalf("fromFlags = %+v, want WSURL=ws://127.0.0.1:9999/ws/acp Key=flag-acp-token", fromFlags)
		}
	})

	t.Run("fallback reads service-profile.json from -data-dir without creating or acquiring data.lock", func(t *testing.T) {
		t.Parallel()

		dataDir := filepath.Join(t.TempDir(), "box-flag", "data")
		writeACPTestServiceProfile(t, dataDir, 18765, "profile-flag-token")
		lockPath := mustACPDataLockPath(t, dataDir)

		got, err := resolveACPRelayTarget(cliOptions{
			acp:     true,
			dataDir: dataDir,
		}, launchconfig.Config{}, t.TempDir(), emptyEnv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget(-data-dir) error = %v", err)
		}
		if got.WSURL != "ws://127.0.0.1:18765/ws/acp" || got.Key != "profile-flag-token" {
			t.Fatalf("got = %+v, want WSURL=ws://127.0.0.1:18765/ws/acp Key=profile-flag-token", got)
		}
		if _, statErr := os.Stat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("resolveACPRelayTarget must not create data.lock at %s (statErr=%v)", lockPath, statErr)
		}

		// Simulate a running single-instance Box holding data.lock; relay target resolution must still succeed.
		lock, err := localrun.AcquireDataLock(dataDir)
		if err != nil {
			t.Fatalf("AcquireDataLock() error = %v", err)
		}
		defer func() { _ = lock.Release() }()

		gotUnderLock, err := resolveACPRelayTarget(cliOptions{
			acp:     true,
			dataDir: dataDir,
		}, launchconfig.Config{}, t.TempDir(), emptyEnv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget while data.lock is held error = %v", err)
		}
		if gotUnderLock != got {
			t.Fatalf("gotUnderLock = %+v, want %+v", gotUnderLock, got)
		}
	})

	t.Run("fallback reads service-profile.json from EUCLI_BOX_DATA_DIR without creating data.lock", func(t *testing.T) {
		t.Parallel()

		dataDir := filepath.Join(t.TempDir(), "box-env", "data")
		writeACPTestServiceProfile(t, dataDir, 18766, "profile-env-token")
		lockPath := mustACPDataLockPath(t, dataDir)

		getenv := func(k string) string {
			if k == envDataDir {
				return dataDir
			}
			return ""
		}
		got, err := resolveACPRelayTarget(cliOptions{acp: true}, launchconfig.Config{}, t.TempDir(), getenv)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget(EUCLI_BOX_DATA_DIR) error = %v", err)
		}
		if got.WSURL != "ws://127.0.0.1:18766/ws/acp" || got.Key != "profile-env-token" {
			t.Fatalf("got = %+v, want WSURL=ws://127.0.0.1:18766/ws/acp Key=profile-env-token", got)
		}
		if _, statErr := os.Stat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("resolveACPRelayTarget must not create data.lock at %s (statErr=%v)", lockPath, statErr)
		}
	})

	t.Run("fallback reads service-profile.json from launch.local.json without creating data.lock", func(t *testing.T) {
		t.Parallel()

		launchRoot := filepath.Join(t.TempDir(), "box-launch")
		dataDir := filepath.Join(launchRoot, "data")
		writeACPTestServiceProfile(t, dataDir, 18767, "profile-launch-token")
		lockPath := mustACPDataLockPath(t, dataDir)

		got, err := resolveACPRelayTarget(
			cliOptions{acp: true},
			launchconfig.Config{DataDir: launchRoot},
			t.TempDir(),
			emptyEnv,
		)
		if err != nil {
			t.Fatalf("resolveACPRelayTarget(launch.local.json) error = %v", err)
		}
		if got.WSURL != "ws://127.0.0.1:18767/ws/acp" || got.Key != "profile-launch-token" {
			t.Fatalf("got = %+v, want WSURL=ws://127.0.0.1:18767/ws/acp Key=profile-launch-token", got)
		}
		if _, statErr := os.Stat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("resolveACPRelayTarget must not create data.lock at %s (statErr=%v)", lockPath, statErr)
		}
	})

	t.Run("missing service-profile.json and no URL returns clear error", func(t *testing.T) {
		t.Parallel()

		missingDataDir := filepath.Join(t.TempDir(), "missing-profile", "data")
		if err := os.MkdirAll(missingDataDir, 0o755); err != nil {
			t.Fatalf("MkdirAll() error = %v", err)
		}

		_, err := resolveACPRelayTarget(cliOptions{
			acp:     true,
			dataDir: missingDataDir,
		}, launchconfig.Config{}, t.TempDir(), emptyEnv)
		if err == nil {
			t.Fatal("expected error when service-profile.json is missing and no URL is specified")
		}
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "not implemented") {
			t.Fatalf("expected clear target resolution error, got unimplemented stub: %v", err)
		}
		if !errors.Is(err, os.ErrNotExist) &&
			!strings.Contains(lower, "service-profile") &&
			!strings.Contains(lower, "acp-url") &&
			!strings.Contains(err.Error(), "画像") {
			t.Fatalf("expected clear error mentioning service-profile / acp-url / missing file, got: %v", err)
		}
	})
}

func TestACPEndToEndRealStack(t *testing.T) {
	stack := newACPE2EStack(t)

	t.Run("real /ws/acp full session lifecycle", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		client := dialACPWebSocketClient(t, stack.acpWSURL(), stack.gatewayKey)
		defer client.Close()

		var initResp acpsystem.InitializeResponse
		if err := client.Call(ctx, acpsystem.MethodInitialize, acpsystem.InitializeRequest{
			ProtocolVersion: acpsystem.ProtocolVersionV1,
			ClientInfo:      &acpsystem.Implementation{Name: "acp-e2e-suite", Version: "1.0.0"},
		}, &initResp); err != nil {
			t.Fatalf("initialize error = %v", err)
		}
		if initResp.ProtocolVersion != acpsystem.ProtocolVersionV1 {
			t.Fatalf("initialize protocolVersion = %d, want %d", initResp.ProtocolVersion, acpsystem.ProtocolVersionV1)
		}
		if !initResp.AgentCapabilities.LoadSession {
			t.Fatalf("initialize agentCapabilities.loadSession = false, want true")
		}
		if initResp.AgentCapabilities.SessionCapabilities == nil ||
			initResp.AgentCapabilities.SessionCapabilities.List == nil ||
			initResp.AgentCapabilities.SessionCapabilities.Delete == nil ||
			initResp.AgentCapabilities.SessionCapabilities.Title == nil {
			t.Fatalf("initialize missing expected sessionCapabilities: %+v", initResp.AgentCapabilities.SessionCapabilities)
		}

		var newResp acpsystem.NewSessionResponse
		if err := client.Call(ctx, acpsystem.MethodSessionNew, acpsystem.NewSessionRequest{
			CWD:        stack.wsDir,
			MCPServers: []json.RawMessage{},
		}, &newResp); err != nil {
			t.Fatalf("session/new error = %v", err)
		}
		if strings.TrimSpace(newResp.SessionID) == "" {
			t.Fatalf("session/new returned empty sessionId")
		}
		assertACPConfigOptionValue(t, newResp.ConfigOptions, acpsystem.ConfigIDRole, "role-workspace")
		assertACPConfigOptionExists(t, newResp.ConfigOptions, acpsystem.ConfigIDModel)
		assertACPConfigOptionExists(t, newResp.ConfigOptions, acpsystem.ConfigIDThoughtLevel)
		assertACPConfigOptionExists(t, newResp.ConfigOptions, acpsystem.ConfigIDStream)
		if newResp.Modes != nil && newResp.Modes.CurrentModeID != "role-workspace" {
			t.Fatalf("session/new modes.currentModeId = %q, want role-workspace", newResp.Modes.CurrentModeID)
		}

		// Verify workspace matching created a real workspace session under ws-acp-project + role-workspace.
		wsSessions, err := stack.storage.ListWorkspaceSessions(ctx, stack.workspaceID, "role-workspace")
		if err != nil {
			t.Fatalf("ListWorkspaceSessions() error = %v", err)
		}
		if len(wsSessions) == 0 {
			t.Fatalf("expected session/new with cwd=%s to persist a workspace session under %s/role-workspace", stack.wsDir, stack.workspaceID)
		}

		client.ClearNotifications()
		promptText := "Explain ACP lifecycle streaming"
		var promptResp acpsystem.PromptResponse
		if err := client.Call(ctx, acpsystem.MethodSessionPrompt, acpsystem.PromptRequest{
			SessionID: newResp.SessionID,
			Prompt:    []acpsystem.ContentBlock{{Type: "text", Text: promptText}},
		}, &promptResp); err != nil {
			t.Fatalf("session/prompt error = %v", err)
		}
		if promptResp.StopReason != acpsystem.StopReasonEndTurn {
			t.Fatalf("session/prompt stopReason = %q, want %q", promptResp.StopReason, acpsystem.StopReasonEndTurn)
		}

		thoughtText, msgText, _ := collectACPSessionChunkTexts(client.Notifications(), newResp.SessionID)
		if !strings.Contains(thoughtText, "Thinking:") || !strings.Contains(thoughtText, "analyzing request") {
			t.Fatalf("expected streamed agent_thought_chunk containing reasoning, got %q", thoughtText)
		}
		if !strings.Contains(msgText, "Answer for "+promptText) {
			t.Fatalf("expected streamed agent_message_chunk containing %q, got %q", "Answer for "+promptText, msgText)
		}

		var listResp acpsystem.ListSessionsResponse
		if err := client.Call(ctx, acpsystem.MethodSessionList, acpsystem.ListSessionsRequest{
			CWD: stack.wsDir,
		}, &listResp); err != nil {
			t.Fatalf("session/list error = %v", err)
		}
		if !containsACPSessionID(listResp.Sessions, newResp.SessionID) {
			t.Fatalf("session/list did not include %q: %+v", newResp.SessionID, listResp.Sessions)
		}

		const updatedTitle = "ACP Lifecycle Renamed Session"
		var titleResp acpsystem.SetSessionTitleResponse
		if err := client.Call(ctx, acpsystem.MethodSessionSetTitle, acpsystem.SetSessionTitleRequest{
			SessionID: newResp.SessionID,
			Title:     updatedTitle,
		}, &titleResp); err != nil {
			t.Fatalf("session/set_title error = %v", err)
		}
		if titleResp.Title != updatedTitle {
			t.Fatalf("session/set_title returned %q, want %q", titleResp.Title, updatedTitle)
		}

		var listAfterTitle acpsystem.ListSessionsResponse
		if err := client.Call(ctx, acpsystem.MethodSessionList, acpsystem.ListSessionsRequest{
			CWD: stack.wsDir,
		}, &listAfterTitle); err != nil {
			t.Fatalf("session/list after set_title error = %v", err)
		}
		foundTitle, ok := findACPSessionTitle(listAfterTitle.Sessions, newResp.SessionID)
		if !ok || foundTitle != updatedTitle {
			t.Fatalf("session/list after set_title found=%t title=%q, want %q", ok, foundTitle, updatedTitle)
		}

		// Close first WebSocket connection, reconnect on a fresh connection, and load history.
		client.Close()

		reconnected := dialACPWebSocketClient(t, stack.acpWSURL(), stack.gatewayKey)
		defer reconnected.Close()

		var reconnectInit acpsystem.InitializeResponse
		if err := reconnected.Call(ctx, acpsystem.MethodInitialize, acpsystem.InitializeRequest{
			ProtocolVersion: acpsystem.ProtocolVersionV1,
			ClientInfo:      &acpsystem.Implementation{Name: "acp-e2e-reconnect", Version: "1.0.0"},
		}, &reconnectInit); err != nil {
			t.Fatalf("reconnected initialize error = %v", err)
		}

		reconnected.ClearNotifications()
		var loadResp acpsystem.LoadSessionResponse
		if err := reconnected.Call(ctx, acpsystem.MethodSessionLoad, acpsystem.LoadSessionRequest{
			SessionID:  newResp.SessionID,
			CWD:        stack.wsDir,
			MCPServers: []json.RawMessage{},
		}, &loadResp); err != nil {
			t.Fatalf("session/load error = %v", err)
		}
		assertACPConfigOptionValue(t, loadResp.ConfigOptions, acpsystem.ConfigIDRole, "role-workspace")

		replayThought, replayMsg, replayUser := collectACPSessionChunkTexts(reconnected.Notifications(), newResp.SessionID)
		if !strings.Contains(replayUser, promptText) {
			t.Fatalf("session/load history replay missing user_message_chunk %q, got %q", promptText, replayUser)
		}
		if !strings.Contains(replayThought, "Thinking:") {
			t.Fatalf("session/load history replay missing agent_thought_chunk, got %q", replayThought)
		}
		if !strings.Contains(replayMsg, "Answer for "+promptText) {
			t.Fatalf("session/load history replay missing agent_message_chunk %q, got %q", "Answer for "+promptText, replayMsg)
		}

		var delResp acpsystem.DeleteSessionResponse
		if err := reconnected.Call(ctx, acpsystem.MethodSessionDelete, acpsystem.DeleteSessionRequest{
			SessionID: newResp.SessionID,
		}, &delResp); err != nil {
			t.Fatalf("session/delete error = %v", err)
		}

		var listAfterDelete acpsystem.ListSessionsResponse
		if err := reconnected.Call(ctx, acpsystem.MethodSessionList, acpsystem.ListSessionsRequest{
			CWD: stack.wsDir,
		}, &listAfterDelete); err != nil {
			t.Fatalf("session/list after delete error = %v", err)
		}
		if containsACPSessionID(listAfterDelete.Sessions, newResp.SessionID) {
			t.Fatalf("session/list still contains deleted session %q", newResp.SessionID)
		}
	})

	t.Run("two concurrent stdio relays to single Box instance", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		client1 := startACPStdioRelayClient(t, stack.acpWSURL(), stack.gatewayKey)
		defer client1.Close()

		client2 := startACPStdioRelayClient(t, stack.acpWSURL(), stack.gatewayKey)
		defer client2.Close()

		type relayOutcome struct {
			sessionID string
			thought   string
			message   string
			err       error
		}

		startBarrier := make(chan struct{})
		runClient := func(client *acpTestRPCClient, name string, prompt string) relayOutcome {
			<-startBarrier

			var initResp acpsystem.InitializeResponse
			if err := client.Call(ctx, acpsystem.MethodInitialize, acpsystem.InitializeRequest{
				ProtocolVersion: acpsystem.ProtocolVersionV1,
				ClientInfo:      &acpsystem.Implementation{Name: name, Version: "1.0.0"},
			}, &initResp); err != nil {
				return relayOutcome{err: fmt.Errorf("%s initialize: %w", name, err)}
			}

			var newResp acpsystem.NewSessionResponse
			if err := client.Call(ctx, acpsystem.MethodSessionNew, acpsystem.NewSessionRequest{
				CWD:        stack.wsDir,
				MCPServers: []json.RawMessage{},
			}, &newResp); err != nil {
				return relayOutcome{err: fmt.Errorf("%s session/new: %w", name, err)}
			}

			client.ClearNotifications()
			var promptResp acpsystem.PromptResponse
			if err := client.Call(ctx, acpsystem.MethodSessionPrompt, acpsystem.PromptRequest{
				SessionID: newResp.SessionID,
				Prompt:    []acpsystem.ContentBlock{{Type: "text", Text: prompt}},
			}, &promptResp); err != nil {
				return relayOutcome{err: fmt.Errorf("%s session/prompt: %w", name, err)}
			}
			if promptResp.StopReason != acpsystem.StopReasonEndTurn {
				return relayOutcome{err: fmt.Errorf("%s stopReason = %q, want %q", name, promptResp.StopReason, acpsystem.StopReasonEndTurn)}
			}
			thought, msg, _ := collectACPSessionChunkTexts(client.Notifications(), newResp.SessionID)
			return relayOutcome{
				sessionID: newResp.SessionID,
				thought:   thought,
				message:   msg,
			}
		}

		res1Ch := make(chan relayOutcome, 1)
		res2Ch := make(chan relayOutcome, 1)
		go func() { res1Ch <- runClient(client1, "stdio-client-1", "concurrent-alpha-request") }()
		go func() { res2Ch <- runClient(client2, "stdio-client-2", "concurrent-beta-request") }()
		close(startBarrier)

		res1 := <-res1Ch
		res2 := <-res2Ch
		if res1.err != nil {
			t.Fatalf("stdio relay client 1 failed: %v", res1.err)
		}
		if res2.err != nil {
			t.Fatalf("stdio relay client 2 failed: %v", res2.err)
		}
		if res1.sessionID == "" || res2.sessionID == "" || res1.sessionID == res2.sessionID {
			t.Fatalf("expected two distinct non-empty session IDs, got %q and %q", res1.sessionID, res2.sessionID)
		}
		if !strings.Contains(res1.message, "Answer for concurrent-alpha-request") {
			t.Fatalf("client 1 message = %q, want Answer for concurrent-alpha-request", res1.message)
		}
		if !strings.Contains(res2.message, "Answer for concurrent-beta-request") {
			t.Fatalf("client 2 message = %q, want Answer for concurrent-beta-request", res2.message)
		}

		// Both stdio clients share the same Box storage: client 2 sees client 1's session in session/list.
		var listResp acpsystem.ListSessionsResponse
		if err := client2.Call(ctx, acpsystem.MethodSessionList, acpsystem.ListSessionsRequest{
			CWD: stack.wsDir,
		}, &listResp); err != nil {
			t.Fatalf("client 2 session/list error = %v", err)
		}
		if !containsACPSessionID(listResp.Sessions, res1.sessionID) || !containsACPSessionID(listResp.Sessions, res2.sessionID) {
			t.Fatalf("client 2 session/list missing shared sessions (%q, %q): %+v", res1.sessionID, res2.sessionID, listResp.Sessions)
		}
	})

	t.Run("cancellation E2E", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		client := dialACPWebSocketClient(t, stack.acpWSURL(), stack.gatewayKey)
		defer client.Close()

		var initResp acpsystem.InitializeResponse
		if err := client.Call(ctx, acpsystem.MethodInitialize, acpsystem.InitializeRequest{
			ProtocolVersion: acpsystem.ProtocolVersionV1,
			ClientInfo:      &acpsystem.Implementation{Name: "acp-e2e-cancel", Version: "1.0.0"},
		}, &initResp); err != nil {
			t.Fatalf("initialize error = %v", err)
		}

		var newResp acpsystem.NewSessionResponse
		if err := client.Call(ctx, acpsystem.MethodSessionNew, acpsystem.NewSessionRequest{
			CWD:        stack.wsDir,
			MCPServers: []json.RawMessage{},
		}, &newResp); err != nil {
			t.Fatalf("session/new error = %v", err)
		}

		blockStarted := stack.llm.EnableBlocking()
		defer stack.llm.DisableBlocking()

		promptCh, err := client.StartCall(acpsystem.MethodSessionPrompt, acpsystem.PromptRequest{
			SessionID: newResp.SessionID,
			Prompt:    []acpsystem.ContentBlock{{Type: "text", Text: "long blocking task"}},
		})
		if err != nil {
			t.Fatalf("start blocking session/prompt error = %v", err)
		}

		select {
		case <-blockStarted:
		case early := <-promptCh:
			t.Fatalf("blocking prompt ended before stream started: err=%v result=%s", early.err, string(early.result))
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for blocking SSE stream to start")
		}

		cancelSentAt := time.Now()
		if err := client.Notify(acpsystem.MethodSessionCancel, acpsystem.CancelNotification{
			SessionID: newResp.SessionID,
		}); err != nil {
			t.Fatalf("send session/cancel notification error = %v", err)
		}

		var cancelOutcome acpRPCResult
		select {
		case cancelOutcome = <-promptCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for cancelled session/prompt response")
		}
		if cancelOutcome.err != nil {
			t.Fatalf("cancelled session/prompt returned RPC error = %v", cancelOutcome.err)
		}
		var cancelResp acpsystem.PromptResponse
		if err := json.Unmarshal(cancelOutcome.result, &cancelResp); err != nil {
			t.Fatalf("unmarshal cancelled PromptResponse error = %v (raw=%s)", err, string(cancelOutcome.result))
		}
		if cancelResp.StopReason != acpsystem.StopReasonCancelled {
			t.Fatalf("cancelled session/prompt stopReason = %q, want %q", cancelResp.StopReason, acpsystem.StopReasonCancelled)
		}
		if elapsed := time.Since(cancelSentAt); elapsed > 3*time.Second {
			t.Fatalf("cancellation took too long: %v", elapsed)
		}

		// Restore normal streaming and verify a follow-up prompt on the same session succeeds.
		stack.llm.DisableBlocking()
		client.ClearNotifications()

		followUpText := "follow-up after cancel"
		var followUpResp acpsystem.PromptResponse
		if err := client.Call(ctx, acpsystem.MethodSessionPrompt, acpsystem.PromptRequest{
			SessionID: newResp.SessionID,
			Prompt:    []acpsystem.ContentBlock{{Type: "text", Text: followUpText}},
		}, &followUpResp); err != nil {
			t.Fatalf("follow-up session/prompt error = %v", err)
		}
		if followUpResp.StopReason != acpsystem.StopReasonEndTurn {
			t.Fatalf("follow-up stopReason = %q, want %q", followUpResp.StopReason, acpsystem.StopReasonEndTurn)
		}
		_, followUpMsg, _ := collectACPSessionChunkTexts(client.Notifications(), newResp.SessionID)
		if !strings.Contains(followUpMsg, "Answer for "+followUpText) {
			t.Fatalf("follow-up message = %q, want Answer for %s", followUpMsg, followUpText)
		}
	})

	t.Run("zero regression on existing REST and /ws/events", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		httpClient := &http.Client{Timeout: 5 * time.Second}

		// 1. Existing REST GET /api/roles works identically with Bearer auth.
		rolesReq, err := http.NewRequestWithContext(ctx, http.MethodGet, stack.gateway.Endpoint()+"/api/roles", nil)
		if err != nil {
			t.Fatalf("NewRequest(GET /api/roles) error = %v", err)
		}
		rolesReq.Header.Set("Authorization", "Bearer "+stack.gatewayKey)
		rolesResp, err := httpClient.Do(rolesReq)
		if err != nil {
			t.Fatalf("GET /api/roles error = %v", err)
		}
		defer func() { _ = rolesResp.Body.Close() }()
		if rolesResp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(rolesResp.Body)
			t.Fatalf("GET /api/roles status = %d, body = %s", rolesResp.StatusCode, string(body))
		}
		var rolesPayload struct {
			Data []types.RoleSummary `json:"data"`
		}
		if err := json.NewDecoder(rolesResp.Body).Decode(&rolesPayload); err != nil {
			t.Fatalf("decode GET /api/roles error = %v", err)
		}
		seenRoles := map[string]bool{}
		for _, role := range rolesPayload.Data {
			seenRoles[role.ID] = true
		}
		if !seenRoles["role-default"] || !seenRoles["role-workspace"] {
			t.Fatalf("GET /api/roles missing seeded roles: %+v", rolesPayload.Data)
		}

		// 2. Existing WebSocket GET /ws/events streams real session change events identically.
		headers := http.Header{"Authorization": []string{"Bearer " + stack.gatewayKey}}
		eventsConn, wsResp, err := websocket.DefaultDialer.DialContext(ctx, stack.eventsWSURL(), headers)
		if wsResp != nil && wsResp.Body != nil {
			_ = wsResp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial /ws/events error = %v", err)
		}
		defer func() { _ = eventsConn.Close() }()

		// Give the server handler a brief moment to register its subscription on /ws/events.
		time.Sleep(50 * time.Millisecond)

		createReq, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			stack.gateway.Endpoint()+"/api/roles/role-default/sessions/create",
			strings.NewReader(`{"title":"events-regression-probe"}`),
		)
		if err != nil {
			t.Fatalf("NewRequest(create session) error = %v", err)
		}
		createReq.Header.Set("Authorization", "Bearer "+stack.gatewayKey)
		createReq.Header.Set("Content-Type", "application/json")
		createResp, err := httpClient.Do(createReq)
		if err != nil {
			t.Fatalf("POST create session error = %v", err)
		}
		defer func() { _ = createResp.Body.Close() }()
		if createResp.StatusCode != http.StatusCreated && createResp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(createResp.Body)
			t.Fatalf("POST create session status = %d body = %s", createResp.StatusCode, string(body))
		}
		var createdSession struct {
			Data types.Session `json:"data"`
		}
		if err := json.NewDecoder(createResp.Body).Decode(&createdSession); err != nil {
			t.Fatalf("decode created session error = %v", err)
		}

		if err := eventsConn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("SetReadDeadline() error = %v", err)
		}
		for {
			_, rawFrame, err := eventsConn.ReadMessage()
			if err != nil {
				t.Fatalf("reading /ws/events frame error = %v", err)
			}
			var event types.SessionChangeEvent
			if err := json.Unmarshal(rawFrame, &event); err != nil {
				continue
			}
			if event.Location.SessionID == createdSession.Data.ID {
				if event.ChangeType != types.SessionChangeSessionPersisted {
					t.Fatalf("/ws/events changeType = %q, want %q", event.ChangeType, types.SessionChangeSessionPersisted)
				}
				break
			}
		}
	})
}

type acpE2EStack struct {
	dataDir     string
	wsDir       string
	workspaceID string
	gatewayKey  string

	storage  datastorage.System
	roles    roleprompt.System
	provider modelprovider.System
	runtime  agentruntime.System
	access   accesssystem.System
	acp      acpsystem.System
	gateway  gateway.System
	llm      *acpMockOpenAIServer
}

func (s *acpE2EStack) acpWSURL() string {
	return "ws://" + strings.TrimPrefix(s.gateway.Endpoint(), "http://") + "/ws/acp"
}

func (s *acpE2EStack) eventsWSURL() string {
	return "ws://" + strings.TrimPrefix(s.gateway.Endpoint(), "http://") + "/ws/events"
}

func newACPE2EStack(t *testing.T) *acpE2EStack {
	t.Helper()

	ctx := context.Background()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	toolBodiesRoot := filepath.Join(root, "programs", "ai-tools")
	wsDir := filepath.Join(root, "project-workspace")
	for _, dir := range []string{dataDir, toolBodiesRoot, wsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s) error = %v", dir, err)
		}
	}

	// Hold the real single-instance data.lock for the lifetime of this Box stack.
	dataLock, err := localrun.AcquireDataLock(dataDir)
	if err != nil {
		t.Fatalf("AcquireDataLock() error = %v", err)
	}
	t.Cleanup(func() { _ = dataLock.Release() })

	boxRelease, err := boxrelease.Load()
	if err != nil {
		t.Fatalf("boxrelease.Load() error = %v", err)
	}

	now := time.Now().UTC()
	if err := datastorage.WriteStorageVersion(ctx, dataDir, datastorage.StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	storage, err := datastorage.NewSystem(datastorage.Config{RootDir: dataDir, ToolBodiesRoot: toolBodiesRoot})
	if err != nil {
		t.Fatalf("datastorage.NewSystem() error = %v", err)
	}
	if err := storage.Initialize(ctx); err != nil {
		t.Fatalf("storage.Initialize() error = %v", err)
	}

	llm := newACPMockOpenAIServer(t)

	network, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: time.Millisecond * time.Duration(types.ModelRequestCompletionTimeoutMaxMs)})
	if err != nil {
		t.Fatalf("networkrequest.NewSystem() error = %v", err)
	}
	records, err := requestrecord.NewSystem(network, storage)
	if err != nil {
		t.Fatalf("requestrecord.NewSystem() error = %v", err)
	}
	provider, err := modelprovider.NewSystem(modelprovider.Config{}, records, storage)
	if err != nil {
		t.Fatalf("modelprovider.NewSystem() error = %v", err)
	}
	relay, err := apirelay.NewSystem(provider)
	if err != nil {
		t.Fatalf("apirelay.NewSystem() error = %v", err)
	}
	roles, err := roleprompt.NewSystem(roleprompt.Config{}, storage, provider)
	if err != nil {
		t.Fatalf("roleprompt.NewSystem() error = %v", err)
	}
	perm, err := permission.NewSystem(permission.Config{}, roles)
	if err != nil {
		t.Fatalf("permission.NewSystem() error = %v", err)
	}
	officialDoer := boxOfficialHTTPDoer{network: network}
	officialChecker, err := releasecheck.New(releasecheck.Config{Client: officialDoer})
	if err != nil {
		t.Fatalf("releasecheck.New() error = %v", err)
	}
	install, err := loadInstallContext(ctx, storage, officialChecker, officialDoer)
	if err != nil {
		t.Fatalf("loadInstallContext() error = %v", err)
	}
	tools, err := toolcalling.NewSystem(toolcalling.Config{
		BoxVersion:  boxRelease.Version,
		ProgramRoot: toolBodiesRoot,
		DataRoot:    dataDir,
		Candidates:  install.toolCandidates,
		HTTPClient:  install.fetch,
	}, perm, storage)
	if err != nil {
		t.Fatalf("toolcalling.NewSystem() error = %v", err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tools.Shutdown(shutdownCtx)
	})

	placeholders, err := placeholdersystem.NewSystem(placeholdersystem.Config{RootDir: dataDir})
	if err != nil {
		t.Fatalf("placeholdersystem.NewSystem() error = %v", err)
	}
	rt, err := agentruntime.NewSystem(agentruntime.Config{}, storage, roles, provider, tools, placeholders)
	if err != nil {
		t.Fatalf("agentruntime.NewSystem() error = %v", err)
	}
	if err := tools.SetMessageSystem(rt); err != nil {
		t.Fatalf("tools.SetMessageSystem() error = %v", err)
	}
	if err := tools.SetConfirmationBridge(rt); err != nil {
		t.Fatalf("tools.SetConfirmationBridge() error = %v", err)
	}

	access, err := accesssystem.NewSystemWithProtector(dataDir, relayE2EMemoryProtector{})
	if err != nil {
		t.Fatalf("accesssystem.NewSystemWithProtector() error = %v", err)
	}
	acpSys, err := acpsystem.NewSystem(acpsystem.Config{
		AgentName:    "eucli-box",
		AgentTitle:   "Eucli Box",
		AgentVersion: boxRelease.Version,
	}, rt, storage, roles, storage, provider)
	if err != nil {
		t.Fatalf("acpsystem.NewSystem() error = %v", err)
	}

	stubs := parallelLimitE2EStubs{}
	gw, err := gateway.NewSystem(gateway.Config{
		Addr:           "127.0.0.1:0",
		Key:            acpE2EGatewayKey,
		BoxVersion:     boxRelease.Version,
		Access:         access,
		Relay:          relay,
		ACP:            acpSys,
		SessionChanges: storage,
	}, rt, roles, storage, provider, tools, storage, storage, storage, placeholders, stubs, stubs, stubs, records, storage, storage, storage)
	if err != nil {
		t.Fatalf("gateway.NewSystem() error = %v", err)
	}
	access.SetHandler(gw.LongTermHandler())
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("gateway.Start() error = %v", err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		access.Shutdown(shutdownCtx)
		_ = gw.Shutdown(shutdownCtx)
	})

	stack := &acpE2EStack{
		dataDir:     dataDir,
		wsDir:       wsDir,
		workspaceID: "ws-acp-project",
		gatewayKey:  acpE2EGatewayKey,
		storage:     storage,
		roles:       roles,
		provider:    provider,
		runtime:     rt,
		access:      access,
		acp:         acpSys,
		gateway:     gw,
		llm:         llm,
	}
	stack.seedFixtures(t)
	return stack
}

func (s *acpE2EStack) seedFixtures(t *testing.T) {
	t.Helper()
	ctx := context.Background()

	if err := s.provider.SaveProvider(ctx, types.Provider{
		ID:             "p-acp-openai",
		Name:           "ACP OpenAI Provider",
		ConnectionMode: types.ProviderConnectionModeAPI,
		Protocol:       types.ProviderProtocolOpenAI,
		BaseURL:        s.llm.server.URL,
		APIKeys: []types.ProviderAPIKey{{
			ID:      "acp-openai-key",
			Name:    "Primary",
			Key:     acpE2EUpstreamKey,
			Enabled: true,
			Weight:  1,
		}},
		RegisteredModels: []types.ProviderRegisteredModel{{
			ID:                     "gpt-acp-1",
			SourceModelID:          "gpt-acp-1",
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
		}},
	}); err != nil {
		t.Fatalf("SaveProvider() error = %v", err)
	}

	if _, err := s.provider.SaveModelGroups(ctx, []types.ModelGroup{{
		ID:   "grp-acp",
		Name: "ACP Group",
		Models: []types.ModelGroupModel{{
			ID:                     "auto-acp",
			Strategy:               types.RotationStrategySequential,
			SupportsReasoning:      true,
			DefaultReasoningEffort: types.ReasoningEffortMedium,
			Members: []types.ModelGroupMember{{
				ProviderID: "p-acp-openai",
				ModelID:    "gpt-acp-1",
				Weight:     1,
			}},
		}},
	}}); err != nil {
		t.Fatalf("SaveModelGroups() error = %v", err)
	}

	seededRoles := []types.Role{
		{
			ID:          "role-default",
			Name:        "Default Role",
			Description: "General purpose fallback role",
			Prompts:     []types.PromptMessage{{ID: "sys-default", Role: "system", Content: "You are the default role."}},
			ModelConfig: types.ModelConfig{
				DefaultCandidateID: "cand-default",
				Candidates: []types.RoleModelCandidate{{
					ID:         "cand-default",
					Coordinate: types.ModelCoordinate{ProviderID: "p-acp-openai", ModelID: "gpt-acp-1"},
				}},
			},
		},
		{
			ID:          "role-workspace",
			Name:        "Workspace Role",
			Description: "Specialist role registered on the ACP project workspace",
			Prompts:     []types.PromptMessage{{ID: "sys-workspace", Role: "system", Content: "You are the workspace role."}},
			ModelConfig: types.ModelConfig{
				DefaultCandidateID: "cand-workspace",
				Candidates: []types.RoleModelCandidate{{
					ID:         "cand-workspace",
					Coordinate: types.ModelCoordinate{ProviderID: "p-acp-openai", ModelID: "gpt-acp-1"},
				}},
			},
		},
	}
	for _, role := range seededRoles {
		if err := s.roles.SaveRole(ctx, role); err != nil {
			t.Fatalf("SaveRole(%s) error = %v", role.ID, err)
		}
	}

	if err := s.storage.SaveWorkspace(ctx, types.Workspace{
		ID:                s.workspaceID,
		Name:              "ACP Project Workspace",
		Description:       "Temporary workspace for ACP full-stack E2E tests",
		Directories:       []types.WorkspaceDirectory{{Path: s.wsDir, Alias: "project"}},
		RegisteredRoleIDs: []string{"role-workspace"},
	}); err != nil {
		t.Fatalf("SaveWorkspace() error = %v", err)
	}
}

// acpMockOpenAIServer serves real OpenAI-compatible SSE responses for ACP E2E tests,
// supporting concurrent normal streaming and a controllable blocking mode for cancellation.
type acpMockOpenAIServer struct {
	server *httptest.Server

	mu           sync.Mutex
	blocking     bool
	blockStarted chan struct{}
	blockRelease chan struct{}
	startedOnce  *sync.Once
}

func newACPMockOpenAIServer(t *testing.T) *acpMockOpenAIServer {
	t.Helper()
	m := &acpMockOpenAIServer{}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(func() {
		m.DisableBlocking()
		m.server.Close()
	})
	return m
}

func (m *acpMockOpenAIServer) EnableBlocking() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blockRelease != nil {
		close(m.blockRelease)
	}
	m.blocking = true
	m.blockStarted = make(chan struct{})
	m.blockRelease = make(chan struct{})
	m.startedOnce = &sync.Once{}
	return m.blockStarted
}

func (m *acpMockOpenAIServer) DisableBlocking() {
	m.mu.Lock()
	release := m.blockRelease
	m.blocking = false
	m.blockRelease = nil
	m.mu.Unlock()
	if release != nil {
		close(release)
	}
}

func (m *acpMockOpenAIServer) handle(w http.ResponseWriter, r *http.Request) {
	rawBody, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	lastUser := extractLastOpenAIUserText(rawBody)

	m.mu.Lock()
	blocking := m.blocking
	startedCh := m.blockStarted
	releaseCh := m.blockRelease
	startedOnce := m.startedOnce
	m.mu.Unlock()

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	if blocking {
		writeACPSSEJSON(w, flusher, map[string]any{
			"id": "acp-block-1",
			"choices": []map[string]any{{
				"delta": map[string]any{"reasoning_content": "holding stream open..."},
			}},
		})
		if startedOnce != nil && startedCh != nil {
			startedOnce.Do(func() { close(startedCh) })
		}
		select {
		case <-r.Context().Done():
		case <-releaseCh:
		}
		return
	}

	writeACPSSEJSON(w, flusher, map[string]any{
		"id": "acp-sse-1",
		"choices": []map[string]any{{
			"delta": map[string]any{"reasoning_content": "Thinking: "},
		}},
	})
	time.Sleep(15 * time.Millisecond)
	writeACPSSEJSON(w, flusher, map[string]any{
		"id": "acp-sse-1",
		"choices": []map[string]any{{
			"delta": map[string]any{"reasoning_content": "analyzing request"},
		}},
	})
	time.Sleep(15 * time.Millisecond)
	writeACPSSEJSON(w, flusher, map[string]any{
		"id": "acp-sse-1",
		"choices": []map[string]any{{
			"delta": map[string]any{"content": "Answer for "},
		}},
	})
	time.Sleep(15 * time.Millisecond)
	writeACPSSEJSON(w, flusher, map[string]any{
		"id": "acp-sse-1",
		"choices": []map[string]any{{
			"delta": map[string]any{"content": lastUser},
		}},
	})
	writeACPSSEJSON(w, flusher, map[string]any{
		"id":      "acp-sse-1",
		"choices": []map[string]any{},
		"usage": map[string]any{
			"prompt_tokens":     100,
			"completion_tokens": 30,
			"total_tokens":      130,
		},
	})
	writeSSE(w, flusher, "[DONE]")
}

func writeACPSSEJSON(w http.ResponseWriter, flusher http.Flusher, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if flusher != nil {
		writeSSE(w, flusher, string(raw))
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", string(raw))
}

func extractLastOpenAIUserText(rawBody []byte) string {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rawBody, &req); err != nil {
		return "unknown"
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(req.Messages[i].Content, &text); err == nil {
			return text
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(req.Messages[i].Content, &parts); err == nil {
			var sb strings.Builder
			for _, part := range parts {
				if part.Type == "text" {
					sb.WriteString(part.Text)
				}
			}
			if sb.Len() > 0 {
				return sb.String()
			}
		}
	}
	return "unknown"
}

// acpTestFrameConn abstracts WebSocket and NDJSON pipe framing for the test JSON-RPC client.
type acpTestFrameConn interface {
	ReadFrame() ([]byte, error)
	WriteFrame(payload []byte) error
	Close() error
}

type acpWSFrameConn struct {
	conn *websocket.Conn
}

func (c *acpWSFrameConn) ReadFrame() ([]byte, error) {
	_, raw, err := c.conn.ReadMessage()
	return raw, err
}

func (c *acpWSFrameConn) WriteFrame(payload []byte) error {
	return c.conn.WriteMessage(websocket.TextMessage, payload)
}

func (c *acpWSFrameConn) Close() error {
	return c.conn.Close()
}

type acpNDJSONPipeConn struct {
	scanner  *bufio.Scanner
	writer   io.WriteCloser
	reader   io.ReadCloser
	cancel   context.CancelFunc
	done     <-chan struct{}
	relayErr func() error
}

func (c *acpNDJSONPipeConn) ReadFrame() ([]byte, error) {
	if c.scanner.Scan() {
		return append([]byte(nil), c.scanner.Bytes()...), nil
	}
	if err := c.scanner.Err(); err != nil {
		return nil, err
	}
	select {
	case <-c.done:
		if err := c.relayErr(); err != nil {
			return nil, err
		}
	default:
	}
	return nil, io.EOF
}

func (c *acpNDJSONPipeConn) WriteFrame(payload []byte) error {
	line := append(append([]byte(nil), payload...), '\n')
	_, err := c.writer.Write(line)
	return err
}

func (c *acpNDJSONPipeConn) Close() error {
	c.cancel()
	_ = c.writer.Close()
	_ = c.reader.Close()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

type acpRPCResult struct {
	result json.RawMessage
	err    error
}

type acpTestRPCClient struct {
	conn    acpTestFrameConn
	writeMu sync.Mutex

	nextID atomic.Int64

	mu            sync.Mutex
	pending       map[string]chan acpRPCResult
	notifications []acpsystem.SessionNotification
	readErr       error
	closed        bool
	readerDone    chan struct{}
}

func newACPTestRPCClient(conn acpTestFrameConn) *acpTestRPCClient {
	c := &acpTestRPCClient{
		conn:       conn,
		pending:    make(map[string]chan acpRPCResult),
		readerDone: make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func dialACPWebSocketClient(t *testing.T, wsURL string, bearerKey string) *acpTestRPCClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	headers := http.Header{}
	if strings.TrimSpace(bearerKey) != "" {
		headers.Set("Authorization", "Bearer "+bearerKey)
	}
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, headers)
	if resp != nil && resp.Body != nil {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("dial %s failed: err=%v status=%d body=%s", wsURL, err, resp.StatusCode, strings.TrimSpace(string(body)))
		}
	} else if err != nil {
		t.Fatalf("dial %s failed: %v", wsURL, err)
	}
	return newACPTestRPCClient(&acpWSFrameConn{conn: conn})
}

func startACPStdioRelayClient(t *testing.T, wsURL string, bearerKey string) *acpTestRPCClient {
	t.Helper()
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	relayCtx, cancel := context.WithCancel(context.Background())

	var relayErrMu sync.Mutex
	var relayErr error
	done := make(chan struct{})
	go func() {
		defer func() {
			close(done)
			_ = stdoutWriter.Close()
			_ = stdinReader.Close()
		}()
		err := acpsystem.RelayStdioToWebSocket(relayCtx, stdinReader, stdoutWriter, wsURL, bearerKey)
		relayErrMu.Lock()
		relayErr = err
		relayErrMu.Unlock()
	}()

	scanner := bufio.NewScanner(stdoutReader)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	return newACPTestRPCClient(&acpNDJSONPipeConn{
		scanner: scanner,
		writer:  stdinWriter,
		reader:  stdoutReader,
		cancel:  cancel,
		done:    done,
		relayErr: func() error {
			relayErrMu.Lock()
			defer relayErrMu.Unlock()
			return relayErr
		},
	})
}

func (c *acpTestRPCClient) readLoop() {
	defer close(c.readerDone)
	for {
		raw, err := c.conn.ReadFrame()
		if err != nil {
			c.failAllPending(err)
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		var msg acpsystem.RPCMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			c.failAllPending(fmt.Errorf("decode JSON-RPC frame %q: %w", string(trimmed), err))
			return
		}
		if msg.Method != "" && len(bytes.TrimSpace(msg.ID)) == 0 {
			if msg.Method == acpsystem.MethodSessionUpdate {
				var note acpsystem.SessionNotification
				if err := json.Unmarshal(msg.Params, &note); err == nil {
					c.mu.Lock()
					c.notifications = append(c.notifications, note)
					c.mu.Unlock()
				}
			}
			continue
		}
		if len(bytes.TrimSpace(msg.ID)) > 0 {
			key := normalizeRPCID(msg.ID)
			c.mu.Lock()
			ch := c.pending[key]
			delete(c.pending, key)
			c.mu.Unlock()
			if ch != nil {
				if msg.Error != nil {
					ch <- acpRPCResult{err: msg.Error}
				} else {
					ch <- acpRPCResult{result: msg.Result}
				}
			}
		}
	}
}

func (c *acpTestRPCClient) failAllPending(err error) {
	c.mu.Lock()
	c.readErr = err
	pending := c.pending
	c.pending = make(map[string]chan acpRPCResult)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- acpRPCResult{err: err}
	}
}

func (c *acpTestRPCClient) StartCall(method string, params any) (<-chan acpRPCResult, error) {
	idNum := c.nextID.Add(1)
	rawID := json.RawMessage(fmt.Sprintf("%d", idNum))
	key := normalizeRPCID(rawID)

	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(acpsystem.RPCMessage{
		JSONRPC: "2.0",
		ID:      rawID,
		Method:  method,
		Params:  rawParams,
	})
	if err != nil {
		return nil, err
	}

	ch := make(chan acpRPCResult, 1)
	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return nil, err
	}
	c.pending[key] = ch
	c.mu.Unlock()

	c.writeMu.Lock()
	writeErr := c.conn.WriteFrame(payload)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.mu.Lock()
		delete(c.pending, key)
		readErr := c.readErr
		c.mu.Unlock()
		if readErr != nil {
			return nil, readErr
		}
		return nil, writeErr
	}
	return ch, nil
}

func (c *acpTestRPCClient) Call(ctx context.Context, method string, params any, out any) error {
	ch, err := c.StartCall(method, params)
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.result) > 0 {
			return json.Unmarshal(res.result, out)
		}
		return nil
	}
}

func (c *acpTestRPCClient) Notify(method string, params any) error {
	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(acpsystem.RPCMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.WriteFrame(payload)
}

func (c *acpTestRPCClient) ClearNotifications() {
	c.mu.Lock()
	c.notifications = nil
	c.mu.Unlock()
}

func (c *acpTestRPCClient) Notifications() []acpsystem.SessionNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]acpsystem.SessionNotification, len(c.notifications))
	copy(out, c.notifications)
	return out
}

func (c *acpTestRPCClient) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()

	_ = c.conn.Close()
	select {
	case <-c.readerDone:
	case <-time.After(2 * time.Second):
	}
}

func normalizeRPCID(raw json.RawMessage) string {
	return string(bytes.TrimSpace(raw))
}

func writeACPTestServiceProfile(t *testing.T, dataDir string, port int, key string) {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", dataDir, err)
	}
	payload, err := json.MarshalIndent(map[string]any{
		"port": port,
		"key":  key,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal service-profile.json: %v", err)
	}
	profilePath := datapaths.ServiceProfileFile(dataDir)
	if err := os.WriteFile(profilePath, append(payload, '\n'), 0o600); err != nil {
		t.Fatalf("write %s: %v", profilePath, err)
	}
}

func mustACPDataLockPath(t *testing.T, dataDir string) string {
	t.Helper()
	path, err := localrun.DataLockPath(dataDir)
	if err != nil {
		t.Fatalf("DataLockPath(%s) error = %v", dataDir, err)
	}
	return path
}

func assertACPConfigOptionExists(t *testing.T, options []acpsystem.SessionConfigOption, id string) {
	t.Helper()
	for _, opt := range options {
		if opt.ID == id {
			return
		}
	}
	t.Fatalf("expected configOption %q in %+v", id, options)
}

func assertACPConfigOptionValue(t *testing.T, options []acpsystem.SessionConfigOption, id string, want string) {
	t.Helper()
	for _, opt := range options {
		if opt.ID == id {
			if fmt.Sprint(opt.CurrentValue) != want {
				t.Fatalf("configOption %q currentValue = %v, want %q", id, opt.CurrentValue, want)
			}
			return
		}
	}
	t.Fatalf("expected configOption %q=%q in %+v", id, want, options)
}

func collectACPSessionChunkTexts(notes []acpsystem.SessionNotification, sessionID string) (thought string, message string, user string) {
	var thoughtBuf, msgBuf, userBuf strings.Builder
	for _, note := range notes {
		if note.SessionID != sessionID || note.Update == nil {
			continue
		}
		kind, _ := note.Update["sessionUpdate"].(string)
		text := extractACPUpdateContentText(note.Update)
		switch kind {
		case "agent_thought_chunk":
			thoughtBuf.WriteString(text)
		case "agent_message_chunk":
			msgBuf.WriteString(text)
		case "user_message_chunk":
			userBuf.WriteString(text)
		}
	}
	return thoughtBuf.String(), msgBuf.String(), userBuf.String()
}

func extractACPUpdateContentText(update map[string]any) string {
	content, ok := update["content"].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := content["text"].(string)
	return text
}

func containsACPSessionID(sessions []acpsystem.SessionInfo, sessionID string) bool {
	for _, s := range sessions {
		if s.SessionID == sessionID {
			return true
		}
	}
	return false
}

func findACPSessionTitle(sessions []acpsystem.SessionInfo, sessionID string) (string, bool) {
	for _, s := range sessions {
		if s.SessionID == sessionID {
			return s.Title, true
		}
	}
	return "", false
}

// TestACPRelayRealBinarySubprocess 编译真实的 eucli-box 可执行文件，
// 在单实例主服务持有 data.lock 并写入 service-profile.json 的情况下，
// 以真实子进程方式启动 `eucli-box -acp -data-dir <dataDir>`，验证纯 NDJSON stdio 全链路且零撞锁。
func TestACPRelayRealBinarySubprocess(t *testing.T) {
	stack := newACPE2EStack(t)

	// 从主服务监听地址解析实际端口，并写入 service-profile.json，模拟真实单实例主服务。
	endpoint := stack.gateway.Endpoint()
	idx := strings.LastIndex(endpoint, ":")
	if idx < 0 {
		t.Fatalf("unexpected gateway endpoint: %q", endpoint)
	}
	port, err := strconv.Atoi(endpoint[idx+1:])
	if err != nil {
		t.Fatalf("parse gateway port from %q: %v", endpoint, err)
	}
	writeACPTestServiceProfile(t, stack.dataDir, port, stack.gatewayKey)

	binName := "eucli-box"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build eucli-box binary failed: %v\n%s", err, string(out))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "-acp", "-data-dir", stack.dataDir)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe() error = %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe() error = %v", err)
	}
	stderrBuf := &acpLockedBuffer{}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("start eucli-box -acp subprocess: %v", err)
	}

	done := make(chan struct{})
	var waitErrMu sync.Mutex
	var waitErr error
	go func() {
		defer close(done)
		err := cmd.Wait()
		waitErrMu.Lock()
		waitErr = err
		waitErrMu.Unlock()
	}()

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	client := newACPTestRPCClient(&acpNDJSONPipeConn{
		scanner: scanner,
		writer:  stdinPipe,
		reader:  stdoutPipe,
		cancel:  cancel,
		done:    done,
		relayErr: func() error {
			waitErrMu.Lock()
			defer waitErrMu.Unlock()
			return waitErr
		},
	})
	defer client.Close()

	var initResp acpsystem.InitializeResponse
	if err := client.Call(ctx, acpsystem.MethodInitialize, acpsystem.InitializeRequest{
		ProtocolVersion: acpsystem.ProtocolVersionV1,
		ClientInfo:      &acpsystem.Implementation{Name: "subprocess-acp-client", Version: "1.0.0"},
	}, &initResp); err != nil {
		t.Fatalf("subprocess initialize error = %v (stderr=%s)", err, stderrBuf.String())
	}
	if initResp.ProtocolVersion != acpsystem.ProtocolVersionV1 {
		t.Fatalf("subprocess protocolVersion = %d, want %d", initResp.ProtocolVersion, acpsystem.ProtocolVersionV1)
	}

	var newResp acpsystem.NewSessionResponse
	if err := client.Call(ctx, acpsystem.MethodSessionNew, acpsystem.NewSessionRequest{
		CWD:        stack.wsDir,
		MCPServers: []json.RawMessage{},
	}, &newResp); err != nil {
		t.Fatalf("subprocess session/new error = %v (stderr=%s)", err, stderrBuf.String())
	}

	client.ClearNotifications()
	var promptResp acpsystem.PromptResponse
	if err := client.Call(ctx, acpsystem.MethodSessionPrompt, acpsystem.PromptRequest{
		SessionID: newResp.SessionID,
		Prompt:    []acpsystem.ContentBlock{{Type: "text", Text: "subprocess-stdio-check"}},
	}, &promptResp); err != nil {
		t.Fatalf("subprocess session/prompt error = %v (stderr=%s)", err, stderrBuf.String())
	}
	if promptResp.StopReason != acpsystem.StopReasonEndTurn {
		t.Fatalf("subprocess stopReason = %q, want %q", promptResp.StopReason, acpsystem.StopReasonEndTurn)
	}
	_, msgText, _ := collectACPSessionChunkTexts(client.Notifications(), newResp.SessionID)
	if !strings.Contains(msgText, "Answer for subprocess-stdio-check") {
		t.Fatalf("subprocess message = %q, want Answer for subprocess-stdio-check", msgText)
	}

	// 关闭 stdin，验证子进程干净退出（退出码 0）。
	if err := stdinPipe.Close(); err != nil {
		t.Fatalf("close subprocess stdin: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("eucli-box -acp subprocess did not exit after stdin EOF (stderr=%s)", stderrBuf.String())
	}
	waitErrMu.Lock()
	exitErr := waitErr
	waitErrMu.Unlock()
	if exitErr != nil {
		t.Fatalf("eucli-box -acp subprocess exited with error: %v (stderr=%s)", exitErr, stderrBuf.String())
	}
}

type acpLockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *acpLockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *acpLockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
