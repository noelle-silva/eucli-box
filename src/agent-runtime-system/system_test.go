package agentruntime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	apperrors "eucli-box/pkg/errors"
	"eucli-box/pkg/types"
	placeholdersystem "eucli-box/src/placeholder-system"
)

func TestStartRunCompletesWithoutTool(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 2 || session.Messages[0].Type != "user" || session.Messages[1].Type != "assistant" {
		t.Fatalf("messages = %#v", session.Messages)
	}
	if session.Metadata[types.SessionMetadataStreamEnabled] != "false" {
		t.Fatalf("new session stream preference = %#v", session.Metadata)
	}
	if session.Messages[1].ParentMessageID != session.Messages[0].ID {
		t.Fatalf("assistant parent = %q user=%q", session.Messages[1].ParentMessageID, session.Messages[0].ID)
	}
}

func TestStartRunPersistsContextFactsOnInputAndReplyMessages(t *testing.T) {
	fakes := newRuntimeFakes()
	rate := 0.75
	inputTokens := 12000
	totalTokens := 12500
	requestModel := types.RequestModel{ProviderID: "openai-main", ProviderName: "主供应商", ModelID: "gpt-4.1"}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done", CacheRate: &rate, ContextTokens: &inputTokens, ContextTotalTokens: &totalTokens, RequestModel: &requestModel}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	user := userMessageInSession(session)
	if user.ContextTokens == nil || *user.ContextTokens != 12000 {
		t.Fatalf("user message context tokens = %#v", user.ContextTokens)
	}
	reply := lastAssistantMessage(session)
	if reply.CacheRate == nil || *reply.CacheRate != 0.75 {
		t.Fatalf("message cache rate = %#v", reply.CacheRate)
	}
	if reply.ContextTokens == nil || *reply.ContextTokens != 12500 {
		t.Fatalf("reply context tokens = %#v", reply.ContextTokens)
	}
	if reply.RequestModel == nil || reply.RequestModel.ProviderID != "openai-main" || reply.RequestModel.ModelID != "gpt-4.1" {
		t.Fatalf("reply request model = %#v", reply.RequestModel)
	}
}

func TestStartRunLeavesMessageFactsEmptyWithoutUpstreamTruth(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	user := userMessageInSession(session)
	if user.ContextTokens != nil {
		t.Fatalf("user message context tokens should stay empty without truth: %#v", user.ContextTokens)
	}
	reply := lastAssistantMessage(session)
	if reply.CacheRate != nil || reply.ContextTokens != nil {
		t.Fatalf("reply facts should stay empty without truth: cacheRate=%#v contextTokens=%#v", reply.CacheRate, reply.ContextTokens)
	}
}

func TestStartRunSettlesReplyContextFromLatestModelCall(t *testing.T) {
	fakes := newRuntimeFakes()
	firstRate := 0.2
	firstInputTokens := 1000
	firstTotalTokens := 1100
	secondRate := 0.9
	secondInputTokens := 2000
	secondTotalTokens := 2200
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", CacheRate: &firstRate, ContextTokens: &firstInputTokens, ContextTotalTokens: &firstTotalTokens, ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final", CacheRate: &secondRate, ContextTokens: &secondInputTokens, ContextTotalTokens: &secondTotalTokens},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	// 用户消息记「发出去那一刻」的规模，工具回合不再改写它。
	user := userMessageInSession(session)
	if user.ContextTokens == nil || *user.ContextTokens != 1000 {
		t.Fatalf("user message context tokens = %#v", user.ContextTokens)
	}
	reply := lastAssistantMessage(session)
	if reply.CacheRate == nil || *reply.CacheRate != 0.9 {
		t.Fatalf("reply cache rate = %#v", reply.CacheRate)
	}
	if reply.ContextTokens == nil || *reply.ContextTokens != 2200 {
		t.Fatalf("reply context tokens = %#v", reply.ContextTokens)
	}
}

func TestStartRunContinuesWhenSingleToolLoadFails(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.tool.toolSummaries = []types.ToolSummary{
		{ID: "file-reader", Name: "file-reader", Description: "Read files", Type: "local"},
		{ID: "broken-tool", Name: "broken-tool", Description: "Broken tool", Type: "local"},
	}
	fakes.roles.policy = types.ToolPolicy{
		Tools:       []string{"file-reader", "broken-tool"},
		NativeTools: []string{"file-reader", "broken-tool"},
		RunModes:    map[string]types.ToolRunMode{"file-reader": types.ToolRunAsk, "broken-tool": types.ToolRunAsk},
	}
	fakes.tool.loadToolErrors = map[string]error{"broken-tool": errors.New("tool body missing")}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	tools := fakes.provider.lastRequest().Tools
	if len(tools) != 1 || tools[0].ID != "file-reader" {
		t.Fatalf("model tools = %#v, want only file-reader", tools)
	}
}

func TestStartRunReusesToolMarkedUnavailableByRegistry(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.tool.toolSummaries = []types.ToolSummary{
		{ID: "file-reader", Name: "file-reader", Description: "Read files", Type: "local"},
		{ID: "retired-tool", Name: "retired-tool", Description: "Retired tool", Type: "local", Status: types.ToolAvailabilityUnavailable, StatusMessage: "工具本体资料不可读取"},
	}
	fakes.roles.policy = types.ToolPolicy{
		Tools:       []string{"file-reader", "retired-tool"},
		NativeTools: []string{"file-reader", "retired-tool"},
		RunModes:    map[string]types.ToolRunMode{"file-reader": types.ToolRunAsk, "retired-tool": types.ToolRunAsk},
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	tools := fakes.provider.lastRequest().Tools
	if len(tools) != 1 || tools[0].ID != "file-reader" {
		t.Fatalf("model tools = %#v, want only file-reader", tools)
	}
	for _, id := range fakes.tool.loadedToolIDSnapshot() {
		if id == "retired-tool" {
			t.Fatalf("retired-tool must not be reloaded, loaded = %#v", fakes.tool.loadedToolIDSnapshot())
		}
	}
}

func TestStartRunUsesFirstUserMessageAsSessionTitle(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	message := "请帮我分析这个会话标题是否会和正文重复保存"
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: message})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	session := fakes.storage.lastSession()
	if session.Title != message {
		t.Fatalf("session title = %q, want %q", session.Title, message)
	}
	if len(session.Messages) == 0 || session.Messages[0].Content != message {
		t.Fatalf("messages = %#v", session.Messages)
	}
}

func TestStartRunTruncatesLongFirstMessageTitle(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	message := strings.Repeat("很长的标题", 30)
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: message})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	session := fakes.storage.lastSession()
	want := string([]rune(message)[:80])
	if session.Title != want {
		t.Fatalf("session title = %q, want %q", session.Title, want)
	}
}

func TestStartRunSavesAttachmentsAndPassesThemToModel(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	imageDataURL := "data:image/png;base64,iVBORw0KGgo="
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Attachments: []types.RunAttachment{{Kind: "image", Name: "shot.png", DataURL: imageDataURL}}})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 2 || len(session.Messages[0].Attachments) != 1 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	if session.Title != types.DefaultSessionTitle {
		t.Fatalf("session title = %q, want %q", session.Title, types.DefaultSessionTitle)
	}
	request := fakes.provider.lastRequest()
	if len(request.Messages) != 1 || len(request.Messages[0].Images) != 1 || request.Messages[0].Images[0].DataURL != imageDataURL {
		t.Fatalf("model request messages = %#v", request.Messages)
	}
	if request.Messages[0].Content != "" {
		t.Fatalf("prompt content = %q, want empty", request.Messages[0].Content)
	}
}

func TestStartRunAppliesHookPromptPresetOnlyToModelRequest(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", Metadata: map[string]string{types.SessionMetadataHookPromptPresetID: "preset-1"}, Messages: []types.Message{}, CreatedAt: now, UpdatedAt: now, LastActive: now}
	fakes.storage.hookLibrary = types.HookPromptLibrary{Presets: []types.HookPromptPreset{{ID: "preset-1", Name: "Preset", Messages: []types.HookPromptMessage{
		{ID: "h-session", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "session top", Order: 0},
		{ID: "h-before-user", Role: types.HookPromptRoleUser, Position: types.HookPromptPositionBeforeUser, Content: "before user", Order: 0},
		{ID: "h-after-user", Role: types.HookPromptRoleAssistant, Position: types.HookPromptPositionAfterUser, Content: "after user", Order: 0},
		{ID: "h-before-latest", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionBeforeLatest, Content: "before latest", Order: 0},
		{ID: "h-after-latest", Role: types.HookPromptRoleUser, Position: types.HookPromptPositionAfterLatest, Content: "after latest", Order: 0},
		{ID: "h-inside-top", Role: types.HookPromptRoleUser, Position: types.HookPromptPositionInsideUserTop, Content: "inside top", Order: 0},
		{ID: "h-inside-bottom", Role: types.HookPromptRoleUser, Position: types.HookPromptPositionInsideUserBottom, Content: "inside bottom", Order: 0},
	}}}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	contents := promptMessageContents(request.Messages)
	want := []string{"session top", "before user", "before latest", "inside top\n\nhello\n\ninside bottom", "after user", "after latest"}
	if strings.Join(contents, "|") != strings.Join(want, "|") {
		t.Fatalf("model message contents = %#v, want %#v", contents, want)
	}
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 2 || session.Messages[0].Content != "hello" || session.Messages[1].Content != "done" {
		t.Fatalf("stored messages = %#v", session.Messages)
	}
	for _, message := range session.Messages {
		if strings.Contains(message.Content, "inside top") || strings.Contains(message.Content, "session top") {
			t.Fatalf("hook prompt leaked into session messages: %#v", session.Messages)
		}
	}
}

func TestStartRunAppliesPlaceholdersOnlyToModelRequest(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.placeholders.library = types.PlaceholderLibrary{Placeholders: []types.PlaceholderItem{{Name: "角色", Value: "工程师"}, {Name: "问候", Value: "你好，{{角色}}"}}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "{{问候}}"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	contents := promptMessageContents(fakes.provider.lastRequest().Messages)
	if strings.Join(contents, "|") != "你好，工程师" {
		t.Fatalf("model message contents = %#v", contents)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 2 || session.Messages[0].Content != "{{问候}}" {
		t.Fatalf("stored messages = %#v", session.Messages)
	}
}

func TestStartRunUsesRoleDefaultHookPromptPreset(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.roles.hookPromptPresetID = "preset-role"
	fakes.storage.hookLibrary = types.HookPromptLibrary{Presets: []types.HookPromptPreset{{ID: "preset-role", Name: "Role", Messages: []types.HookPromptMessage{{ID: "h-role", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "role default", Order: 0}}}}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	contents := promptMessageContents(fakes.provider.lastRequest().Messages)
	want := []string{"role default", "hello"}
	if strings.Join(contents, "|") != strings.Join(want, "|") {
		t.Fatalf("model message contents = %#v, want %#v", contents, want)
	}
}

func TestStartRunHookPromptPresetOverridesRoleDefault(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.roles.hookPromptPresetID = "preset-role"
	fakes.storage.hookLibrary = types.HookPromptLibrary{Presets: []types.HookPromptPreset{
		{ID: "preset-role", Name: "Role", Messages: []types.HookPromptMessage{{ID: "h-role", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "role default", Order: 0}}},
		{ID: "preset-session", Name: "Session", Messages: []types.HookPromptMessage{{ID: "h-session", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "session override", Order: 0}}},
	}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", HookPromptMode: types.HookPromptSelectionModePreset, HookPromptPresetID: "preset-session"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	contents := promptMessageContents(fakes.provider.lastRequest().Messages)
	want := []string{"session override", "hello"}
	if strings.Join(contents, "|") != strings.Join(want, "|") {
		t.Fatalf("model message contents = %#v, want %#v", contents, want)
	}
	session := fakes.storage.lastSession()
	if session.Metadata[types.SessionMetadataHookPromptMode] != types.HookPromptSelectionModePreset || session.Metadata[types.SessionMetadataHookPromptPresetID] != "preset-session" {
		t.Fatalf("session hook prompt metadata = %#v", session.Metadata)
	}
}

func TestStartRunHookPromptNoneDisablesRoleDefault(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.roles.hookPromptPresetID = "preset-role"
	fakes.storage.hookLibrary = types.HookPromptLibrary{Presets: []types.HookPromptPreset{{ID: "preset-role", Name: "Role", Messages: []types.HookPromptMessage{{ID: "h-role", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "role default", Order: 0}}}}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", HookPromptMode: types.HookPromptSelectionModeNone})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)
	contents := promptMessageContents(fakes.provider.lastRequest().Messages)
	want := []string{"hello"}
	if strings.Join(contents, "|") != strings.Join(want, "|") {
		t.Fatalf("model message contents = %#v, want %#v", contents, want)
	}
	session := fakes.storage.lastSession()
	if session.Metadata[types.SessionMetadataHookPromptMode] != types.HookPromptSelectionModeNone || session.Metadata[types.SessionMetadataHookPromptPresetID] != "" {
		t.Fatalf("session hook prompt metadata = %#v", session.Metadata)
	}
}

func promptMessageContents(messages []types.PromptMessage) []string {
	contents := make([]string, 0, len(messages))
	for _, message := range messages {
		contents = append(contents, message.Content)
	}
	return contents
}

func TestStartRunDoesNotAutoInjectToolInstructionsOrNativeTools(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	if len(request.Tools) != 0 {
		t.Fatalf("native tools = %#v", request.Tools)
	}
	for _, message := range request.Messages {
		if strings.Contains(message.Content, "<<<TOOL_REQUEST>>>") {
			t.Fatalf("tool instructions were auto injected: %#v", request.Messages)
		}
	}
}

func TestStartRunPassesReasoningEffortToModelAndSessionMetadata(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", ReasoningEffort: types.ReasoningEffortHigh})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	if request.ReasoningEffort != types.ReasoningEffortHigh {
		t.Fatalf("reasoning effort = %q", request.ReasoningEffort)
	}
	session := fakes.storage.lastSession()
	if session.Metadata["reasoningEffort"] != string(types.ReasoningEffortHigh) {
		t.Fatalf("session metadata = %#v", session.Metadata)
	}
}

func TestStartRunUsesModelOverrideAndSessionMetadata(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	override := types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "anthropic-main", ModelID: "claude-sonnet-4"}
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", ModelOverride: &override})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	if request.Coordinate.Kind != types.ModelCoordinateKindProvider || request.Coordinate.ProviderID != "anthropic-main" || request.Coordinate.ModelID != "claude-sonnet-4" {
		t.Fatalf("model coordinate = %#v", request.Coordinate)
	}
	session := fakes.storage.lastSession()
	if session.Metadata[types.SessionMetadataModelOverrideKind] != types.ModelCoordinateKindProvider || session.Metadata[types.SessionMetadataModelOverrideProviderID] != "anthropic-main" || session.Metadata[types.SessionMetadataModelOverrideModelID] != "claude-sonnet-4" {
		t.Fatalf("session metadata = %#v", session.Metadata)
	}
}

func TestStartRunUsesExistingSessionModelOverride(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", Metadata: map[string]string{types.SessionMetadataModelOverrideKind: types.ModelCoordinateKindProvider, types.SessionMetadataModelOverrideProviderID: "anthropic-main", types.SessionMetadataModelOverrideModelID: "claude-sonnet-4"}, Messages: []types.Message{{ID: "u1", Type: "user", Content: "hello", BranchID: "main", CreatedAt: now, UpdatedAt: now}}, CreatedAt: now, UpdatedAt: now, LastActive: now}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	if request.Coordinate.ProviderID != "anthropic-main" || request.Coordinate.ModelID != "claude-sonnet-4" {
		t.Fatalf("model coordinate = %#v", request.Coordinate)
	}
}

func TestRunMessageSaveDoesNotOverwriteNewerSessionReasoningEffort(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", ReasoningEffort: types.ReasoningEffortHigh})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	session := fakes.storage.lastSession()
	session.Metadata["reasoningEffort"] = string(types.ReasoningEffortLow)
	if err := fakes.storage.SaveSession(context.Background(), session); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}
	close(fakes.provider.block)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	after := fakes.storage.lastSession()
	if after.Metadata["reasoningEffort"] != string(types.ReasoningEffortLow) {
		t.Fatalf("newer session reasoning effort was overwritten: %#v", after.Metadata)
	}
}

func TestStartRunPersistsNewReasoningEffortForExistingSession(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", Metadata: map[string]string{"reasoningEffort": string(types.ReasoningEffortLow)}, Messages: []types.Message{{ID: "u1", Type: "user", Content: "hello", BranchID: "main", CreatedAt: now, UpdatedAt: now}}, CreatedAt: now, UpdatedAt: now, LastActive: now}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1", ReasoningEffort: types.ReasoningEffortHigh})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	after := fakes.storage.sessions["developer/session-1"]
	if after.Metadata["reasoningEffort"] != string(types.ReasoningEffortHigh) {
		t.Fatalf("reasoning effort was not persisted: %#v", after.Metadata)
	}
}

func TestStartRunRejectsInvalidReasoningEffort(t *testing.T) {
	fakes := newRuntimeFakes()
	system := newTestRuntime(t, fakes, Config{})
	_, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello", ReasoningEffort: "extreme"})
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "runtime.invalid_request" {
		t.Fatalf("error = %#v", err)
	}
}

func TestStartRunPassesOnlyNativeToolsToProvider(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.roles.policy = types.ToolPolicy{
		Tools:       []string{"file-reader", "web-search"},
		NativeTools: []string{"web-search"},
		RunModes:    map[string]types.ToolRunMode{"file-reader": types.ToolRunAsk, "web-search": types.ToolRunAsk},
	}
	fakes.tool.toolSummaries = []types.ToolSummary{{ID: "file-reader", Name: "file-reader", Description: "Read files", Type: "local"}, {ID: "web-search", Name: "web-search", Description: "Search web", Type: "network"}}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	request := fakes.provider.lastRequest()
	if len(request.Tools) != 1 || request.Tools[0].Name != "web-search" {
		t.Fatalf("native tools = %#v", request.Tools)
	}
	if len(request.Messages) != 1 || request.Messages[0].Role != "user" {
		t.Fatalf("model messages = %#v", request.Messages)
	}
}

func TestStartRunPersistsInputMessageBeforeReturning(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if state.InputMessageID == "" || state.LastMessageID != state.InputMessageID {
		t.Fatalf("initial run message ids = input %q last %q", state.InputMessageID, state.LastMessageID)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 1 {
		t.Fatalf("messages before model response = %#v", session.Messages)
	}
	if session.Messages[0].ID != state.InputMessageID || session.Messages[0].Type != "user" || session.Messages[0].Content != "hello" {
		t.Fatalf("input message = %#v state=%#v", session.Messages[0], state)
	}
	close(fakes.provider.block)
	waitRun(t, system, state.ID)
}

func TestStartRunStreamCreatesAssistantAndPublishesDeltas(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "先想一下", Reasoning: "先想一下", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "he", Content: "he", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "llo", Content: "hello", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-1", Content: "hello", Reasoning: "先想一下"}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hello", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if !state.Stream {
		t.Fatalf("state stream = false")
	}
	if state.InputMessageID == "" || state.LastMessageID != state.InputMessageID {
		t.Fatalf("initial stream message ids = input %q last %q", state.InputMessageID, state.LastMessageID)
	}
	sessionBeforeModel := fakes.storage.lastSession()
	if len(sessionBeforeModel.Messages) != 1 || sessionBeforeModel.Messages[0].Type != "user" {
		t.Fatalf("stream initial messages = %#v", sessionBeforeModel.Messages)
	}
	close(fakes.provider.block)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted || final.LastMessageID == "" || final.LastMessageID == state.LastMessageID {
		t.Fatalf("final = %#v initial=%#v", final, state)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 2 || session.Messages[1].Content != "hello" || session.Messages[1].ID != final.LastMessageID {
		t.Fatalf("final stream messages = %#v", session.Messages)
	}
	if part := reasoningPartByType(session.Messages[1]); part == nil || part.Text != "先想一下" {
		t.Fatalf("reasoning part = %#v", session.Messages[1].Parts)
	}
	gotContent := ""
	gotReasoning := ""
	deadline := time.After(2 * time.Second)
	for gotContent != "hello" || gotReasoning != "先想一下" {
		select {
		case event := <-events:
			if event.Type != "assistant_message_delta" {
				continue
			}
			payload, ok := event.Payload.(types.RunMessageDelta)
			if !ok {
				t.Fatalf("delta payload = %#v", event.Payload)
			}
			if payload.MessageID == "" {
				t.Fatalf("delta missing message id: %#v", payload)
			}
			gotContent += payload.ContentDelta
			gotReasoning += payload.ReasoningDelta
		case <-deadline:
			t.Fatalf("stream deltas content=%q reasoning=%q", gotContent, gotReasoning)
		}
	}
}

func TestRunRecordsModelTimingForStreamingReply(t *testing.T) {
	fakes := newRuntimeFakes()
	const gap = 30 * time.Millisecond
	fakes.provider.streamEventGap = gap
	fakes.provider.streamFirstEventDelay = gap
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "想", Reasoning: "想", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventReasoningDelta, ReasoningDelta: "法", Reasoning: "想法", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "你", Content: "你", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "好", Content: "你好", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-timing", Content: "你好", Reasoning: "想法"}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hi", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	message := session.Messages[len(session.Messages)-1]
	if message.Type != "assistant" {
		t.Fatalf("last message = %#v", message)
	}
	gapMs := int64(gap / time.Millisecond)
	if message.ModelDurationMs < gapMs {
		t.Fatalf("modelDurationMs = %d, want >= %d", message.ModelDurationMs, gapMs)
	}
	// 首字 = 调用开始到首个真实增量（这里是首个思考增量）到达的等待。
	if message.FirstTokenMs < gapMs/2 || message.FirstTokenMs > message.ModelDurationMs {
		t.Fatalf("firstTokenMs = %d, want between %d and %d", message.FirstTokenMs, gapMs/2, message.ModelDurationMs)
	}
	reasoning := reasoningPartByType(message)
	if reasoning == nil || reasoning.DurationMs < gapMs/2 {
		t.Fatalf("reasoning duration = %#v, want >= %d", reasoning, gapMs/2)
	}
	text := textPartByType(message)
	if text == nil || text.DurationMs < gapMs/2 {
		t.Fatalf("text duration = %#v, want >= %d", text, gapMs/2)
	}
	if message.ModelDurationMs < reasoning.DurationMs || message.ModelDurationMs < text.DurationMs {
		t.Fatalf("model duration %d should not be less than reasoning %d / text %d", message.ModelDurationMs, reasoning.DurationMs, text.DurationMs)
	}
}

func TestRunRecordsFirstTokenFromContentWithoutReasoning(t *testing.T) {
	fakes := newRuntimeFakes()
	const gap = 30 * time.Millisecond
	fakes.provider.streamEventGap = gap
	fakes.provider.streamFirstEventDelay = gap
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "你", Content: "你", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "好", Content: "你好", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-content-first", Content: "你好"}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hi", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	message := session.Messages[len(session.Messages)-1]
	gapMs := int64(gap / time.Millisecond)
	// 没有思考增量时，正文的首个增量就是首字。
	if message.FirstTokenMs < gapMs/2 || message.FirstTokenMs > message.ModelDurationMs {
		t.Fatalf("firstTokenMs = %d, want between %d and %d", message.FirstTokenMs, gapMs/2, message.ModelDurationMs)
	}
}

func TestRunRecordsModelDurationForNonStreamingReply(t *testing.T) {
	fakes := newRuntimeFakes()
	const delay = 40 * time.Millisecond
	fakes.provider.completeDelay = delay
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "答", Reasoning: "想"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hi"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	message := session.Messages[len(session.Messages)-1]
	if message.ModelDurationMs < int64(delay/time.Millisecond)/2 {
		t.Fatalf("modelDurationMs = %d, want >= %d", message.ModelDurationMs, int64(delay/time.Millisecond)/2)
	}
	// 非流式没有增量到达的时刻，首字留空，不拿总耗时冒充。
	if message.FirstTokenMs != 0 {
		t.Fatalf("non-streaming firstTokenMs = %d, want 0", message.FirstTokenMs)
	}
	// 非流式没有可依据的阶段跨度：思考与正文部件即使存在，耗时也保持为空。
	if reasoning := reasoningPartByType(message); reasoning != nil && reasoning.DurationMs != 0 {
		t.Fatalf("non-streaming reasoning duration = %#v, want empty", reasoning)
	}
	if text := textPartByType(message); text != nil && text.DurationMs != 0 {
		t.Fatalf("non-streaming text duration = %#v, want empty", text)
	}
}

// TestRunCarriesProducedToolImagesIntoNextModelRequest 钉住生图闭环的下一轮请求：
// 工具产出附件挂到助手消息并记录产出调用标识；下一轮组装时进入 ToolImages，
// 不混入助手消息的普通图片通道。
func TestRunCarriesProducedToolImagesIntoNextModelRequest(t *testing.T) {
	fakes := newRuntimeFakes()
	imageDataURL := "data:image/png;base64,iVBORw0KGgo="
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "ai-image", Arguments: map[string]any{"prompt": "猫"}}}},
		{ID: "m2", Content: "完成"},
	}
	fakes.tool.executeResult = types.ToolResult{
		ID: "result-1", Status: types.ToolStatusSuccess, Content: "图片已生成",
		ProducedAttachments: []types.MessageAttachment{{ID: "att-9", Kind: "image", Name: "生成图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-9/image.png"}},
		CreatedAt:           time.Now().UTC(),
	}
	fakes.storage.images["sessions/roles/developer/session-1/attachments/att-9/image.png"] = imageDataURL
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "画一只猫"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	requests := fakes.provider.requests
	if len(requests) != 2 {
		t.Fatalf("model requests = %d", len(requests))
	}
	second := requests[1]
	var assistant *types.PromptMessage
	for index := range second.Messages {
		if second.Messages[index].Role == "assistant" && len(second.Messages[index].Parts) > 0 {
			assistant = &second.Messages[index]
			break
		}
	}
	if assistant == nil {
		t.Fatalf("second request has no assistant tool message: %#v", second.Messages)
	}
	if len(assistant.Images) != 0 {
		t.Fatalf("assistant must not carry plain images: %#v", assistant.Images)
	}
	if len(assistant.ToolImages) != 1 || assistant.ToolImages[0].CallID != "intent-1" || assistant.ToolImages[0].AttachmentID != "att-9" {
		t.Fatalf("assistant tool images = %#v", assistant.ToolImages)
	}
}

func TestRunCopiesToolExecutionDurationIntoPartResult(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.completeDelay = 20 * time.Millisecond
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader"}}},
		{ID: "m2", Content: "完成"},
	}
	fakes.tool.executeResult = types.ToolResult{ID: "result-1", Status: types.ToolStatusSuccess, Content: "tool ok", DurationMs: 321, CreatedAt: time.Now().UTC()}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	var part *types.MessagePart
	var toolMessage *types.Message
	for index := range session.Messages {
		if found := toolPartByCallID(session.Messages[index], "intent-1"); found != nil {
			part = found
			toolMessage = &session.Messages[index]
			break
		}
	}
	if part == nil || part.Result == nil || part.Result.DurationMs != 321 {
		t.Fatalf("tool part result = %#v", part)
	}
	if toolMessage == nil || toolMessage.ModelDurationMs <= 0 {
		t.Fatalf("tool round model duration = %#v", toolMessage)
	}
}

func TestStartRunStreamPreferenceComesFromSessionFact(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "hi", Content: "hi", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-1", Content: "hi"}
	now := time.Now().UTC()
	// 会话事实：显式非流式。
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID: "session-1", RoleID: "developer", Title: "Chat", Status: string(types.RunStatusCreated),
		Metadata: map[string]string{types.SessionMetadataStreamEnabled: "false"},
		Messages: []types.Message{}, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if state.Stream {
		t.Fatalf("run should follow session fact (non-stream), got stream=true")
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}

	// 请求显式指定优先于会话事实。
	state, err = system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", SessionID: "session-1", Message: "hello again", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() explicit error = %v", err)
	}
	if !state.Stream {
		t.Fatalf("explicit request stream should win, got stream=false")
	}
	waitRun(t, system, state.ID)
}

func TestListActiveRunsReturnsOnlyLiveRuns(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	runs, err := system.ListActiveRuns(context.Background())
	if err != nil {
		t.Fatalf("ListActiveRuns() error = %v", err)
	}
	if len(runs) != 1 || runs[0].ID != state.ID || runs[0].Status != types.RunStatusRunning || runs[0].InputMessageID == "" {
		t.Fatalf("active runs = %#v state=%#v", runs, state)
	}
	close(fakes.provider.block)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	runs, err = system.ListActiveRuns(context.Background())
	if err != nil {
		t.Fatalf("ListActiveRuns() after complete error = %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("active runs after complete = %#v", runs)
	}
}

func TestModelRetryPublishesFailureAndThenCompletes(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.errors = []error{retryableProviderServiceError("upstream temporarily busy", "1")}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done after retry"}}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	retrying := waitRunRetrying(t, events, state.ID)
	if retrying.Status != types.RunStatusRunning || retrying.Error != nil || retrying.Retry == nil {
		t.Fatalf("retrying state = %#v", retrying)
	}
	if retrying.Retry.Attempt != 1 || retrying.Retry.MaxAttempts != modelRetryMaxAttempts || retrying.Retry.DelayMs != 1 {
		t.Fatalf("retry info = %#v", retrying.Retry)
	}
	failure := retrying.Retry.Failure
	if failure == nil || failure.Message != "failed to complete model request" || failure.Cause == nil || failure.Cause.Message != "upstream temporarily busy" {
		t.Fatalf("retry failure = %#v", failure)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted || final.Retry != nil || final.Error != nil {
		t.Fatalf("final = %#v", final)
	}
	if got := fakes.provider.callCount(); got != 2 {
		t.Fatalf("model call count = %d", got)
	}
}

func TestModelRetrySkipsPermanentFailure(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.errors = []error{apperrors.New("model-provider-system", "provider.invalid_request", "bad request")}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || final.Retry != nil || final.Error == nil {
		t.Fatalf("final = %#v", final)
	}
	if got := fakes.provider.callCount(); got != 1 {
		t.Fatalf("model call count = %d", got)
	}
}

func TestModelRetryWaitingCanBeCancelled(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.errors = []error{retryableProviderServiceError("upstream asks to wait", "1000")}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "should not be used"}}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	retrying := waitRunRetrying(t, events, state.ID)
	if retrying.Retry == nil || retrying.Retry.Failure == nil {
		t.Fatalf("retrying = %#v", retrying)
	}
	if err := system.CancelRun(context.Background(), state.ID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCancelled || final.Error != nil || final.Retry != nil {
		t.Fatalf("final = %#v", final)
	}
	if got := fakes.provider.callCount(); got != 1 {
		t.Fatalf("model call count = %d", got)
	}
}

// TestStreamRetryRollsBackFailedAttemptOutput 钉住 B4：
// 流式首次尝试先产出正文再失败，重试只返回工具调用时，
// 上一次失败尝试写进助手消息的正文必须被回滚干净，不得与本次产出拼在同一条消息上。
func TestStreamRetryRollsBackFailedAttemptOutput(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.streamEventsBatches = [][]types.ModelStreamEvent{
		{{Type: types.ModelStreamEventContentDelta, ContentDelta: "stale draft", Content: "stale draft", CreatedAt: time.Now().UTC()}},
		{},
		{{Type: types.ModelStreamEventContentDelta, ContentDelta: "final", Content: "final", CreatedAt: time.Now().UTC()}},
	}
	fakes.provider.streamPostErrors = []error{retryableProviderServiceError("upstream temporarily busy", "1"), nil, nil}
	fakes.provider.streamResponses = []types.ModelResponse{
		{ID: "m1"},
		{ID: "m2", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m3", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hi", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if got := fakes.provider.callCount(); got != 3 {
		t.Fatalf("model call count = %d, want 3", got)
	}
	session := fakes.storage.lastSession()
	for _, message := range session.Messages {
		if strings.Contains(message.Content, "stale draft") {
			t.Fatalf("failed attempt residue leaked into stored session: %#v", session.Messages)
		}
	}
	part := toolPartByCallIDInSession(session, "intent-1")
	if part == nil || part.State != "completed" || part.Result == nil {
		t.Fatalf("tool part = %#v; messages = %#v", part, session.Messages)
	}
}

func TestStartRunFromUserMessageAppendsAssistantSibling(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Branching",
		Status:    string(types.RunStatusCompleted),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "old answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
		},
		LastActive: now.Add(time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "new answer"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 3 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	last := session.Messages[2]
	if last.Type != "assistant" || last.Content != "new answer" || last.ParentMessageID != "u1" {
		t.Fatalf("last message = %#v", last)
	}
	if last.BranchID == "" || last.BranchID == "main" {
		t.Fatalf("last branch id = %q", last.BranchID)
	}
	assertPromptMessageIDs(t, fakes.provider.lastPromptMessageIDs(), []string{"u1"})
}

func TestStartRunFromUserMessageUsesOnlyParentChainContext(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Branching",
		Status:    string(types.RunStatusCompleted),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "old answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
			{ID: "a2", Type: "assistant", Content: "other answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)},
			{ID: "u2", Type: "user", Content: "follow up", ParentMessageID: "a1", BranchID: "main", CreatedAt: now.Add(3 * time.Second), UpdatedAt: now.Add(3 * time.Second)},
		},
		LastActive: now.Add(3 * time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "reply"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u2"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	assertPromptMessageIDs(t, fakes.provider.lastPromptMessageIDs(), []string{"u1", "a1", "u2"})
	session := fakes.storage.sessions["developer/session-1"]
	last := session.Messages[len(session.Messages)-1]
	if last.Type != "assistant" || last.ParentMessageID != "u2" {
		t.Fatalf("last message = %#v", last)
	}
}

func TestStartRunFromContextUserMessageAppendsAssistantSibling(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Regenerate User Context",
		Status:    string(types.RunStatusCompleted),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "old answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
		},
		LastActive: now.Add(time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "regenerated"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", ContextMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	assertPromptMessageIDs(t, fakes.provider.lastPromptMessageIDs(), []string{"u1"})
	session := fakes.storage.sessions["developer/session-1"]
	last := session.Messages[len(session.Messages)-1]
	if last.Type != "assistant" || last.Content != "regenerated" || last.ParentMessageID != "u1" {
		t.Fatalf("last message = %#v", last)
	}
	if last.BranchID == "" || last.BranchID == "main" {
		t.Fatalf("last branch id = %q", last.BranchID)
	}
}

func TestStartRunFromContextMessageAppendsAssistantSibling(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Regenerate",
		Status:    string(types.RunStatusCompleted),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "tool result answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
			{ID: "u2", Type: "user", Content: "follow up", ParentMessageID: "a1", BranchID: "main", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)},
		},
		LastActive: now.Add(2 * time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "regenerated"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", ContextMessageID: "a1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	assertPromptMessageIDs(t, fakes.provider.lastPromptMessageIDs(), []string{"u1", "a1"})
	session := fakes.storage.sessions["developer/session-1"]
	if session.Messages[1].Content != "tool result answer" {
		t.Fatalf("original assistant was changed: %#v", session.Messages[1])
	}
	last := session.Messages[len(session.Messages)-1]
	if last.Type != "assistant" || last.Content != "regenerated" || last.ParentMessageID != "a1" {
		t.Fatalf("last message = %#v", last)
	}
	if last.BranchID == "" || last.BranchID == "main" {
		t.Fatalf("last branch id = %q", last.BranchID)
	}
}

func TestStartRunWithParentMessageIDAppendsUserAtSelectedMessage(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Branching",
		Status:    string(types.RunStatusCompleted),
		CreatedAt: now,
		UpdatedAt: now,
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
			{ID: "u2", Type: "user", Content: "existing follow up", ParentMessageID: "a1", BranchID: "main", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)},
		},
		LastActive: now.Add(2 * time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "reply"}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", Message: "new branch", ParentMessageID: "a1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 5 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	newUser := session.Messages[3]
	newAssistant := session.Messages[4]
	if newUser.Type != "user" || newUser.Content != "new branch" || newUser.ParentMessageID != "a1" {
		t.Fatalf("new user = %#v", newUser)
	}
	if newUser.BranchID == "" || newUser.BranchID == "main" {
		t.Fatalf("new user branch id = %q", newUser.BranchID)
	}
	if newAssistant.Type != "assistant" || newAssistant.ParentMessageID != newUser.ID || newAssistant.BranchID != newUser.BranchID {
		t.Fatalf("new assistant = %#v user=%#v", newAssistant, newUser)
	}
	gotState, err := system.GetRun(context.Background(), state.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if gotState.InputMessageID != newUser.ID || gotState.LastMessageID != newAssistant.ID {
		t.Fatalf("run message ids = input %q last %q, want input %q last %q", gotState.InputMessageID, gotState.LastMessageID, newUser.ID, newAssistant.ID)
	}
	assertPromptMessageIDs(t, fakes.provider.lastPromptMessageIDs(), []string{"u1", "a1", newUser.ID})
}

func TestStartRunFromNonUserMessageFails(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:     "session-1",
		RoleID: "developer",
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "answer", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
		},
		CreatedAt: now,
		UpdatedAt: now.Add(time.Second),
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "a1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || final.Reason == "" {
		t.Fatalf("final = %#v", final)
	}
	if calls := fakes.provider.callCount(); calls != 0 {
		t.Fatalf("provider calls = %d", calls)
	}
	if got := len(fakes.storage.sessions["developer/session-1"].Messages); got != 2 {
		t.Fatalf("messages were mutated on invalid run target: len=%d", got)
	}
}

func TestStartRunWithMissingParentMessageDoesNotMutateSession(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Messages:  []types.Message{{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", Message: "new branch", ParentMessageID: "missing"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || final.Reason == "" {
		t.Fatalf("final = %#v", final)
	}
	if calls := fakes.provider.callCount(); calls != 0 {
		t.Fatalf("provider calls = %d", calls)
	}
	if got := len(fakes.storage.sessions["developer/session-1"].Messages); got != 1 {
		t.Fatalf("messages were mutated on missing parent: len=%d", got)
	}
}

func TestConcurrentRunsOnDifferentBranchesPreserveMessages(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:     "session-1",
		RoleID: "developer",
		Title:  "Parallel",
		Status: string(types.RunStatusCompleted),
		Messages: []types.Message{
			{ID: "u1", Type: "user", Content: "root", BranchID: "main", CreatedAt: now, UpdatedAt: now},
			{ID: "a1", Type: "assistant", Content: "answer 1", ParentMessageID: "u1", BranchID: "main", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)},
			{ID: "u2", Type: "user", Content: "branch 1", ParentMessageID: "a1", BranchID: "main", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)},
			{ID: "a2", Type: "assistant", Content: "answer 2", ParentMessageID: "u1", BranchID: "branch-a2", CreatedAt: now.Add(3 * time.Second), UpdatedAt: now.Add(3 * time.Second)},
			{ID: "u3", Type: "user", Content: "branch 2", ParentMessageID: "a2", BranchID: "branch-a2", CreatedAt: now.Add(4 * time.Second), UpdatedAt: now.Add(4 * time.Second)},
		},
		CreatedAt:  now,
		UpdatedAt:  now.Add(4 * time.Second),
		LastActive: now.Add(4 * time.Second),
	}
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "reply one"}, {ID: "m2", Content: "reply two"}}
	system := newTestRuntime(t, fakes, Config{})
	run1, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u2"})
	if err != nil {
		t.Fatalf("StartRun(run1) error = %v", err)
	}
	run2, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u3"})
	if err != nil {
		t.Fatalf("StartRun(run2) error = %v", err)
	}
	waitRun(t, system, run1.ID)
	waitRun(t, system, run2.ID)
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 7 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	if _, ok := messageByID(session.Messages, run1.LastMessageID); !ok {
		t.Fatalf("run1 message missing: %q messages=%#v", run1.LastMessageID, session.Messages)
	}
	if _, ok := messageByID(session.Messages, run2.LastMessageID); !ok {
		t.Fatalf("run2 message missing: %q messages=%#v", run2.LastMessageID, session.Messages)
	}
}

func TestConcurrentRunsFromSameUserMessageCreateDistinctReplySlots(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:        "session-1",
		RoleID:    "developer",
		Title:     "Parallel replies",
		Status:    string(types.RunStatusCompleted),
		Messages:  []types.Message{{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	fakes.provider.block = make(chan struct{})
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "first"}, {ID: "m2", Content: "second"}}
	system := newTestRuntime(t, fakes, Config{})
	run1, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun(run1) error = %v", err)
	}
	run2, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun(run2) error = %v", err)
	}
	close(fakes.provider.block)
	waitRun(t, system, run1.ID)
	waitRun(t, system, run2.ID)
	session := fakes.storage.sessions["developer/session-1"]
	answers := []types.Message{}
	for _, message := range session.Messages {
		if message.Type == "assistant" && message.ParentMessageID == "u1" {
			answers = append(answers, message)
		}
	}
	if len(answers) != 2 {
		t.Fatalf("answers = %#v messages=%#v", answers, session.Messages)
	}
	if answers[0].BranchID == "" || answers[1].BranchID == "" || answers[0].BranchID == answers[1].BranchID {
		t.Fatalf("answers share branch: %#v", answers)
	}
}

func TestRunWaitsForToolConfirmationThenCompletes(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.prepareDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation}
	fakes.tool.confirmedDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusAllowed}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, system, state.ID, types.RunStatusWaitingConfirmation)
	if err := system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-1", Approved: true}); err != nil {
		t.Fatalf("SubmitToolConfirmation() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 1 {
		t.Fatalf("executeCount = %d", fakes.tool.executeCount)
	}
}

func TestRunDoesNotRecognizeTextRequestInAssistantContent(t *testing.T) {
	fakes := newRuntimeFakes()
	rawRequest := "<<<TOOL_REQUEST>>>\n[tool]: file-reader\n[path]: README.md\n<<<END_TOOL_REQUEST>>>"
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "I will check.\n\n" + rawRequest}}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use text tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 0 || len(fakes.tool.normalizedIntents) != 0 || fakes.provider.callCount() != 1 {
		t.Fatalf("text request triggered tool flow execute=%d intents=%#v calls=%d", fakes.tool.executeCount, fakes.tool.normalizedIntents, fakes.provider.callCount())
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) < 2 || session.Messages[1].Content != "I will check.\n\n"+rawRequest {
		t.Fatalf("assistant message = %#v", session.Messages)
	}
	for _, part := range session.Messages[1].Parts {
		if part.Type == "tool" {
			t.Fatalf("text request created a tool part: %#v", session.Messages[1].Parts)
		}
	}
}

func TestRunExecutesNativeToolIntentIntoUnifiedToolFlow(t *testing.T) {
	fakes := newRuntimeFakes()
	rawArgs := `{"path":"README.md"}`
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "I will check.", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}, Raw: rawArgs}}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use native tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 1 || len(fakes.tool.normalizedIntents) != 1 || fakes.tool.normalizedIntents[0].ToolName != "file-reader" {
		t.Fatalf("tool flow execute=%d intents=%#v", fakes.tool.executeCount, fakes.tool.normalizedIntents)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) < 2 || session.Messages[1].Content != "I will check." {
		t.Fatalf("assistant message = %#v", session.Messages)
	}
	if got := toolPartByCallID(session.Messages[1], "intent-1"); got == nil || got.State != "completed" || got.Raw != rawArgs || got.Result == nil || got.Result.Content != "tool ok" || len(got.Display) != 0 {
		t.Fatalf("tool part = %#v", session.Messages[1].Parts)
	}
}

func TestRunPublishesToolOutputUpdateEvents(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "checking", ToolIntents: []types.ToolIntent{{ID: "intent-out-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.outputUpdates = []types.ToolOutputUpdate{
		{CallID: "intent-out-1", ToolName: "file-reader", Bytes: 1024, Preview: "progress-first"},
		{CallID: "intent-out-1", ToolName: "file-reader", Bytes: 2048, Preview: "progress-second"},
	}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "checking"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	got := []types.ToolOutputUpdateEventPayload{}
	deadline := time.After(4 * time.Second)
	for len(got) < 2 {
		select {
		case event := <-events:
			if event.Type != "tool_output_update" {
				continue
			}
			payload, ok := event.Payload.(types.ToolOutputUpdateEventPayload)
			if !ok {
				t.Fatalf("payload = %#v", event.Payload)
			}
			got = append(got, payload)
		case <-deadline:
			t.Fatalf("tool output updates = %#v", got)
		}
	}
	if got[0].Preview != "progress-first" || got[0].Bytes != 1024 || got[0].CallID != "intent-out-1" || got[0].ToolName != "file-reader" {
		t.Fatalf("first update = %#v", got[0])
	}
	if got[1].Preview != "progress-second" || got[1].Bytes != 2048 {
		t.Fatalf("second update = %#v", got[1])
	}
	if got[0].RunID != state.ID || got[0].SessionID == "" || got[0].MessageID == "" {
		t.Fatalf("update context = %#v", got[0])
	}
}

func TestRunNativeToolUsesUnifiedConfirmationState(t *testing.T) {
	fakes := newRuntimeFakes()
	rawArgs := `{"path":"README.md"}`
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}, Raw: rawArgs}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.prepareDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation}
	fakes.tool.confirmedDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusAllowed}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use native tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, system, state.ID, types.RunStatusWaitingConfirmation)
	session := fakes.storage.lastSession()
	if len(session.Messages) < 2 || session.Messages[1].Content != "need tool" {
		t.Fatalf("assistant content = %#v", session.Messages)
	}
	part := toolPartByCallID(session.Messages[1], "intent-1")
	if part == nil || part.State != "needs_confirmation" || part.Raw != rawArgs || part.Decision == nil {
		t.Fatalf("confirmation part = %#v", session.Messages[1].Parts)
	}
	if err := system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-1", Approved: true}); err != nil {
		t.Fatalf("SubmitToolConfirmation() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	finalSession := fakes.storage.lastSession()
	part = toolPartByCallID(finalSession.Messages[1], "intent-1")
	if part == nil || part.State != "completed" || part.Result == nil || part.Result.Content != "tool ok" {
		t.Fatalf("completed part = %#v", finalSession.Messages[1].Parts)
	}
}

func TestRunExecutesMultipleToolIntentsFromOneModelResponse(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}, {ID: "intent-2", ToolName: "file-reader", Arguments: map[string]any{"path": "CHANGELOG.md"}}}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 2 || len(fakes.tool.normalizedIntents) != 2 {
		t.Fatalf("tool flow execute=%d intents=%#v", fakes.tool.executeCount, fakes.tool.normalizedIntents)
	}
	session := fakes.storage.lastSession()
	if got := completedToolPartCount(session.Messages[1]); got != 2 {
		t.Fatalf("completed tool part count = %d messages=%#v", got, session.Messages)
	}
}

func TestRunKeepsOneToolPartPerCallWhenCallIDsRepeat(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{
			{ID: "dup", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}},
			{ID: "dup", ToolName: "file-reader", Arguments: map[string]any{"path": "CHANGELOG.md"}},
		}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 2 || len(fakes.tool.normalizedIntents) != 2 {
		t.Fatalf("tool flow execute=%d intents=%#v", fakes.tool.executeCount, fakes.tool.normalizedIntents)
	}
	session := fakes.storage.lastSession()
	parts := toolPartsByCallID(session.Messages[1], "dup")
	if len(parts) != 2 {
		t.Fatalf("duplicate call id must keep one part per call: %#v", session.Messages[1].Parts)
	}
	for _, part := range parts {
		if part.State != "completed" || part.Result == nil || part.Result.Content != "tool ok" {
			t.Fatalf("tool part = %#v", part)
		}
	}
	if parts[0].ID == parts[1].ID || parts[0].ID == "" {
		t.Fatalf("tool parts must carry distinct internal identities: %#v", parts)
	}
	second := fakes.provider.lastRequest()
	var assistant *types.PromptMessage
	for index := range second.Messages {
		if second.Messages[index].Role == "assistant" && len(second.Messages[index].Parts) > 0 {
			assistant = &second.Messages[index]
			break
		}
	}
	if assistant == nil {
		t.Fatalf("second request has no assistant tool message: %#v", second.Messages)
	}
	promptToolParts := 0
	for _, part := range assistant.Parts {
		if part.Type != "tool" {
			continue
		}
		promptToolParts++
		if part.Result == nil {
			t.Fatalf("assistant tool part missing result: %#v", part)
		}
	}
	if promptToolParts != 2 {
		t.Fatalf("assistant tool parts = %#v", assistant.Parts)
	}
}

func TestRunWrapsMalformedToolIntentAsFailureAndContinues(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{{ID: "intent-bad", ToolName: "file-reader", ArgumentError: "failed to parse tool arguments"}, {ID: "intent-good", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 1 || len(fakes.tool.normalizedIntents) != 1 {
		t.Fatalf("tool flow execute=%d intents=%#v", fakes.tool.executeCount, fakes.tool.normalizedIntents)
	}
	session := fakes.storage.lastSession()
	bad := toolPartByCallID(session.Messages[1], "intent-bad")
	if bad == nil || bad.State != "error" || bad.Result == nil || bad.Result.Status != types.ToolStatusFailed || !strings.Contains(bad.Result.Content, "failed to parse tool arguments") {
		t.Fatalf("bad tool part = %#v", bad)
	}
	good := toolPartByCallID(session.Messages[1], "intent-good")
	if good == nil || good.State != "completed" || good.Result == nil || good.Result.Status != types.ToolStatusSuccess {
		t.Fatalf("good tool part = %#v", good)
	}
}

func TestRunPublishesAssistantMessageUpdateWhenEachToolFinishes(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "slow.md"}}, {ID: "intent-2", ToolName: "file-reader", Arguments: map[string]any{"path": "fast.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.executeDelays = map[string]time.Duration{"intent-1": 180 * time.Millisecond, "intent-2": 20 * time.Millisecond}
	fakes.storage.toolParallelLimitSet = true
	fakes.storage.toolParallelLimit = types.ToolParallelLimitConfig{MaxParallelTools: 2}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Type != "assistant_message_update" {
				continue
			}
			payload, ok := event.Payload.(types.RunAssistantMessageUpdate)
			if !ok {
				t.Fatalf("assistant update payload = %#v", event.Payload)
			}
			fast := toolPartByCallID(payload.Message, "intent-2")
			slow := toolPartByCallID(payload.Message, "intent-1")
			if fast != nil && fast.State == "completed" && fast.Result != nil {
				if slow != nil && slow.State == "completed" && slow.Result != nil {
					t.Fatalf("fast tool update was only visible after slow tool completed: %#v", payload.Message.Parts)
				}
				final := waitRun(t, system, state.ID)
				if final.Status != types.RunStatusCompleted {
					t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
				}
				return
			}
		case <-deadline:
			t.Fatalf("did not receive fast tool assistant update before timeout")
		}
	}
}

func TestRunDoesNotPublishEmptyWaitingAssistantAfterToolResults(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.streamResponses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "use tool", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	toolCompleted := false
	emptyWaitingAfterTool := false
	deadline := time.After(100 * time.Millisecond)
	for {
		select {
		case event := <-events:
			if event.Type != "assistant_message_update" {
				continue
			}
			payload, ok := event.Payload.(types.RunAssistantMessageUpdate)
			if !ok {
				t.Fatalf("assistant update payload = %#v", event.Payload)
			}
			part := toolPartByCallID(payload.Message, "intent-1")
			if part != nil && part.State == "completed" && part.Result != nil {
				toolCompleted = true
				continue
			}
			if toolCompleted && payload.Status == types.RunStatusRunning && payload.Message.Type == "assistant" && strings.TrimSpace(payload.Message.Content) == "" && len(payload.Message.Parts) == 0 {
				emptyWaitingAfterTool = true
			}
		case <-deadline:
			if !toolCompleted {
				t.Fatalf("did not receive completed tool assistant update")
			}
			if emptyWaitingAfterTool {
				t.Fatalf("received empty assistant waiting update after tool result")
			}
			return
		}
	}
}

func TestRunPersistsReasoningWhenToolIntentHasNoVisibleAssistantText(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "", Reasoning: "先判断该调用哪个工具", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) < 2 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	part := reasoningPartByType(session.Messages[1])
	if part == nil || part.Text != "先判断该调用哪个工具" {
		t.Fatalf("reasoning part = %#v", session.Messages[1].Parts)
	}
	if session.Messages[len(session.Messages)-1].Content != "final" {
		t.Fatalf("final assistant content = %#v", session.Messages)
	}
}

func TestRunExecutesToolBatchWithParallelLimit(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}, {ID: "intent-2", ToolName: "file-reader", Arguments: map[string]any{"path": "CHANGELOG.md"}}, {ID: "intent-3", ToolName: "file-reader", Arguments: map[string]any{"path": "LICENSE"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.executeDelay = 80 * time.Millisecond
	fakes.storage.toolParallelLimitSet = true
	fakes.storage.toolParallelLimit = types.ToolParallelLimitConfig{MaxParallelTools: 2}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 3 || fakes.tool.maxActiveExecutions != 2 {
		t.Fatalf("tool execution count=%d maxActive=%d", fakes.tool.executeCount, fakes.tool.maxActiveExecutions)
	}
}

func TestRunWaitsForMultipleToolConfirmationsThenExecutesBatch(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tools", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}, {ID: "intent-2", ToolName: "file-reader", Arguments: map[string]any{"path": "CHANGELOG.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.prepareDecisions = map[string]types.PermissionDecision{
		"intent-1": {ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation},
		"intent-2": {ID: "decision-2", ActionID: "intent-2", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation},
	}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, system, state.ID, types.RunStatusWaitingConfirmation)
	if err := system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-2", Approved: true}); err != nil {
		t.Fatalf("SubmitToolConfirmation(decision-2) error = %v", err)
	}
	interim, err := system.GetRun(context.Background(), state.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if interim.Status != types.RunStatusWaitingConfirmation {
		t.Fatalf("interim status = %s", interim.Status)
	}
	interimSession := fakes.storage.lastSession()
	part1 := toolPartByCallID(interimSession.Messages[1], "intent-1")
	part2 := toolPartByCallID(interimSession.Messages[1], "intent-2")
	if part1 == nil || part1.State != "needs_confirmation" || part1.Decision == nil || part1.Decision.Status != types.PermissionStatusNeedsConfirmation {
		t.Fatalf("first pending part = %#v", part1)
	}
	if part2 == nil || part2.State != "approved" || part2.Decision == nil || part2.Decision.Status != types.PermissionStatusAllowed {
		t.Fatalf("second approved part = %#v", part2)
	}
	if err := system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-1", Approved: true}); err != nil {
		t.Fatalf("SubmitToolConfirmation(decision-1) error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 2 {
		t.Fatalf("executeCount = %d", fakes.tool.executeCount)
	}
	session := fakes.storage.lastSession()
	if got := completedToolPartCount(session.Messages[1]); got != 2 {
		t.Fatalf("completed tool part count = %d messages=%#v", got, session.Messages)
	}
}

// TestSubmitToolConfirmationDoesNotHangWhenRunCancelledConcurrently 覆盖 A2：
// 运行停在「等待确认」时并发触发「取消运行」与「提交确认」，
// 投递方必须拿到回执或明确错误而不得永久阻塞，运行也必须落到终态（取消），
// 不能停在「运行中」或「等待确认」。
func TestSubmitToolConfirmationDoesNotHangWhenRunCancelledConcurrently(t *testing.T) {
	for attempt := 0; attempt < 20; attempt++ {
		fakes := newRuntimeFakes()
		fakes.provider.responses = []types.ModelResponse{
			{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
			{ID: "m2", Content: "final"},
		}
		fakes.tool.prepareDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation}
		fakes.tool.confirmedDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusAllowed}
		// 卡住放行后的工具执行，确保取消先于完成生效，运行必定落到取消终态。
		executeBlock := make(chan struct{})
		fakes.tool.executeBlock = executeBlock
		system := newTestRuntime(t, fakes, Config{})
		state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
		if err != nil {
			t.Fatalf("attempt %d: StartRun() error = %v", attempt, err)
		}
		waitStatus(t, system, state.ID, types.RunStatusWaitingConfirmation)

		start := make(chan struct{})
		submitResult := make(chan error, 1)
		cancelResult := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			submitResult <- system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-1", Approved: true})
		}()
		go func() {
			defer wg.Done()
			<-start
			cancelResult <- system.CancelRun(context.Background(), state.ID)
		}()
		close(start)

		select {
		case err := <-submitResult:
			// 竞态下允许明确错误；关键是必须返回，不得永久阻塞。
			if err != nil {
				t.Logf("attempt %d: SubmitToolConfirmation returned error: %v", attempt, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("attempt %d: SubmitToolConfirmation blocked forever", attempt)
		}
		select {
		case err := <-cancelResult:
			if err != nil {
				t.Fatalf("attempt %d: CancelRun() error = %v", attempt, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("attempt %d: CancelRun blocked forever", attempt)
		}
		wg.Wait()
		close(executeBlock)

		final := waitRun(t, system, state.ID)
		if final.Status != types.RunStatusCancelled {
			t.Fatalf("attempt %d: final status = %s reason=%s", attempt, final.Status, final.Reason)
		}
	}
}

// TestSubmitToolConfirmationAcceptedBeforeWaitingState 覆盖 B11：
// 客户端在运行真正进入「等待确认」之前，只要决策已随工具部件对外可见就抢先提交，
// 也必须被受理（按台账路由），而不是以「运行未在等待确认」被误拒。
func TestSubmitToolConfirmationAcceptedBeforeWaitingState(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.prepareDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation}
	fakes.tool.confirmedDecision = types.PermissionDecision{ID: "decision-1", ActionID: "intent-1", ToolName: "file-reader", Status: types.PermissionStatusAllowed}

	// 把主脑卡在「等待确认」的落盘处：此刻决策已对外可见，但主脑尚未进入等待窗口。
	saved := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	fakes.storage.onSaveMessages = func(save types.SessionMessageSave) {
		if save.Status != types.RunStatusWaitingConfirmation {
			return
		}
		once.Do(func() {
			close(saved)
			<-release
		})
	}

	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	select {
	case <-saved:
	case <-time.After(3 * time.Second):
		t.Fatal("run never reached the waiting-confirmation save")
	}

	submitResult := make(chan error, 1)
	go func() {
		submitResult <- system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-1", Approved: true})
	}()
	// 主脑仍被卡在等待窗口之前：提交必须按台账路由并排队，而非立刻以「未在等待」被拒。
	select {
	case err := <-submitResult:
		t.Fatalf("SubmitToolConfirmation() returned before entering wait window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	select {
	case err := <-submitResult:
		if err != nil {
			t.Fatalf("SubmitToolConfirmation() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubmitToolConfirmation blocked forever")
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if fakes.tool.executeCount != 1 {
		t.Fatalf("executeCount = %d", fakes.tool.executeCount)
	}
}

func TestRunPreservesNonErrorToolResultStates(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final"},
	}
	fakes.tool.executeResult = types.ToolResult{ID: "result-cancelled", ActionID: "intent-1", ToolName: "file-reader", Status: types.ToolStatusCancelled, Error: "cancelled by tool", CreatedAt: time.Now().UTC()}
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallID(session.Messages[1], "intent-1")
	if part == nil || part.State != "cancelled" || part.Result == nil || part.Result.Status != types.ToolStatusCancelled {
		t.Fatalf("tool part = %#v", part)
	}
}

func TestRunContinuesWhenToolExecutionReturnsError(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final after tool failure"},
	}
	fakes.tool.executeErr = errors.New("tool process failed")
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallID(session.Messages[1], "intent-1")
	if part == nil || part.State != "error" || part.Result == nil || part.Result.Status != types.ToolStatusFailed || !strings.Contains(part.Result.Error, "tool process failed") {
		t.Fatalf("tool part = %#v", part)
	}
	if got := session.Messages[len(session.Messages)-1].Content; got != "final after tool failure" {
		t.Fatalf("final assistant content = %q", got)
	}
}

func TestAsyncToolAcceptanceDoesNotWaitForExecutionResult(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need async tool", ToolIntents: []types.ToolIntent{{ID: "intent-async", ToolName: "file-reader", InvocationMode: types.ToolInvocationModeAsync, Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "continued before async result"},
	}
	executeBlock := make(chan struct{})
	fakes.tool.executeBlock = executeBlock
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use async tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	waitProviderCallCount(t, fakes.provider, 2, 500*time.Millisecond)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	if got := fakes.provider.callCount(); got != 2 {
		t.Fatalf("model call count = %d, want 2", got)
	}
	session := fakes.storage.lastSession()
	foundAsyncResult := false
	for _, message := range session.Messages {
		if message.Type == types.MessageTypeAsyncToolResult {
			foundAsyncResult = true
		}
	}
	if foundAsyncResult {
		t.Fatalf("async result was flushed before it was ready: %#v", session.Messages)
	}
	if got := session.Messages[len(session.Messages)-1].Content; got != "continued before async result" {
		t.Fatalf("final assistant content = %q", got)
	}

	close(executeBlock)
	fakes.tool.waitExecuteIdle(t)
}

func TestReadyAsyncToolResultStartsNextModelRound(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.hookLibrary = types.HookPromptLibrary{Presets: []types.HookPromptPreset{{ID: "preset-session", Name: "Preset", Messages: []types.HookPromptMessage{{ID: "h-session", Role: types.HookPromptRoleSystem, Position: types.HookPromptPositionSessionTop, Content: "session preset", Order: 0}}}}}
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", CreatedAt: now, UpdatedAt: now, LastActive: now, Messages: []types.Message{}}
	fakes.provider.streamEventsBatches = [][]types.ModelStreamEvent{
		{},
		{},
		{{Type: types.ModelStreamEventContentDelta, Content: "second final", CreatedAt: now}},
	}
	fakes.provider.streamResponses = []types.ModelResponse{
		{ID: "m1", Content: "need async tool", ToolIntents: []types.ToolIntent{{ID: "intent-async", ToolName: "file-reader", InvocationMode: types.ToolInvocationModeAsync, Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "first final"},
		{ID: "m3", Content: "second final"},
	}
	executeBlock := make(chan struct{})
	fakes.tool.executeBlock = executeBlock
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	override := types.ModelCoordinate{Kind: types.ModelCoordinateKindProvider, ProviderID: "anthropic-main", ModelID: "claude-sonnet-4"}

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", SessionID: "session-1", Message: "use async tool", Stream: types.BoolPtr(true), ReasoningEffort: types.ReasoningEffortHigh, ModelOverride: &override, HookPromptMode: types.HookPromptSelectionModePreset, HookPromptPresetID: "preset-session"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	close(executeBlock)
	waitAsyncToolTaskStatus(t, system, types.AsyncToolTaskQuery{RoleID: "developer", SessionID: state.SessionID}, types.AsyncToolTaskStatusCompleted)
	waitProviderCallCount(t, fakes.provider, 3, 2*time.Second)
	session := waitStoredSessionLastContent(t, fakes.storage, "second final")
	if !fakes.provider.lastRequest().Stream {
		t.Fatalf("async continuation did not keep stream request")
	}
	lastRequest := fakes.provider.lastRequest()
	if lastRequest.ReasoningEffort != types.ReasoningEffortHigh || lastRequest.Coordinate.ProviderID != "anthropic-main" || lastRequest.Coordinate.ModelID != "claude-sonnet-4" {
		t.Fatalf("async continuation request = %#v", lastRequest)
	}
	if !strings.Contains(strings.Join(promptMessageContents(lastRequest.Messages), "|"), "session preset") {
		t.Fatalf("async continuation prompt messages = %#v", promptMessageContents(lastRequest.Messages))
	}
	waitStreamDeltaContent(t, events, "second final")
	foundAsyncResult := false
	for _, message := range session.Messages {
		if message.Type == types.MessageTypeAsyncToolResult && message.ToolName == "file-reader" && strings.Contains(message.Content, "tool ok") {
			foundAsyncResult = true
		}
	}
	if !foundAsyncResult {
		t.Fatalf("ready async result was not flushed into session messages: %#v", session.Messages)
	}
}

func TestAsyncToolResultFlushesAfterActiveModelOutput(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need async tool", ToolIntents: []types.ToolIntent{{ID: "intent-async", ToolName: "file-reader", InvocationMode: types.ToolInvocationModeAsync, Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "first final"},
		{ID: "m3", Content: "after async result"},
	}
	executeBlock := make(chan struct{})
	modelBlock := make(chan struct{})
	fakes.tool.executeBlock = executeBlock
	fakes.provider.callBlocks = []chan struct{}{nil, modelBlock}
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use async tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	waitProviderCallCount(t, fakes.provider, 2, 2*time.Second)
	close(executeBlock)
	waitAsyncToolTaskStatus(t, system, types.AsyncToolTaskQuery{RoleID: "developer", SessionID: state.SessionID}, types.AsyncToolTaskStatusSucceeded)
	close(modelBlock)
	waitProviderCallCount(t, fakes.provider, 3, 2*time.Second)
	session := waitStoredSessionLastContent(t, fakes.storage, "after async result")

	foundAsyncResult := false
	var firstFinal types.Message
	var asyncResult types.Message
	var finalReply types.Message
	for _, message := range session.Messages {
		if message.Type == types.MessageTypeAsyncToolResult && strings.Contains(message.Content, "tool ok") {
			foundAsyncResult = true
			asyncResult = message
		}
		if message.Type == "assistant" && message.Content == "first final" {
			firstFinal = message
		}
		if message.Type == "assistant" && message.Content == "after async result" {
			finalReply = message
		}
	}
	if !foundAsyncResult {
		t.Fatalf("async result was not flushed after active model output: %#v", session.Messages)
	}
	if strings.TrimSpace(firstFinal.ID) == "" {
		t.Fatalf("assistant output before async result was overwritten: %#v", session.Messages)
	}
	if finalReply.ParentMessageID != asyncResult.ID {
		t.Fatalf("final reply parent = %q, want async result %q; messages = %#v", finalReply.ParentMessageID, asyncResult.ID, session.Messages)
	}
}

func TestAsyncResultReadyDuringConfirmationWaitDoesNotAbandonToolBatch(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need async tool", ToolIntents: []types.ToolIntent{{ID: "intent-async", ToolName: "file-reader", InvocationMode: types.ToolInvocationModeAsync, Arguments: map[string]any{"path": "async.md"}}}},
		{ID: "m2", Content: "need confirm and ready", ToolIntents: []types.ToolIntent{
			{ID: "intent-confirm", ToolName: "file-reader", Arguments: map[string]any{"path": "confirm.md"}},
			{ID: "intent-ready", ToolName: "file-reader", Arguments: map[string]any{"path": "ready.md"}},
		}},
		{ID: "m3", Content: "final after batch"},
	}
	fakes.tool.prepareDecisions = map[string]types.PermissionDecision{
		"intent-confirm": {ID: "decision-confirm", ActionID: "intent-confirm", ToolName: "file-reader", Status: types.PermissionStatusNeedsConfirmation},
		"intent-ready":   {ID: "decision-ready", ActionID: "intent-ready", ToolName: "file-reader", Status: types.PermissionStatusAllowed},
	}
	fakes.tool.confirmedDecision = types.PermissionDecision{ID: "decision-confirm", ActionID: "intent-confirm", ToolName: "file-reader", Status: types.PermissionStatusAllowed}
	executeBlock := make(chan struct{})
	fakes.tool.executeBlock = executeBlock
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitStatus(t, system, state.ID, types.RunStatusWaitingConfirmation)
	// 放开异步任务，使其恰好在确认等待期间就绪。
	close(executeBlock)
	waitAsyncResultFlushEvent(t, events)
	if err := system.SubmitToolConfirmation(context.Background(), types.ToolConfirmation{DecisionID: "decision-confirm", Approved: true}); err != nil {
		t.Fatalf("SubmitToolConfirmation() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	if asyncResultMessage(session).ID == "" {
		t.Fatalf("async result was not flushed into session: %#v", session.Messages)
	}
	// 同批次里「需确认」与「就绪」的工具都必须落定，不得留下无结果的悬空部件。
	for _, callID := range []string{"intent-confirm", "intent-ready"} {
		part := toolPartByCallIDInSession(session, callID)
		if part == nil || part.State != "completed" || part.Result == nil {
			t.Fatalf("tool part %s = %#v; messages = %#v", callID, part, session.Messages)
		}
	}
	asyncResult := asyncResultMessage(session)
	finalReply := lastAssistantMessage(session)
	if finalReply.Content != "final after batch" {
		t.Fatalf("final content = %q", finalReply.Content)
	}
	if finalReply.ParentMessageID != asyncResult.ID {
		t.Fatalf("final reply parent = %q, want async result %q; messages = %#v", finalReply.ParentMessageID, asyncResult.ID, session.Messages)
	}
}

func TestRuntimeMessageToPromptTranslatesAsyncToolResultAsToolResult(t *testing.T) {
	system, ok := newTestRuntime(t, newRuntimeFakes(), Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	prompt, err := system.runtimeMessageToPrompt(context.Background(), types.Message{ID: "m1", Type: types.MessageTypeAsyncToolResult, ToolName: "file-reader", Content: "以下是异步任务 async-1 的执行结果", CreatedAt: now, UpdatedAt: now}, 0, nil)
	if err != nil {
		t.Fatalf("runtimeMessageToPrompt() error = %v", err)
	}
	if prompt.Role != "user" || !strings.Contains(prompt.Content, "Tool file-reader returned:") || !strings.Contains(prompt.Content, "异步任务 async-1") {
		t.Fatalf("prompt = %#v", prompt)
	}
}

// TestRuntimeMessageToPromptRoutesToolImagesToToolChannel 钉住工具产物图分流：
// 助手消息的附件进入 ToolImages（跟随工具结果），用户消息附件仍走普通 Images。
func TestRuntimeMessageToPromptRoutesToolImagesToToolChannel(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	attachment := types.MessageAttachment{ID: "att-9", Kind: "image", Name: "生成图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-9/image.png", CallID: "call-1"}
	fakes.storage.images[attachment.Path] = "data:image/png;base64,iVBORw0KGgo="
	assistantPrompt, err := system.runtimeMessageToPrompt(context.Background(), types.Message{
		ID: "a1", Type: "assistant", Content: "画好了",
		Parts:       []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "ai-image", Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}}},
		Attachments: []types.MessageAttachment{attachment},
		CreatedAt:   now, UpdatedAt: now,
	}, 0, nil)
	if err != nil {
		t.Fatalf("runtimeMessageToPrompt(assistant) error = %v", err)
	}
	if len(assistantPrompt.Images) != 0 {
		t.Fatalf("assistant prompt must not carry plain images: %#v", assistantPrompt.Images)
	}
	if len(assistantPrompt.ToolImages) != 1 || assistantPrompt.ToolImages[0].CallID != "call-1" || assistantPrompt.ToolImages[0].AttachmentID != "att-9" {
		t.Fatalf("assistant tool images = %#v", assistantPrompt.ToolImages)
	}
	userAttachment := types.MessageAttachment{ID: "att-10", Kind: "image", Name: "素材", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-10/image.png"}
	fakes.storage.images[userAttachment.Path] = "data:image/png;base64,iVBORw0KGgo="
	userPrompt, err := system.runtimeMessageToPrompt(context.Background(), types.Message{
		ID: "u1", Type: "user", Content: "看这个",
		Attachments: []types.MessageAttachment{userAttachment},
		CreatedAt:   now, UpdatedAt: now,
	}, 1, nil)
	if err != nil {
		t.Fatalf("runtimeMessageToPrompt(user) error = %v", err)
	}
	if len(userPrompt.Images) != 1 || len(userPrompt.ToolImages) != 0 {
		t.Fatalf("user prompt images = %#v toolImages = %#v", userPrompt.Images, userPrompt.ToolImages)
	}
}

// TestRuntimeMessageToPromptFailsUnpairedToolImage 钉住配对失败快速暴露：
// 工具产物图配不到工具调用时明确失败，不静默丢弃。
func TestRuntimeMessageToPromptFailsUnpairedToolImage(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	attachment := types.MessageAttachment{ID: "att-9", Kind: "image", Name: "生成图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-9/image.png", CallID: "call-missing"}
	fakes.storage.images[attachment.Path] = "data:image/png;base64,iVBORw0KGgo="
	_, err := system.runtimeMessageToPrompt(context.Background(), types.Message{
		ID: "a1", Type: "assistant", Content: "画好了",
		Parts:       []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "ai-image", Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}}},
		Attachments: []types.MessageAttachment{attachment},
		CreatedAt:   now, UpdatedAt: now,
	}, 0, nil)
	if err == nil {
		t.Fatal("unpaired tool image must fail")
	}
}

// TestConversationImagePlanAppliesBothBudgets 钉住图片预算叠加逻辑：
// 历史预算决定保留张数（超出占位并注明 ID），原图预算决定保留者中
// 最近的若干张用原图，其余用小副本。
func TestConversationImagePlanAppliesBothBudgets(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	fakes.storage.conversationImage = types.ConversationImageConfig{MultiVersionEnabled: true, OriginalBudgetEnabled: true, OriginalBudgetCount: 2, HistoryBudgetEnabled: true, HistoryBudgetCount: 3}
	messages := []types.Message{}
	for index := 0; index < 5; index++ {
		id := "att-" + string(rune('a'+index))
		messages = append(messages, types.Message{ID: "m" + id, Type: "user", Attachments: []types.MessageAttachment{{ID: id, Kind: "image", Name: "图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/" + id + "/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/" + id + "/preview.jpg"}}})
	}
	plan, err := system.buildConversationImagePlan(context.Background(), messages)
	if err != nil {
		t.Fatalf("buildConversationImagePlan() error = %v", err)
	}
	if decision := plan.decisionFor(0, 0); decision.Placeholder != "此图片超出此会话的图片预算上限，图片 ID：att-a" || decision.UsePreview {
		t.Fatalf("oldest image decision = %#v", decision)
	}
	if decision := plan.decisionFor(1, 0); decision.Placeholder != "此图片超出此会话的图片预算上限，图片 ID：att-b" || decision.UsePreview {
		t.Fatalf("second oldest image decision = %#v", decision)
	}
	if decision := plan.decisionFor(2, 0); decision.Placeholder != "" || !decision.UsePreview {
		t.Fatalf("third image is kept but outside original budget, decision = %#v", decision)
	}
	if decision := plan.decisionFor(3, 0); decision.Placeholder != "" || decision.UsePreview {
		t.Fatalf("fourth image is within original budget, decision = %#v", decision)
	}
	if decision := plan.decisionFor(4, 0); decision.Placeholder != "" || decision.UsePreview {
		t.Fatalf("newest image must be sent as original, decision = %#v", decision)
	}
}

// TestConversationImagePlanDisabledSwitches 钉住开关语义：
// 多版本存图关闭时全部原图、预算不生效；预算单项关闭时对应限制不生效。
func TestConversationImagePlanDisabledSwitches(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	messages := []types.Message{}
	for index := 0; index < 8; index++ {
		id := "att-" + string(rune('a'+index))
		messages = append(messages, types.Message{ID: "m" + id, Type: "user", Attachments: []types.MessageAttachment{{ID: id, Kind: "image", Name: "图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/" + id + "/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/" + id + "/preview.jpg"}}})
	}

	fakes.storage.conversationImage = types.ConversationImageConfig{MultiVersionEnabled: false}
	plan, err := system.buildConversationImagePlan(context.Background(), messages)
	if err != nil {
		t.Fatalf("buildConversationImagePlan() error = %v", err)
	}
	for index := 0; index < len(messages); index++ {
		if decision := plan.decisionFor(index, 0); decision.Placeholder != "" || decision.UsePreview {
			t.Fatalf("multi-version disabled must send originals, index %d decision = %#v", index, decision)
		}
	}

	fakes.storage.conversationImage = types.ConversationImageConfig{MultiVersionEnabled: true, OriginalBudgetEnabled: false, OriginalBudgetCount: 2, HistoryBudgetEnabled: true, HistoryBudgetCount: 6}
	plan, err = system.buildConversationImagePlan(context.Background(), messages)
	if err != nil {
		t.Fatalf("buildConversationImagePlan() error = %v", err)
	}
	if decision := plan.decisionFor(0, 0); decision.Placeholder == "" {
		t.Fatalf("history budget must still apply when original budget disabled, decision = %#v", decision)
	}
	if decision := plan.decisionFor(7, 0); !decision.UsePreview {
		t.Fatalf("original budget disabled must send previews, decision = %#v", decision)
	}
}

// TestConversationImagePlanCoversToolImages 钉住预算覆盖范围：
// 工具产物图与用户图片统一计数，超出预算的工具图同样以占位替代。
func TestConversationImagePlanCoversToolImages(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	fakes.storage.conversationImage = types.ConversationImageConfig{MultiVersionEnabled: true, OriginalBudgetEnabled: false, OriginalBudgetCount: 2, HistoryBudgetEnabled: true, HistoryBudgetCount: 2}
	attachment := func(id string) types.MessageAttachment {
		return types.MessageAttachment{ID: id, Kind: "image", Name: "图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/" + id + "/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/" + id + "/preview.jpg"}
	}
	messages := []types.Message{
		{ID: "u1", Type: "user", Attachments: []types.MessageAttachment{attachment("att-old")}},
		{ID: "a1", Type: "assistant", Content: "画好了", Parts: []types.MessagePart{{Type: "tool", CallID: "call-1", ToolName: "ai-image", Result: &types.ToolPartResult{Status: types.ToolStatusSuccess, Content: "ok"}}}, Attachments: []types.MessageAttachment{{ID: "att-tool", Kind: "image", Name: "生成图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-tool/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/att-tool/preview.jpg", CallID: "call-1"}}},
		{ID: "u2", Type: "user", Attachments: []types.MessageAttachment{attachment("att-new")}},
	}
	plan, err := system.buildConversationImagePlan(context.Background(), messages)
	if err != nil {
		t.Fatalf("buildConversationImagePlan() error = %v", err)
	}
	if decision := plan.decisionFor(0, 0); decision.Placeholder != "此图片超出此会话的图片预算上限，图片 ID：att-old" {
		t.Fatalf("old user image decision = %#v", decision)
	}
	if decision := plan.decisionFor(1, 0); decision.Placeholder != "" || !decision.UsePreview {
		t.Fatalf("tool image within budget must be sent as preview, decision = %#v", decision)
	}
	if decision := plan.decisionFor(2, 0); decision.Placeholder != "" || !decision.UsePreview {
		t.Fatalf("newest user image decision = %#v", decision)
	}
}

// TestModelMessagesApplyConversationImageBudget 钉住端到端组装：
// 超预算图片在提示词消息上只留占位文字，不发图片本体。
func TestModelMessagesApplyConversationImageBudget(t *testing.T) {
	fakes := newRuntimeFakes()
	system, ok := newTestRuntime(t, fakes, Config{}).(*system)
	if !ok {
		t.Fatalf("runtime system has unexpected type")
	}
	fakes.storage.conversationImage = types.ConversationImageConfig{MultiVersionEnabled: true, OriginalBudgetEnabled: false, OriginalBudgetCount: 1, HistoryBudgetEnabled: true, HistoryBudgetCount: 1}
	oldAttachment := types.MessageAttachment{ID: "att-old", Kind: "image", Name: "旧图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-old/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/att-old/preview.jpg"}
	newAttachment := types.MessageAttachment{ID: "att-new", Kind: "image", Name: "新图", Mime: "image/png", Path: "sessions/roles/developer/session-1/attachments/att-new/image.png", PreviewPath: "sessions/roles/developer/session-1/attachments/att-new/preview.jpg"}
	fakes.storage.images[oldAttachment.PreviewPath] = "data:image/jpeg;base64,b2xk"
	fakes.storage.images[newAttachment.PreviewPath] = "data:image/jpeg;base64,bmV3"
	record := &runRecord{runID: "run-1"}
	roleContext := types.RoleContext{Messages: []types.Message{
		{ID: "u1", Type: "user", Content: "旧图", Attachments: []types.MessageAttachment{oldAttachment}},
		{ID: "u2", Type: "user", Content: "新图", Attachments: []types.MessageAttachment{newAttachment}},
	}}
	messages, err := system.modelMessages(context.Background(), record, roleContext)
	if err != nil {
		t.Fatalf("modelMessages() error = %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages = %#v", messages)
	}
	if len(messages[0].Images) != 1 || messages[0].Images[0].Placeholder != "此图片超出此会话的图片预算上限，图片 ID：att-old" || messages[0].Images[0].DataURL != "" {
		t.Fatalf("old image prompt = %#v", messages[0].Images)
	}
	if len(messages[1].Images) != 1 || messages[1].Images[0].Placeholder != "" || messages[1].Images[0].DataURL != "data:image/jpeg;base64,bmV3" {
		t.Fatalf("new image prompt = %#v", messages[1].Images)
	}
}

func TestListAsyncToolTasksDoesNotRecoverLiveTaskAsFailed(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need async tool", ToolIntents: []types.ToolIntent{{ID: "intent-async", ToolName: "file-reader", InvocationMode: types.ToolInvocationModeAsync, Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final after async tool"},
	}
	fakes.tool.executeDelay = 200 * time.Millisecond
	system := newTestRuntime(t, fakes, Config{})

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use async tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	tasks, err := system.ListAsyncToolTasks(context.Background(), types.AsyncToolTaskQuery{RoleID: "developer", SessionID: state.SessionID})
	if err != nil {
		t.Fatalf("ListAsyncToolTasks() error = %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks = %#v", tasks)
	}
	if tasks[0].Status == types.AsyncToolTaskStatusFailed || !tasks[0].FinishedAt.IsZero() {
		t.Fatalf("live task was recovered as failed: %#v", tasks[0])
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
}

// TestListAsyncToolTasksDoesNotMutateSession 钉住约束 9：读取只读快照。
// 列表查询遇到已就绪的异步任务，不得回灌消息、不得落盘。
func TestListAsyncToolTasksDoesNotMutateSession(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:         "session-1",
		RoleID:     "developer",
		Title:      "Existing",
		Status:     string(types.RunStatusCompleted),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
		Messages:   []types.Message{{ID: "u1", Type: "user", Content: "before", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
		AsyncToolTasks: []types.AsyncToolTask{{
			ID:          "async-1",
			RoleID:      "developer",
			SessionID:   "session-1",
			TaskName:    "file-reader",
			ToolName:    "file-reader",
			Status:      types.AsyncToolTaskStatusSucceeded,
			SubmittedAt: now,
			FinishedAt:  now,
			Result:      &types.ToolResult{ID: "result-1", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "ready", CreatedAt: now},
		}},
	}
	runtime := newTestRuntime(t, fakes, Config{}).(*system)
	// 启动恢复已处理落盘任务；这里再放一条运行期就绪任务，验证列表只读。
	runtime.upsertRuntimeAsyncToolTask(types.AsyncToolTask{ID: "async-live", RoleID: "developer", SessionID: "session-1", ToolName: "file-reader", Status: types.AsyncToolTaskStatusSucceeded, Result: &types.ToolResult{ID: "result-live", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "ready", CreatedAt: now}})
	beforeCount := fakes.storage.messageSaveCount
	beforeMessages := len(fakes.storage.sessions["developer/session-1"].Messages)
	tasks, err := runtime.ListAsyncToolTasks(context.Background(), types.AsyncToolTaskQuery{RoleID: "developer", SessionID: "session-1"})
	if err != nil {
		t.Fatalf("ListAsyncToolTasks() error = %v", err)
	}
	found := false
	for _, task := range tasks {
		if task.ID == "async-live" {
			found = true
		}
	}
	if !found {
		t.Fatalf("runtime task not listed: %#v", tasks)
	}
	if fakes.storage.messageSaveCount != beforeCount {
		t.Fatalf("list wrote to storage: before=%d after=%d", beforeCount, fakes.storage.messageSaveCount)
	}
	if after := len(fakes.storage.sessions["developer/session-1"].Messages); after != beforeMessages {
		t.Fatalf("list mutated session messages: before=%d after=%d", beforeMessages, after)
	}
}

// TestAsyncToolExecutionGoroutineDoesNotWriteSession 钉住约束 1/2/7：
// 后台执行协程只做真实执行与运行期登记，绝不落盘会话；落盘由所属运行完成。
func TestAsyncToolExecutionGoroutineDoesNotWriteSession(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", Status: string(types.RunStatusRunning), CreatedAt: now, UpdatedAt: now, LastActive: now, Messages: []types.Message{}}
	system := newTestRuntime(t, fakes, Config{}).(*system)
	task := types.AsyncToolTask{ID: "async-1", RunID: "run-1", RoleID: "developer", SessionID: "session-1", ToolName: "file-reader", Status: types.AsyncToolTaskStatusPending, Plan: types.ToolRunPlan{Action: types.ToolAction{ID: "intent-1", ToolName: "file-reader"}}}
	before := fakes.storage.messageSaveCount
	system.executeAsyncToolTask(task)
	if fakes.storage.messageSaveCount != before {
		t.Fatalf("execution goroutine wrote session: before=%d after=%d", before, fakes.storage.messageSaveCount)
	}
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.AsyncToolTasks) != 0 {
		t.Fatalf("execution goroutine persisted task: %#v", session.AsyncToolTasks)
	}
	runtimeTasks := system.runtimeAsyncToolTasks(types.AsyncToolTaskQuery{RoleID: "developer", SessionID: "session-1"})
	if len(runtimeTasks) != 1 || runtimeTasks[0].Status != types.AsyncToolTaskStatusSucceeded {
		t.Fatalf("runtime task was not registered: %#v", runtimeTasks)
	}
}

// TestCancelRunPublishesSingleTerminalEvent 钉住约束 5：
// 停止接口只发信号，终态通知由运行自己发一次，不重复。
func TestCancelRunPublishesSingleTerminalEvent(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	// 模型调用被阻塞，运行保持进行中；停止信号应让运行自己收尾。
	if err := system.CancelRun(context.Background(), state.ID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCancelled {
		t.Fatalf("status = %s", final.Status)
	}
	close(fakes.provider.block)
	// 排空订阅：终态事件必须恰好一次。
	cancelledEvents := 0
	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case event := <-events:
			if event.RunID == state.ID && event.Type == "run_cancelled" {
				cancelledEvents++
			}
		case <-deadline:
			if cancelledEvents != 1 {
				t.Fatalf("run_cancelled events = %d, want 1", cancelledEvents)
			}
			return
		}
	}
}

func TestNewSystemRecoversReadyAsyncToolTaskIntoSession(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:         "session-1",
		RoleID:     "developer",
		Title:      "Existing",
		Status:     string(types.RunStatusCompleted),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
		Messages:   []types.Message{{ID: "u1", Type: "user", Content: "before", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
		AsyncToolTasks: []types.AsyncToolTask{{
			ID:          "async-1",
			RoleID:      "developer",
			SessionID:   "session-1",
			TaskName:    "file-reader",
			ToolName:    "file-reader",
			Status:      types.AsyncToolTaskStatusSucceeded,
			SubmittedAt: now,
			FinishedAt:  now,
			Result:      &types.ToolResult{ID: "result-1", ToolName: "file-reader", Status: types.ToolStatusSuccess, Content: "recovered result", CreatedAt: now},
		}},
	}

	_ = newTestRuntime(t, fakes, Config{})
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 2 || session.Messages[1].Type != types.MessageTypeAsyncToolResult || !strings.Contains(session.Messages[1].Content, `<eucli-box-async-tool-result task-id="async-1"`) || !strings.Contains(session.Messages[1].Content, "recovered result") {
		t.Fatalf("recovered messages = %#v", session.Messages)
	}
	if len(session.AsyncToolTasks) != 1 || session.AsyncToolTasks[0].Status != types.AsyncToolTaskStatusCompleted || session.AsyncToolTasks[0].CompletedAt.IsZero() {
		t.Fatalf("recovered task = %#v", session.AsyncToolTasks)
	}
}

func TestNewSystemMarksLostRunningAsyncToolTaskFailedAndBackfills(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{
		ID:         "session-1",
		RoleID:     "developer",
		Title:      "Existing",
		Status:     string(types.RunStatusRunning),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
		Messages:   []types.Message{{ID: "u1", Type: "user", Content: "before", BranchID: defaultRuntimeBranchID, CreatedAt: now, UpdatedAt: now}},
		AsyncToolTasks: []types.AsyncToolTask{{
			ID:          "async-1",
			RoleID:      "developer",
			SessionID:   "session-1",
			TaskName:    "file-reader",
			ToolName:    "file-reader",
			Status:      types.AsyncToolTaskStatusRunning,
			SubmittedAt: now,
			StartedAt:   now,
		}},
	}

	_ = newTestRuntime(t, fakes, Config{})
	session := fakes.storage.sessions["developer/session-1"]
	if len(session.Messages) != 2 || session.Messages[1].Type != types.MessageTypeAsyncToolResult || !strings.Contains(session.Messages[1].Content, `status="failed"`) || !strings.Contains(session.Messages[1].Content, "background task process ended") {
		t.Fatalf("recovered messages = %#v", session.Messages)
	}
	if len(session.AsyncToolTasks) != 1 || session.AsyncToolTasks[0].Status != types.AsyncToolTaskStatusCompleted || session.AsyncToolTasks[0].Result == nil || session.AsyncToolTasks[0].Result.Status != types.ToolStatusFailed {
		t.Fatalf("recovered task = %#v", session.AsyncToolTasks)
	}
}

func TestRunCancellationDuringToolExecutionDoesNotRecordToolFailure(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "should not continue after cancellation"},
	}
	fakes.tool.executeDelay = time.Second
	fakes.tool.executeCancelResult = types.ToolResult{ID: "result-after-cancel", Status: types.ToolStatusFailed, Error: "tool observed cancellation", CreatedAt: time.Now().UTC()}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.tool.waitExecuteCount(t, 1)
	if err := system.CancelRun(context.Background(), state.ID); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCancelled {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := waitStoredSessionStatus(t, fakes.storage, types.RunStatusCancelled)
	part := toolPartByCallID(session.Messages[1], "intent-1")
	if part == nil {
		t.Fatalf("tool part was not recorded: %#v", session.Messages)
	}
	if part.State != "cancelled" || part.Result == nil || part.Result.Status != types.ToolStatusCancelled {
		t.Fatalf("cancelled run did not settle tool part: %#v", part)
	}
	if part.Result.Status == types.ToolStatusFailed || part.State == "error" {
		t.Fatalf("cancelled run recorded tool failure: %#v", part)
	}
	waitCancelledToolPartUpdate(t, events, state.ID, "intent-1")
	if got := fakes.provider.callCount(); got != 1 {
		t.Fatalf("model call count = %d", got)
	}
}

func waitCancelledToolPartUpdate(t *testing.T, events <-chan types.RunEvent, runID string, callID string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.RunID != runID || event.Type != "assistant_message_update" {
				continue
			}
			payload, ok := event.Payload.(types.RunAssistantMessageUpdate)
			if !ok || payload.Status != types.RunStatusCancelled {
				continue
			}
			part := toolPartByCallID(payload.Message, callID)
			if part != nil && part.State == "cancelled" && part.Result != nil && part.Result.Status == types.ToolStatusCancelled {
				return
			}
		case <-deadline:
			t.Fatalf("cancelled assistant message update did not settle tool part")
		}
	}
}

func TestRunContinuesWhenToolPrepareReturnsError(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{
		{ID: "m1", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}},
		{ID: "m2", Content: "final after prepare failure"},
	}
	fakes.tool.prepareErr = errors.New("tool executable missing")
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tool"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("status = %s reason=%s", final.Status, final.Reason)
	}
	session := fakes.storage.lastSession()
	part := toolPartByCallID(session.Messages[1], "intent-1")
	if part == nil || part.State != "error" || part.Result == nil || part.Result.Status != types.ToolStatusFailed || !strings.Contains(part.Result.Error, "tool executable missing") {
		t.Fatalf("tool part = %#v", part)
	}
	if got := session.Messages[len(session.Messages)-1].Content; got != "final after prepare failure" {
		t.Fatalf("final assistant content = %q", got)
	}
}

func toolPartByCallID(message types.Message, callID string) *types.MessagePart {
	for index := range message.Parts {
		if message.Parts[index].Type == "tool" && message.Parts[index].CallID == callID {
			return &message.Parts[index]
		}
	}
	return nil
}

func toolPartsByCallID(message types.Message, callID string) []*types.MessagePart {
	parts := []*types.MessagePart{}
	for index := range message.Parts {
		if message.Parts[index].Type == "tool" && message.Parts[index].CallID == callID {
			parts = append(parts, &message.Parts[index])
		}
	}
	return parts
}

func reasoningPartByType(message types.Message) *types.MessagePart {
	for index := range message.Parts {
		if message.Parts[index].Type == "reasoning" {
			return &message.Parts[index]
		}
	}
	return nil
}

func textPartByType(message types.Message) *types.MessagePart {
	for index := range message.Parts {
		if message.Parts[index].Type == "text" {
			return &message.Parts[index]
		}
	}
	return nil
}

func completedToolPartCount(message types.Message) int {
	count := 0
	for _, part := range message.Parts {
		if part.Type == "tool" && part.State == "completed" && part.Result != nil {
			count++
		}
	}
	return count
}

func toolPartByCallIDInSession(session types.Session, callID string) *types.MessagePart {
	for _, message := range session.Messages {
		if part := toolPartByCallID(message, callID); part != nil {
			return part
		}
	}
	return nil
}

func asyncResultMessage(session types.Session) types.Message {
	for _, message := range session.Messages {
		if message.Type == types.MessageTypeAsyncToolResult {
			return message
		}
	}
	return types.Message{}
}

func userMessageInSession(session types.Session) types.Message {
	for _, message := range session.Messages {
		if message.Type == "user" {
			return message
		}
	}
	return types.Message{}
}

func lastAssistantMessage(session types.Session) types.Message {
	for index := len(session.Messages) - 1; index >= 0; index-- {
		if session.Messages[index].Type == "assistant" {
			return session.Messages[index]
		}
	}
	return types.Message{}
}

func waitAsyncResultFlushEvent(t *testing.T, events <-chan types.RunEvent) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Type != "run_message_update" {
				continue
			}
			payload, ok := event.Payload.(types.RunAssistantMessageUpdate)
			if ok && payload.Message.Type == types.MessageTypeAsyncToolResult {
				return
			}
		case <-deadline:
			t.Fatalf("async result flush event was not published")
		}
	}
}

func TestRunContinuesAcrossManyToolRounds(t *testing.T) {
	fakes := newRuntimeFakes()
	const rounds = 10
	for index := 0; index < rounds; index++ {
		intentID := "intent-" + string(rune('a'+index))
		fakes.provider.responses = append(fakes.provider.responses, types.ModelResponse{ID: "m-tool", Content: "need tool", ToolIntents: []types.ToolIntent{{ID: intentID, ToolName: "file-reader", Arguments: map[string]any{"path": "README.md"}}}})
	}
	fakes.provider.responses = append(fakes.provider.responses, types.ModelResponse{ID: "m-final", Content: "final"})
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "use tools"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final = %#v", final)
	}
	if fakes.tool.executeCount != rounds {
		t.Fatalf("executeCount = %d, want %d", fakes.tool.executeCount, rounds)
	}
}

func TestRunFailureStoresAssistantErrorWithoutFailureMessage(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.err = apperrors.WrapWithDetails("model-provider-system", "provider.service_failed", "upstream says no", nil, map[string]any{"body": `{"error":{"message":"upstream says no"}}`})
	system := newTestRuntime(t, fakes, Config{})
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || final.Error == nil || final.Error.Message != "failed to complete model request" || final.Error.Cause == nil || final.Error.Cause.Message != "upstream says no" {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	if len(session.Messages) != 2 {
		t.Fatalf("messages = %#v", session.Messages)
	}
	if session.Messages[1].Type != "assistant" || session.Messages[1].Error == nil || session.Messages[1].Error.Message != "failed to complete model request" || session.Messages[1].Error.Cause == nil || session.Messages[1].Error.Cause.Message != "upstream says no" {
		t.Fatalf("assistant error = %#v", session.Messages[1])
	}
	for _, message := range session.Messages {
		if message.Type == "failure" {
			t.Fatalf("failure message should not be appended: %#v", session.Messages)
		}
	}
}

func TestRunFailsWhenOwnedInputMessageIsExternallyEdited(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	if state.InputMessageID == "" {
		t.Fatalf("input message id is empty: %#v", state)
	}
	fakes.storage.updateMessageContent(t, "developer", state.SessionID, state.InputMessageID, "user edited")
	close(fakes.provider.block)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || !strings.Contains(final.Reason, "message was changed or deleted") {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.lastSession()
	if session.Status != string(types.RunStatusFailed) {
		t.Fatalf("session status after conflict = %q", session.Status)
	}
	if len(session.Messages) != 1 || session.Messages[0].Content != "user edited" {
		t.Fatalf("session messages after conflict = %#v", session.Messages)
	}
	assertNoAssistantUpdateBeforeRunFailed(t, events, state.ID)
}

func TestRunFailsWhenDependencyMessageIsExternallyEdited(t *testing.T) {
	fakes := newRuntimeFakes()
	now := time.Now().UTC()
	fakes.storage.sessions["developer/session-1"] = types.Session{ID: "session-1", RoleID: "developer", Title: "Existing", Status: string(types.RunStatusCompleted), CreatedAt: now, UpdatedAt: now, LastActive: now, Messages: []types.Message{{ID: "u1", Type: "user", Content: "question", BranchID: "main", CreatedAt: now, UpdatedAt: now}}}
	fakes.provider.block = make(chan struct{})
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), SessionID: "session-1", UserMessageID: "u1"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	fakes.storage.updateMessageContent(t, "developer", "session-1", "u1", "edited question")
	close(fakes.provider.block)
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || !strings.Contains(final.Reason, "message was changed or deleted") {
		t.Fatalf("final = %#v", final)
	}
	session := fakes.storage.sessions["developer/session-1"]
	if session.Status != string(types.RunStatusFailed) {
		t.Fatalf("session status after conflict = %q", session.Status)
	}
	if len(session.Messages) != 1 || session.Messages[0].Content != "edited question" {
		t.Fatalf("session messages after conflict = %#v", session.Messages)
	}
	assertNoAssistantUpdateBeforeRunFailed(t, events, state.ID)
}

func TestRunPanicFallsToFailedAndNotifies(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.panicValue = "boom"
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	// 主脑协程在模型调用处崩溃；兜底必须让它按既有失败收口路径落定，绝不留在「运行中」。
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusFailed || !strings.Contains(final.Reason, "panicked") {
		t.Fatalf("final = %#v", final)
	}
	failedEvents := 0
	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case event := <-events:
			if event.RunID == state.ID && event.Type == "run_failed" {
				failedEvents++
			}
		case <-deadline:
			if failedEvents != 1 {
				t.Fatalf("run_failed events = %d, want 1", failedEvents)
			}
			return
		}
	}
}

// TestRunPanicDuringTerminalWrapUpPublishesSingleConsistentTerminalEvent 钉住 B12：
// 终态收尾途中崩溃（panic）后，顶层兜底重入收口时不得发出第二条矛盾的终态事件；
// 同一条运行最终恰好发一条终态事件，且事件类型与最终落定状态一致。
func TestRunPanicDuringTerminalWrapUpPublishesSingleConsistentTerminalEvent(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "hello"}}
	// 终态收尾的会话落盘处崩溃：此时终态已被认领落定，收尾尚未返回。
	fakes.storage.onSaveMessages = func(save types.SessionMessageSave) {
		if save.Status == types.RunStatusCompleted {
			panic("boom during terminal wrap-up")
		}
	}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()
	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s, want completed", final.Status)
	}
	// 排空订阅：终态事件必须恰好一次，且与最终落定状态一致；兜底重入不得补发第二条。
	terminalEvents := []string{}
	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case event := <-events:
			if event.RunID == state.ID && isTerminalRunEvent(event.Type) {
				terminalEvents = append(terminalEvents, event.Type)
			}
		case <-deadline:
			if len(terminalEvents) != 1 || terminalEvents[0] != "run_completed" {
				t.Fatalf("terminal events = %v, want [run_completed]", terminalEvents)
			}
			return
		}
	}
}

func isTerminalRunEvent(eventType string) bool {
	switch eventType {
	case "run_completed", "run_cancelled", "run_failed":
		return true
	default:
		return false
	}
}

func assertNoAssistantUpdateBeforeRunFailed(t *testing.T, events <-chan types.RunEvent, runID string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.RunID != runID {
				continue
			}
			if event.Type == "assistant_message_update" {
				t.Fatalf("assistant update published for unsaved conflict message: %#v", event.Payload)
			}
			if event.Type == "run_failed" {
				return
			}
		case <-deadline:
			t.Fatalf("run_failed event was not published for %s", runID)
		}
	}
}

func newTestRuntime(t *testing.T, fakes *runtimeFakes, config Config) System {
	t.Helper()
	system, err := NewSystem(config, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	return system
}

func TestNewSystemToleratesAsyncRecoveryFailure(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.storage.listRolesErr = errors.New("角色数据损坏")
	system, err := NewSystem(Config{}, fakes.storage, fakes.roles, fakes.provider, fakes.tool, fakes.placeholders)
	if err != nil {
		t.Fatalf("NewSystem() error = %v, want nil（恢复失败不阻断启动）", err)
	}
	if system == nil {
		t.Fatal("NewSystem() = nil")
	}
}

func waitRun(t *testing.T, system System, runID string) types.RunState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state, err := system.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("GetRun() error = %v", err)
		}
		if state.Status == types.RunStatusCompleted || state.Status == types.RunStatusFailed || state.Status == types.RunStatusCancelled {
			return state
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, _ := system.GetRun(context.Background(), runID)
	t.Fatalf("run did not finish, last state = %#v", state)
	return types.RunState{}
}

func waitStatus(t *testing.T, system System, runID string, status types.RunStatus) types.RunState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state, err := system.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("GetRun() error = %v", err)
		}
		if state.Status == status {
			return state
		}
		if state.Status == types.RunStatusFailed || state.Status == types.RunStatusCancelled || state.Status == types.RunStatusCompleted {
			t.Fatalf("run reached terminal state before %s: %#v", status, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("run did not reach status %s", status)
	return types.RunState{}
}

func waitAsyncToolTaskStatus(t *testing.T, system System, query types.AsyncToolTaskQuery, status types.AsyncToolTaskStatus) types.AsyncToolTask {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tasks, err := system.ListAsyncToolTasks(context.Background(), query)
		if err != nil {
			t.Fatalf("ListAsyncToolTasks() error = %v", err)
		}
		for _, task := range tasks {
			if task.Status == status {
				return task
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("async tool task did not reach status %s", status)
	return types.AsyncToolTask{}
}

func waitRunRetrying(t *testing.T, events <-chan types.RunEvent, runID string) types.RunState {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.RunID != runID || event.Type != "run_retrying" {
				continue
			}
			payload, ok := event.Payload.(types.RunState)
			if !ok {
				t.Fatalf("run_retrying payload = %#v", event.Payload)
			}
			return payload
		case <-deadline:
			t.Fatalf("run_retrying event was not published for %s", runID)
		}
	}
}

func retryableProviderServiceError(message string, retryAfterMs string) error {
	return apperrors.WrapWithDetails("model-provider-system", "provider.service_failed", message, nil, map[string]any{"statusCode": 429, "headers": map[string][]string{"retry-after-ms": []string{retryAfterMs}}})
}

func waitStoredSessionStatus(t *testing.T, storage *fakeRuntimeStorage, status types.RunStatus) types.Session {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		session := storage.lastSession()
		if session.Status == string(status) {
			return session
		}
		time.Sleep(10 * time.Millisecond)
	}
	session := storage.lastSession()
	t.Fatalf("stored session did not reach status %s, last session = %#v", status, session)
	return types.Session{}
}

func waitStoredSessionLastContent(t *testing.T, storage *fakeRuntimeStorage, content string) types.Session {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		session := storage.lastSession()
		if len(session.Messages) > 0 && session.Messages[len(session.Messages)-1].Content == content {
			return session
		}
		time.Sleep(10 * time.Millisecond)
	}
	session := storage.lastSession()
	t.Fatalf("stored session last content did not reach %q, last session = %#v", content, session)
	return types.Session{}
}

func TestSlowSubscriberReceivesAllContentWithoutLoss(t *testing.T) {
	fakes := newRuntimeFakes()
	events := []types.ModelStreamEvent{}
	for _, ch := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		events = append(events, types.ModelStreamEvent{Type: types.ModelStreamEventContentDelta, ContentDelta: ch, Content: strings.Repeat(ch, 1), CreatedAt: time.Now().UTC()})
	}
	// 让每段增量都有不同累计内容，确保增量事件真实产生。
	accumulated := ""
	for index := range events {
		accumulated += events[index].ContentDelta
		events[index].Content = accumulated
	}
	fakes.provider.streamEvents = events
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-slow", Content: accumulated}
	system := newTestRuntime(t, fakes, Config{})
	sub, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hello", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	final := waitRun(t, system, state.ID)
	if final.Status != types.RunStatusCompleted {
		t.Fatalf("final status = %s", final.Status)
	}

	// 订阅者故意不读，直到运行结束；投递缓冲必须靠合并保住全部内容。
	got := ""
	deadline := time.After(2 * time.Second)
	for got != accumulated {
		select {
		case event, ok := <-sub:
			if !ok {
				t.Fatalf("subscriber channel closed early, got %q", got)
			}
			if event.Type != "assistant_message_delta" {
				continue
			}
			delta, ok := event.Payload.(types.RunMessageDelta)
			if !ok {
				continue
			}
			if delta.ContentReset {
				got = delta.ContentDelta
			} else {
				got += delta.ContentDelta
			}
		case <-deadline:
			t.Fatalf("slow subscriber content = %q want %q", got, accumulated)
		}
	}
}

func TestAssistantDeltaCarriesOnlyNewChanges(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.streamEvents = []types.ModelStreamEvent{
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "he", Content: "he", CreatedAt: time.Now().UTC()},
		{Type: types.ModelStreamEventContentDelta, ContentDelta: "llo", Content: "hello", CreatedAt: time.Now().UTC()},
	}
	fakes.provider.streamResponse = types.ModelResponse{ID: "stream-delta", Content: "hello"}
	system := newTestRuntime(t, fakes, Config{})
	sub, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Message: "hi", Stream: types.BoolPtr(true)})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitRun(t, system, state.ID)

	// 纯追加流式：增量拼接即全文，且不得要求整体替换（替换才是全量快照的标志）。
	accumulated := ""
	resetSeen := false
	deadline := time.After(2 * time.Second)
	for accumulated != "hello" {
		select {
		case event := <-sub:
			if event.Type != "assistant_message_delta" {
				continue
			}
			delta, ok := event.Payload.(types.RunMessageDelta)
			if !ok {
				continue
			}
			if delta.ContentReset {
				resetSeen = true
			}
			accumulated += delta.ContentDelta
		case <-deadline:
			t.Fatalf("accumulated = %q", accumulated)
		}
	}
	if resetSeen {
		t.Fatalf("pure append stream must not signal content reset")
	}
}

func waitStreamDeltaContent(t *testing.T, events <-chan types.RunEvent, content string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	accumulated := ""
	for {
		select {
		case event := <-events:
			if event.Type != "assistant_message_delta" {
				continue
			}
			payload, ok := event.Payload.(types.RunMessageDelta)
			if ok && payload.ContentDelta != "" {
				if payload.ContentReset {
					accumulated = payload.ContentDelta
				} else {
					accumulated += payload.ContentDelta
				}
			}
			if accumulated == content {
				return
			}
		case <-deadline:
			t.Fatalf("stream delta content did not reach %q (got %q)", content, accumulated)
		}
	}
}

func assertPromptMessageIDs(t *testing.T, got []string, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("prompt ids = %#v want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("prompt ids = %#v want %#v", got, want)
		}
	}
}

type runtimeFakes struct {
	storage      *fakeRuntimeStorage
	roles        *fakeRuntimeRoles
	provider     *fakeRuntimeProvider
	tool         *fakeRuntimeTools
	placeholders *fakeRuntimePlaceholders
}

func newRuntimeFakes() *runtimeFakes {
	return &runtimeFakes{storage: newFakeRuntimeStorage(), roles: &fakeRuntimeRoles{}, provider: &fakeRuntimeProvider{}, tool: newFakeRuntimeTools(), placeholders: &fakeRuntimePlaceholders{}}
}

type fakeRuntimeStorage struct {
	mu                sync.Mutex
	sessions          map[string]types.Session
	workspaces        map[string]types.Workspace
	images            map[string]string
	hookLibrary       types.HookPromptLibrary
	compressionConfig types.ContextCompressionConfig
	conversationImage types.ConversationImageConfig
	toolAutoAsync        types.ToolAutoAsyncConfig
	toolAutoAsyncErr     error
	toolParallelLimit    types.ToolParallelLimitConfig
	toolParallelLimitSet bool
	toolParallelLimitErr error
	listRolesErr      error
	messageSaveCount  int
	saveMessagesErr   error
	onSaveMessages    func(types.SessionMessageSave)
}

func newFakeRuntimeStorage() *fakeRuntimeStorage {
	return &fakeRuntimeStorage{
		sessions:   map[string]types.Session{},
		workspaces: map[string]types.Workspace{},
		images:     map[string]string{},
		compressionConfig: types.ContextCompressionConfig{
			Coordinate:           types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"},
			RetainRecentMessages: types.DefaultContextCompressionRetainRecentMessages,
			UpdatedAt:            time.Now().UTC(),
		},
		conversationImage: types.DefaultConversationImageConfig(),
	}
}

func (f *fakeRuntimeStorage) LoadConversationImageConfig(ctx context.Context) (types.ConversationImageConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conversationImage, nil
}

func (f *fakeRuntimeStorage) SaveConversationImageConfig(ctx context.Context, config types.ConversationImageConfig) (types.ConversationImageConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conversationImage = types.NormalizeConversationImageConfig(config)
	return f.conversationImage, nil
}

func (f *fakeRuntimeStorage) LoadToolAutoAsyncConfig(ctx context.Context) (types.ToolAutoAsyncConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.toolAutoAsyncErr != nil {
		return types.ToolAutoAsyncConfig{}, f.toolAutoAsyncErr
	}
	if f.toolAutoAsync == (types.ToolAutoAsyncConfig{}) {
		return types.DefaultToolAutoAsyncConfig(), nil
	}
	return f.toolAutoAsync, nil
}

func (f *fakeRuntimeStorage) SaveToolAutoAsyncConfig(ctx context.Context, config types.ToolAutoAsyncConfig) (types.ToolAutoAsyncConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolAutoAsync = types.NormalizeToolAutoAsyncConfig(config)
	return f.toolAutoAsync, nil
}

func (f *fakeRuntimeStorage) LoadToolParallelLimitConfig(ctx context.Context) (types.ToolParallelLimitConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.toolParallelLimitErr != nil {
		return types.ToolParallelLimitConfig{}, f.toolParallelLimitErr
	}
	if !f.toolParallelLimitSet {
		return types.DefaultToolParallelLimitConfig(), nil
	}
	return f.toolParallelLimit, nil
}

func (f *fakeRuntimeStorage) SaveToolParallelLimitConfig(ctx context.Context, config types.ToolParallelLimitConfig) (types.ToolParallelLimitConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolParallelLimitSet = true
	f.toolParallelLimit = types.NormalizeToolParallelLimitConfig(config)
	f.toolParallelLimit.UpdatedAt = time.Now().UTC()
	return f.toolParallelLimit, nil
}

func (f *fakeRuntimeStorage) LoadContextCompressionConfig(ctx context.Context) (types.ContextCompressionConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.compressionConfig, nil
}

func (f *fakeRuntimeStorage) LoadHookPromptLibrary(ctx context.Context) (types.HookPromptLibrary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hookLibrary, nil
}

type fakeRuntimePlaceholders struct {
	library types.PlaceholderLibrary
}

func (f *fakeRuntimePlaceholders) ResolvePromptMessages(ctx context.Context, messages []types.PromptMessage) ([]types.PromptMessage, error) {
	out := make([]types.PromptMessage, len(messages))
	copy(out, messages)
	for index := range out {
		out[index].Content = placeholdersystem.Resolve(out[index].Content, f.library).Text
	}
	return out, nil
}

func (f *fakeRuntimeStorage) SaveSession(ctx context.Context, session types.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[f.sessionKey(session)] = session
	return nil
}

func (f *fakeRuntimeStorage) SaveSessionMessages(ctx context.Context, save types.SessionMessageSave) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onSaveMessages != nil {
		f.onSaveMessages(save)
	}
	if f.saveMessagesErr != nil {
		return f.saveMessagesErr
	}
	f.messageSaveCount++
	session := save.Session
	key := f.sessionKey(session)
	merged, ok := f.sessions[key]
	if !ok {
		merged = session
		merged.Messages = nil
	}
	merged.Status = string(save.Status)
	merged.Metadata = fakeApplySessionMetadataPatch(merged.Metadata, save.MetadataPatch)
	merged.AsyncToolTasks = types.MergeAsyncToolTasks(merged.AsyncToolTasks, session.AsyncToolTasks)
	for _, condition := range save.Conditions {
		messageID := strings.TrimSpace(condition.MessageID)
		if messageID == "" && condition.Expected != nil {
			messageID = condition.Expected.ID
		}
		if err := fakeValidateMessageExpected(merged, messageID, condition.Expected); err != nil {
			return err
		}
	}
	for _, delete := range save.Deletes {
		messageID := strings.TrimSpace(delete.MessageID)
		if messageID == "" && delete.Expected != nil {
			messageID = delete.Expected.ID
		}
		if err := fakeValidateMessageExpected(merged, messageID, delete.Expected); err != nil {
			return err
		}
	}
	validated := merged
	for _, delete := range save.Deletes {
		validated = fakeRemoveSessionMessage(validated, delete.MessageID)
	}
	for _, write := range save.Writes {
		if err := fakeValidateMessageExpected(validated, write.Message.ID, write.Expected); err != nil {
			return err
		}
		if fakeShouldValidateMessageBranchSlot(validated, write.Message) {
			if err := fakeValidateMessageBranchSlotAvailable(validated, write.Message); err != nil {
				return err
			}
		}
		validated = fakeUpsertSessionMessage(validated, write.Message)
	}
	merged = validated
	f.sessions[key] = merged
	return nil
}

func (f *fakeRuntimeStorage) ClaimAsyncToolResult(ctx context.Context, session types.Session, taskID string, runID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.sessionKey(session)
	stored, ok := f.sessions[key]
	if !ok {
		return false, nil
	}
	taskID = strings.TrimSpace(taskID)
	for index := range stored.AsyncToolTasks {
		if strings.TrimSpace(stored.AsyncToolTasks[index].ID) != taskID {
			continue
		}
		if !stored.AsyncToolTasks[index].CompletedAt.IsZero() || !stored.AsyncToolTasks[index].InjectionClaimedAt.IsZero() {
			return false, nil
		}
		stored.AsyncToolTasks[index].InjectionClaimedAt = time.Now().UTC()
		stored.AsyncToolTasks[index].InjectionClaimRunID = strings.TrimSpace(runID)
		f.sessions[key] = stored
		return true, nil
	}
	for _, task := range session.AsyncToolTasks {
		if strings.TrimSpace(task.ID) != taskID {
			continue
		}
		task.InjectionClaimedAt = time.Now().UTC()
		task.InjectionClaimRunID = strings.TrimSpace(runID)
		stored.AsyncToolTasks = append(stored.AsyncToolTasks, task)
		f.sessions[key] = stored
		return true, nil
	}
	return false, nil
}

func (f *fakeRuntimeStorage) ReleaseAsyncToolResultClaim(ctx context.Context, session types.Session, taskID string, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.sessionKey(session)
	stored, ok := f.sessions[key]
	if !ok {
		return nil
	}
	taskID = strings.TrimSpace(taskID)
	for index := range stored.AsyncToolTasks {
		if strings.TrimSpace(stored.AsyncToolTasks[index].ID) != taskID {
			continue
		}
		if !stored.AsyncToolTasks[index].CompletedAt.IsZero() || stored.AsyncToolTasks[index].InjectionClaimedAt.IsZero() {
			return nil
		}
		if owner := strings.TrimSpace(stored.AsyncToolTasks[index].InjectionClaimRunID); owner != "" && owner != strings.TrimSpace(runID) {
			return nil
		}
		stored.AsyncToolTasks[index].InjectionClaimedAt = time.Time{}
		stored.AsyncToolTasks[index].InjectionClaimRunID = ""
		f.sessions[key] = stored
		return nil
	}
	return nil
}

func fakeApplySessionMetadataPatch(current map[string]string, patch map[string]string) map[string]string {
	if len(patch) == 0 {
		return current
	}
	out := make(map[string]string, len(current)+len(patch))
	for key, value := range current {
		key = strings.TrimSpace(key)
		if key != "" {
			out[key] = value
		}
	}
	for key, value := range patch {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" {
			delete(out, key)
			continue
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func fakeValidateMessageExpected(session types.Session, messageID string, expected *types.Message) error {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return errors.New("message id is required")
	}
	current, ok := messageByID(session.Messages, messageID)
	if expected == nil {
		if ok {
			return apperrors.New("fake-storage", "storage.conflict", "message already exists")
		}
		return nil
	}
	if !ok || !fakeMessageMatchesExpected(current, *expected) {
		return apperrors.New("fake-storage", "storage.conflict", "message was changed or deleted")
	}
	return nil
}

func fakeMessageMatchesExpected(current types.Message, expected types.Message) bool {
	return current.ID == expected.ID && current.Type == expected.Type && strings.TrimSpace(current.ParentMessageID) == strings.TrimSpace(expected.ParentMessageID) && fakeNormalizeBranchID(current.BranchID) == fakeNormalizeBranchID(expected.BranchID) && current.UpdatedAt.Equal(expected.UpdatedAt)
}

func fakeShouldValidateMessageBranchSlot(session types.Session, message types.Message) bool {
	current, ok := messageByID(session.Messages, message.ID)
	if !ok {
		return true
	}
	return !fakeSameMessageBranchSlot(current, message)
}

func fakeValidateMessageBranchSlotAvailable(session types.Session, message types.Message) error {
	messageID := strings.TrimSpace(message.ID)
	if messageID == "" {
		return errors.New("message id is required")
	}
	for _, current := range session.Messages {
		if strings.TrimSpace(current.ID) == messageID {
			continue
		}
		if fakeSameMessageBranchSlot(current, message) {
			return apperrors.New("fake-storage", "storage.conflict", "message branch slot is already occupied")
		}
	}
	return nil
}

func fakeSameMessageBranchSlot(left types.Message, right types.Message) bool {
	return strings.TrimSpace(left.ParentMessageID) == strings.TrimSpace(right.ParentMessageID) && fakeNormalizeBranchID(left.BranchID) == fakeNormalizeBranchID(right.BranchID)
}

func fakeNormalizeBranchID(branchID string) string {
	branchID = strings.TrimSpace(branchID)
	if branchID == "" {
		return defaultRuntimeBranchID
	}
	return branchID
}

func fakeRemoveSessionMessage(session types.Session, messageID string) types.Session {
	messageID = strings.TrimSpace(messageID)
	next := make([]types.Message, 0, len(session.Messages))
	for _, message := range session.Messages {
		if message.ID == messageID {
			continue
		}
		next = append(next, message)
	}
	session.Messages = next
	return session
}

func fakeUpsertSessionMessage(session types.Session, message types.Message) types.Session {
	for index := range session.Messages {
		if session.Messages[index].ID != message.ID {
			continue
		}
		session.Messages[index] = message
		return session
	}
	session.Messages = append(session.Messages, message)
	return session
}

func (f *fakeRuntimeStorage) LoadSession(ctx context.Context, roleID string, sessionID string) (types.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	session, ok := f.sessions[roleID+"/"+sessionID]
	if !ok {
		return types.Session{}, errors.New("session missing")
	}
	return cloneFakeRuntimeSession(session), nil
}

func (f *fakeRuntimeStorage) LoadGroupSession(ctx context.Context, groupID string, sessionID string) (types.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	session, ok := f.sessions["groups/"+groupID+"/"+sessionID]
	if !ok {
		return types.Session{}, errors.New("group session missing")
	}
	return cloneFakeRuntimeSession(session), nil
}

func (f *fakeRuntimeStorage) LoadWorkspaceSession(ctx context.Context, workspaceID string, roleID string, sessionID string) (types.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	session, ok := f.sessions["workspaces/"+workspaceID+"/"+roleID+"/"+sessionID]
	if !ok {
		return types.Session{}, errors.New("workspace session missing")
	}
	return cloneFakeRuntimeSession(session), nil
}

func cloneFakeRuntimeSession(session types.Session) types.Session {
	messages := session.Messages
	session.Messages = make([]types.Message, len(messages))
	for index, message := range messages {
		session.Messages[index] = cloneRunMessageSnapshot(message)
	}
	session.AsyncToolTasks = append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	return session
}

func (f *fakeRuntimeStorage) ListRoles(ctx context.Context) ([]types.RoleSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listRolesErr != nil {
		return nil, f.listRolesErr
	}
	ids := map[string]struct{}{}
	for _, session := range f.sessions {
		if strings.TrimSpace(session.RoleID) != "" && strings.TrimSpace(session.GroupID) == "" {
			ids[strings.TrimSpace(session.RoleID)] = struct{}{}
		}
	}
	out := make([]types.RoleSummary, 0, len(ids))
	for id := range ids {
		out = append(out, types.RoleSummary{ID: id})
	}
	return out, nil
}

func (f *fakeRuntimeStorage) ListChatGroups(ctx context.Context) ([]types.ChatGroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := map[string]struct{}{}
	for _, session := range f.sessions {
		if strings.TrimSpace(session.GroupID) != "" {
			ids[strings.TrimSpace(session.GroupID)] = struct{}{}
		}
	}
	out := make([]types.ChatGroupSummary, 0, len(ids))
	for id := range ids {
		out = append(out, types.ChatGroupSummary{ID: id})
	}
	return out, nil
}

func (f *fakeRuntimeStorage) ListWorkspaces(ctx context.Context) ([]types.WorkspaceSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := map[string]struct{}{}
	for id := range f.workspaces {
		if strings.TrimSpace(id) != "" {
			ids[strings.TrimSpace(id)] = struct{}{}
		}
	}
	for _, session := range f.sessions {
		if strings.TrimSpace(session.WorkspaceID) != "" {
			ids[strings.TrimSpace(session.WorkspaceID)] = struct{}{}
		}
	}
	out := make([]types.WorkspaceSummary, 0, len(ids))
	for id := range ids {
		out = append(out, types.WorkspaceSummary{ID: id})
	}
	return out, nil
}

func (f *fakeRuntimeStorage) ListSessions(ctx context.Context, roleID string) ([]types.SessionSummary, error) {
	return f.listSessionSummaries(func(session types.Session) bool {
		return strings.TrimSpace(session.GroupID) == "" && strings.TrimSpace(session.WorkspaceID) == "" && strings.TrimSpace(session.RoleID) == strings.TrimSpace(roleID)
	}), nil
}

func (f *fakeRuntimeStorage) ListGroupSessions(ctx context.Context, groupID string) ([]types.SessionSummary, error) {
	return f.listSessionSummaries(func(session types.Session) bool {
		return strings.TrimSpace(session.GroupID) == strings.TrimSpace(groupID)
	}), nil
}

func (f *fakeRuntimeStorage) ListWorkspaceSessions(ctx context.Context, workspaceID string, roleID string) ([]types.SessionSummary, error) {
	return f.listSessionSummaries(func(session types.Session) bool {
		return strings.TrimSpace(session.WorkspaceID) == strings.TrimSpace(workspaceID) && strings.TrimSpace(session.RoleID) == strings.TrimSpace(roleID)
	}), nil
}

func (f *fakeRuntimeStorage) listSessionSummaries(match func(types.Session) bool) []types.SessionSummary {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []types.SessionSummary{}
	for _, session := range f.sessions {
		if !match(session) {
			continue
		}
		out = append(out, types.SessionSummary{ID: session.ID, RoleID: session.RoleID, GroupID: session.GroupID, WorkspaceID: session.WorkspaceID, Title: session.Title, Status: session.Status, UpdatedAt: session.UpdatedAt, LastActive: session.LastActive})
	}
	return out
}

func (f *fakeRuntimeStorage) sessionKey(session types.Session) string {
	if strings.TrimSpace(session.GroupID) != "" {
		return "groups/" + session.GroupID + "/" + session.ID
	}
	if strings.TrimSpace(session.WorkspaceID) != "" {
		return "workspaces/" + session.WorkspaceID + "/" + session.RoleID + "/" + session.ID
	}
	return session.RoleID + "/" + session.ID
}

// lastSession 返回已落盘会话的一份深拷贝快照。
// 存储里的会话会被运行协程持续改写（含 Messages 底层数组），
// 只做浅拷贝会把同一片内存交到测试协程手里，与写入方构成数据竞争——
// 这正是 -race 能抓到的写-读冲突。快照式读取让「读已落盘的事实」不再与写入共享内存。
func (f *fakeRuntimeStorage) lastSession() types.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, session := range f.sessions {
		return cloneFakeSession(session)
	}
	return types.Session{}
}

// cloneFakeSession 复制会话的消息、任务与附件切片，切断与存储副本的共享底层数组。
func cloneFakeSession(session types.Session) types.Session {
	session.Messages = cloneRunMessages(session.Messages)
	if len(session.AsyncToolTasks) > 0 {
		session.AsyncToolTasks = append([]types.AsyncToolTask(nil), session.AsyncToolTasks...)
	}
	return session
}

func cloneRunMessages(messages []types.Message) []types.Message {
	if len(messages) == 0 {
		return nil
	}
	out := make([]types.Message, len(messages))
	for index, message := range messages {
		out[index] = cloneRunMessageSnapshot(message)
	}
	return out
}

func (f *fakeRuntimeStorage) updateMessageContent(t *testing.T, roleID string, sessionID string, messageID string, content string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	key := roleID + "/" + sessionID
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("session %s was not found", key)
	}
	for index := range session.Messages {
		if session.Messages[index].ID != messageID {
			continue
		}
		updatedAt := session.Messages[index].UpdatedAt.Add(time.Second)
		if !updatedAt.After(session.Messages[index].UpdatedAt) {
			updatedAt = time.Now().UTC()
		}
		session.Messages[index].Content = content
		session.Messages[index].UpdatedAt = updatedAt
		f.sessions[key] = session
		return
	}
	t.Fatalf("message %s was not found in %#v", messageID, session.Messages)
}

func (f *fakeRuntimeStorage) SaveSessionMessageAttachment(ctx context.Context, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attachment.Kind != "image" {
		return types.MessageAttachment{}, errors.New("unsupported attachment kind")
	}
	path := "sessions/roles/" + roleID + "/" + sessionID + "/attachments/att-image/image.png"
	f.images[path] = attachment.DataURL
	return types.MessageAttachment{ID: "att-image", Kind: "image", Name: attachment.Name, Mime: "image/png", Path: path}, nil
}

func (f *fakeRuntimeStorage) SaveGroupSessionMessageAttachment(ctx context.Context, groupID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attachment.Kind != "image" {
		return types.MessageAttachment{}, errors.New("unsupported attachment kind")
	}
	path := "sessions/groups/" + groupID + "/" + sessionID + "/attachments/att-image/image.png"
	f.images[path] = attachment.DataURL
	return types.MessageAttachment{ID: "att-image", Kind: "image", Name: attachment.Name, Mime: "image/png", Path: path}, nil
}

func (f *fakeRuntimeStorage) SaveWorkspaceSessionMessageAttachment(ctx context.Context, workspaceID string, roleID string, sessionID string, attachment types.RunAttachment) (types.MessageAttachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attachment.Kind != "image" {
		return types.MessageAttachment{}, errors.New("unsupported attachment kind")
	}
	path := "sessions/workspaces/" + workspaceID + "/" + roleID + "/" + sessionID + "/attachments/att-image/image.png"
	f.images[path] = attachment.DataURL
	return types.MessageAttachment{ID: "att-image", Kind: "image", Name: attachment.Name, Mime: "image/png", Path: path}, nil
}

func (f *fakeRuntimeStorage) LoadWorkspace(ctx context.Context, workspaceID string) (types.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	workspace, ok := f.workspaces[workspaceID]
	if !ok {
		return types.Workspace{}, errors.New("workspace missing")
	}
	return workspace, nil
}

func (f *fakeRuntimeStorage) LoadSessionAttachmentPreviewImage(ctx context.Context, relPath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dataURL := f.images[relPath]
	if dataURL == "" {
		return "", errors.New("preview image missing")
	}
	return dataURL, nil
}

func (f *fakeRuntimeStorage) LoadSessionAttachmentImage(ctx context.Context, relPath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dataURL := f.images[relPath]
	if dataURL == "" {
		return "", errors.New("image missing")
	}
	return dataURL, nil
}

type fakeRuntimeRoles struct {
	policy             types.ToolPolicy
	hookPromptPresetID string
}

func (f *fakeRuntimeRoles) BuildContext(ctx context.Context, roleID string, session types.Session, tools []types.ToolDefinition) (types.RoleContext, error) {
	policy := f.currentPolicy()
	return types.RoleContext{RoleID: roleID, RoleName: "Developer", ModelConfig: types.ModelConfig{Candidates: []types.RoleModelCandidate{{ID: "cand-primary", Coordinate: types.ModelCoordinate{ProviderID: "openai-main", ModelID: "gpt-4.1"}}}, DefaultCandidateID: "cand-primary", Temperature: 0.7}, Messages: session.Messages, Tools: tools, NativeTools: fakeRuntimeNativeTools(tools, policy.NativeTools), ToolPolicy: policy, HookPromptPresetID: f.hookPromptPresetID}, nil
}

func (f *fakeRuntimeRoles) GetToolPolicy(ctx context.Context, roleID string) (types.ToolPolicy, error) {
	return f.currentPolicy(), nil
}

func (f *fakeRuntimeRoles) currentPolicy() types.ToolPolicy {
	if len(f.policy.Tools) > 0 || len(f.policy.NativeTools) > 0 || len(f.policy.RunModes) > 0 {
		return f.policy
	}
	return types.ToolPolicy{Tools: []string{"file-reader"}, RunModes: map[string]types.ToolRunMode{"file-reader": types.ToolRunAsk}}
}

func fakeRuntimeNativeTools(tools []types.ToolDefinition, names []string) []types.ToolDefinition {
	if len(tools) == 0 || len(names) == 0 {
		return nil
	}
	byName := map[string]types.ToolDefinition{}
	for _, tool := range tools {
		if tool.ID != "" {
			byName[tool.ID] = tool
		}
		if tool.Name != "" {
			byName[tool.Name] = tool
		}
	}
	nativeTools := make([]types.ToolDefinition, 0, len(names))
	for _, name := range names {
		if tool, ok := byName[name]; ok {
			nativeTools = append(nativeTools, tool)
		}
	}
	return nativeTools
}

type fakeRuntimeProvider struct {
	mu                    sync.Mutex
	responses             []types.ModelResponse
	errors                []error
	streamEvents          []types.ModelStreamEvent
	streamEventsBatches   [][]types.ModelStreamEvent
	streamResponse        types.ModelResponse
	streamResponses       []types.ModelResponse
	streamErrors          []error
	streamPostErrors      []error
	callBlocks            []chan struct{}
	alwaysTool            bool
	completeDelay         time.Duration
	streamEventGap        time.Duration
	streamFirstEventDelay time.Duration
	calls                 int
	requests              []types.ModelRequest
	block                 chan struct{}
	err                   error
	panicValue            any
}

func (f *fakeRuntimeProvider) Complete(ctx context.Context, request types.ModelRequest) (types.ModelResponse, error) {
	if f.panicValue != nil {
		panic(f.panicValue)
	}
	if f.completeDelay > 0 {
		select {
		case <-time.After(f.completeDelay):
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.calls++
	f.requests = append(f.requests, request)
	callBlock := f.nextCallBlockLocked()
	f.mu.Unlock()
	if callBlock != nil {
		select {
		case <-callBlock:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return types.ModelResponse{}, f.err
	}
	if len(f.errors) > 0 {
		err := f.errors[0]
		f.errors = f.errors[1:]
		if err != nil {
			return types.ModelResponse{}, err
		}
	}
	if f.alwaysTool {
		return types.ModelResponse{ID: "m", Content: "tool", ToolIntents: []types.ToolIntent{{ID: "intent-1", ToolName: "file-reader"}}}, nil
	}
	if len(f.responses) == 0 {
		return types.ModelResponse{ID: "default", Content: "done"}, nil
	}
	response := f.responses[0]
	f.responses = f.responses[1:]
	return response, nil
}

func (f *fakeRuntimeProvider) CompleteStream(ctx context.Context, request types.ModelRequest, onEvent types.ModelStreamHandler) (types.ModelResponse, error) {
	if f.panicValue != nil {
		panic(f.panicValue)
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.calls++
	f.requests = append(f.requests, request)
	callBlock := f.nextCallBlockLocked()
	f.mu.Unlock()
	if callBlock != nil {
		select {
		case <-callBlock:
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	f.mu.Lock()
	if f.err != nil {
		f.mu.Unlock()
		return types.ModelResponse{}, f.err
	}
	if len(f.streamErrors) > 0 {
		err := f.streamErrors[0]
		f.streamErrors = f.streamErrors[1:]
		if err != nil {
			f.mu.Unlock()
			return types.ModelResponse{}, err
		}
	}
	events := append([]types.ModelStreamEvent(nil), f.streamEvents...)
	if len(f.streamEventsBatches) > 0 {
		events = append([]types.ModelStreamEvent(nil), f.streamEventsBatches[0]...)
		f.streamEventsBatches = f.streamEventsBatches[1:]
	}
	var postErr error
	if len(f.streamPostErrors) > 0 {
		postErr = f.streamPostErrors[0]
		f.streamPostErrors = f.streamPostErrors[1:]
	}
	eventGap := f.streamEventGap
	firstEventDelay := f.streamFirstEventDelay
	response := f.streamResponse
	if len(f.streamResponses) > 0 {
		response = f.streamResponses[0]
		f.streamResponses = f.streamResponses[1:]
	}
	if response.ID == "" && response.Content == "" && len(response.ToolIntents) == 0 {
		response = types.ModelResponse{ID: "default-stream", Content: "done"}
	}
	f.mu.Unlock()
	if len(events) > 0 && firstEventDelay > 0 {
		select {
		case <-time.After(firstEventDelay):
		case <-ctx.Done():
			return types.ModelResponse{}, ctx.Err()
		}
	}
	for index, event := range events {
		if index > 0 && eventGap > 0 {
			select {
			case <-time.After(eventGap):
			case <-ctx.Done():
				return types.ModelResponse{}, ctx.Err()
			}
		}
		if onEvent != nil {
			if err := onEvent(event); err != nil {
				return types.ModelResponse{}, err
			}
		}
	}
	if postErr != nil {
		return types.ModelResponse{}, postErr
	}
	return response, nil
}

func (f *fakeRuntimeProvider) nextCallBlockLocked() chan struct{} {
	if len(f.callBlocks) == 0 {
		return nil
	}
	block := f.callBlocks[0]
	f.callBlocks = f.callBlocks[1:]
	return block
}

func (f *fakeRuntimeProvider) lastPromptMessageIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return nil
	}
	request := f.requests[len(f.requests)-1]
	ids := make([]string, 0, len(request.Messages))
	for _, message := range request.Messages {
		ids = append(ids, message.ID)
	}
	return ids
}

func (f *fakeRuntimeProvider) lastRequest() types.ModelRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return types.ModelRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeRuntimeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func waitProviderCallCount(t *testing.T, provider *fakeRuntimeProvider, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if provider.callCount() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("provider call count did not reach %d, got %d", want, provider.callCount())
}

type fakeRuntimeTools struct {
	mu                  sync.Mutex
	prepareDecision     types.PermissionDecision
	prepareDecisions    map[string]types.PermissionDecision
	prepareErr          error
	confirmedDecision   types.PermissionDecision
	executeCount        int
	activeExecutions    int
	maxActiveExecutions int
	executeDelay        time.Duration
	executeDelays       map[string]time.Duration
	executeBlock        <-chan struct{}
	executeBlocks       map[string]<-chan struct{}
	executeResult       types.ToolResult
	executeResults      map[string]types.ToolResult
	executeCancelResult types.ToolResult
	executeErr          error
	outputUpdates       []types.ToolOutputUpdate
	outputUpdatesByCall map[string][]types.ToolOutputUpdate
	toolSummaries       []types.ToolSummary
	loadToolErrors      map[string]error
	loadedToolIDs       []string
	normalizedIntents   []types.ToolIntent
}

func newFakeRuntimeTools() *fakeRuntimeTools {
	return &fakeRuntimeTools{prepareDecision: types.PermissionDecision{ID: "decision-1", Status: types.PermissionStatusAllowed}}
}

func (f *fakeRuntimeTools) NormalizeIntent(ctx context.Context, intent types.ToolIntent) (types.ToolAction, error) {
	f.normalizedIntents = append(f.normalizedIntents, intent)
	return types.ToolAction{ID: intent.ID, ToolName: intent.ToolName, Arguments: intent.Arguments, InvocationMode: intent.InvocationMode, Raw: intent.Raw}, nil
}

func (f *fakeRuntimeTools) Prepare(ctx context.Context, scope types.ToolRunScope, action types.ToolAction) (types.ToolRunPlan, error) {
	if f.prepareErr != nil {
		return types.ToolRunPlan{}, f.prepareErr
	}
	decision := f.prepareDecision
	if f.prepareDecisions != nil {
		if configured, ok := f.prepareDecisions[action.ID]; ok {
			decision = configured
		}
	}
	if decision.ID == "" {
		decision.ID = "decision-" + action.ID
	}
	decision.ActionID = action.ID
	decision.ToolName = action.ToolName
	planStatus := types.ToolPlanStatusReady
	switch decision.Status {
	case types.PermissionStatusDenied:
		planStatus = types.ToolPlanStatusDenied
	case types.PermissionStatusNeedsConfirmation:
		planStatus = types.ToolPlanStatusNeedsConfirmation
	}
	return types.ToolRunPlan{ID: "plan-1", RoleID: scope.RoleID, Scope: scope, Action: action, Tool: types.ToolDefinition{ID: action.ToolName, Name: action.ToolName, Description: "tool", Type: "local"}, InvocationMode: action.InvocationMode, Decision: decision, PlanStatus: planStatus}, nil
}

func (f *fakeRuntimeTools) ApplyConfirmation(ctx context.Context, plan types.ToolRunPlan, confirmation types.ToolConfirmation) (types.ToolRunPlan, error) {
	decision := f.confirmedDecision
	if decision.ID == "" {
		decision = types.PermissionDecision{ID: plan.Decision.ID, ActionID: plan.Action.ID, ToolName: plan.Action.ToolName, Status: types.PermissionStatusAllowed}
	}
	plan.Decision = decision
	switch decision.Status {
	case types.PermissionStatusDenied:
		plan.PlanStatus = types.ToolPlanStatusDenied
	default:
		plan.PlanStatus = types.ToolPlanStatusReady
	}
	return plan, nil
}

func (f *fakeRuntimeTools) Execute(ctx context.Context, plan types.ToolRunPlan) (types.ToolResult, error) {
	return f.executeWith(ctx, plan, nil)
}

func (f *fakeRuntimeTools) ExecuteWithOutputUpdate(ctx context.Context, plan types.ToolRunPlan, onUpdate func(update types.ToolOutputUpdate)) (types.ToolResult, error) {
	return f.executeWith(ctx, plan, onUpdate)
}

func (f *fakeRuntimeTools) executeWith(ctx context.Context, plan types.ToolRunPlan, onUpdate func(update types.ToolOutputUpdate)) (types.ToolResult, error) {
	f.mu.Lock()
	f.executeCount++
	updates := f.outputUpdatesForLocked(plan)
	if onUpdate != nil && len(updates) > 0 {
		f.mu.Unlock()
		for _, update := range updates {
			onUpdate(update)
		}
		return f.finishExecute(ctx, plan)
	}
	f.mu.Unlock()
	return f.finishExecute(ctx, plan)
}

// outputUpdatesForLocked 返回这次调用要推送的实时输出：按调用配置优先，其次全局。
func (f *fakeRuntimeTools) outputUpdatesForLocked(plan types.ToolRunPlan) []types.ToolOutputUpdate {
	if configured, ok := f.outputUpdatesByCall[plan.Action.ID]; ok {
		return append([]types.ToolOutputUpdate(nil), configured...)
	}
	return append([]types.ToolOutputUpdate(nil), f.outputUpdates...)
}

// executeBlockForLocked 返回这次调用要等的放行信号：按调用配置优先，其次全局。
func (f *fakeRuntimeTools) executeBlockForLocked(plan types.ToolRunPlan) <-chan struct{} {
	if configured, ok := f.executeBlocks[plan.Action.ID]; ok {
		return configured
	}
	return f.executeBlock
}

func (f *fakeRuntimeTools) finishExecute(ctx context.Context, plan types.ToolRunPlan) (types.ToolResult, error) {
	f.mu.Lock()
	f.activeExecutions++
	if f.activeExecutions > f.maxActiveExecutions {
		f.maxActiveExecutions = f.activeExecutions
	}
	delay := f.executeDelay
	if f.executeDelays != nil {
		if configured, ok := f.executeDelays[plan.Action.ID]; ok {
			delay = configured
		}
	}
	block := f.executeBlockForLocked(plan)
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			f.mu.Lock()
			f.activeExecutions--
			result := f.executeCancelResult
			f.mu.Unlock()
			if result.ID != "" {
				result.ActionID = plan.Action.ID
				result.ToolName = plan.Action.ToolName
				return result, nil
			}
			return types.ToolResult{}, ctx.Err()
		}
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			f.mu.Lock()
			f.activeExecutions--
			result := f.executeCancelResult
			f.mu.Unlock()
			if result.ID != "" {
				result.ActionID = plan.Action.ID
				result.ToolName = plan.Action.ToolName
				return result, nil
			}
			return types.ToolResult{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.activeExecutions--
	configured, hasConfigured := f.executeResults[plan.Action.ID]
	result := f.executeResult
	f.mu.Unlock()
	if hasConfigured {
		configured.ActionID = plan.Action.ID
		configured.ToolName = plan.Action.ToolName
		return configured, nil
	}
	if result.ID != "" {
		result.ActionID = plan.Action.ID
		result.ToolName = plan.Action.ToolName
		return result, nil
	}
	if f.executeErr != nil {
		return types.ToolResult{}, f.executeErr
	}
	return types.ToolResult{ID: "result-1", ActionID: plan.Action.ID, ToolName: plan.Action.ToolName, Status: types.ToolStatusSuccess, Content: "tool ok", CreatedAt: time.Now().UTC()}, nil
}

func (f *fakeRuntimeTools) waitExecuteIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		active := f.activeExecutions
		f.mu.Unlock()
		if active == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	active := f.activeExecutions
	f.mu.Unlock()
	t.Fatalf("tool executions did not become idle, active=%d", active)
}

func (f *fakeRuntimeTools) waitExecuteCount(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if f.executeCountSnapshot() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("execute count did not reach %d, got %d", want, f.executeCountSnapshot())
}

func (f *fakeRuntimeTools) executeCountSnapshot() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.executeCount
}

// activeExecutionCount 返回此刻仍在执行的工具数量；与 waitExecuteIdle 同源。
func (f *fakeRuntimeTools) activeExecutionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeExecutions
}

func (f *fakeRuntimeTools) loadedToolIDSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.loadedToolIDs...)
}

func (f *fakeRuntimeTools) LoadTool(ctx context.Context, toolID string) (types.ToolDefinition, error) {
	f.mu.Lock()
	f.loadedToolIDs = append(f.loadedToolIDs, toolID)
	f.mu.Unlock()
	if err, ok := f.loadToolErrors[toolID]; ok {
		return types.ToolDefinition{}, err
	}
	for _, summary := range f.listToolSummaries() {
		if summary.ID == toolID {
			return types.ToolDefinition{ID: summary.ID, Name: summary.Name, Description: summary.Description, Type: summary.Type}, nil
		}
	}
	return types.ToolDefinition{ID: toolID, Name: toolID, Description: "tool", Type: "local"}, nil
}

func (f *fakeRuntimeTools) ListTools(ctx context.Context) ([]types.ToolSummary, error) {
	return f.listToolSummaries(), nil
}

func (f *fakeRuntimeTools) listToolSummaries() []types.ToolSummary {
	if len(f.toolSummaries) > 0 {
		return append([]types.ToolSummary(nil), f.toolSummaries...)
	}
	return []types.ToolSummary{{ID: "file-reader", Name: "file-reader", Description: "Read files", Type: "local"}}
}

// TestRunStartedEventCarriesSessionIdentity 钉住启动通知的身份完整性：
// 新建会话的运行，公布启动时必须已经带上会话标识——否则订阅方无法把它挂到
// 任何会话上，停止入口与运行占位都会凭空消失。
func TestRunStartedEventCarriesSessionIdentity(t *testing.T) {
	fakes := newRuntimeFakes()
	fakes.provider.responses = []types.ModelResponse{{ID: "m1", Content: "done"}}
	system := newTestRuntime(t, fakes, Config{})
	events, unsubscribe, err := system.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	defer unsubscribe()

	state, err := system.StartRun(context.Background(), types.RunRequest{RoleID: "developer", Stream: types.BoolPtr(false), Message: "hello"})
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("event stream closed before run_started")
			}
			if event.RunID != state.ID || event.Type != "run_started" {
				continue
			}
			snapshot, ok := event.Payload.(types.RunState)
			if !ok {
				t.Fatalf("run_started payload = %#v", event.Payload)
			}
			if strings.TrimSpace(snapshot.SessionID) == "" {
				t.Fatal("run_started must carry the session identity")
			}
			if strings.TrimSpace(snapshot.RoleID) == "" {
				t.Fatal("run_started must carry the role identity")
			}
			return
		case <-deadline:
			t.Fatal("run_started was never published")
		}
	}
}
