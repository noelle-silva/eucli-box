package acpsystem

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"eucli-box/pkg/types"
)

const testSamplePNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestMapPromptBlocksToRunInput(t *testing.T) {
	t.Run("concatenates_multiple_text_blocks", func(t *testing.T) {
		text, attachments, err := MapPromptBlocksToRunInput([]ContentBlock{
			{Type: "text", Text: "First instruction."},
			{Type: "text", Text: "Second instruction."},
		})
		if err != nil {
			t.Fatalf("expected nil error, got: %v", err)
		}
		if len(attachments) != 0 {
			t.Fatalf("expected 0 attachments, got %d", len(attachments))
		}
		firstIdx := strings.Index(text, "First instruction.")
		secondIdx := strings.Index(text, "Second instruction.")
		if firstIdx < 0 || secondIdx < 0 || firstIdx >= secondIdx {
			t.Fatalf("expected both text blocks in order, got %q", text)
		}
		if strings.Contains(text, "First instruction.Second instruction.") {
			t.Fatalf("expected separator between concatenated text blocks, got %q", text)
		}
	})

	t.Run("converts_image_block_to_run_attachment", func(t *testing.T) {
		text, attachments, err := MapPromptBlocksToRunInput([]ContentBlock{
			{Type: "text", Text: "Inspect this screenshot"},
			{Type: "image", MimeType: "image/png", Data: testSamplePNGBase64},
		})
		if err != nil {
			t.Fatalf("expected nil error, got: %v", err)
		}
		if !strings.Contains(text, "Inspect this screenshot") {
			t.Fatalf("expected prompt text preserved, got %q", text)
		}
		if len(attachments) != 1 {
			t.Fatalf("expected 1 attachment, got %d", len(attachments))
		}
		wantDataURL := "data:image/png;base64," + testSamplePNGBase64
		got := attachments[0]
		if got.Kind != "image" || got.Mime != "image/png" || got.DataURL != wantDataURL {
			t.Fatalf("unexpected image attachment: got %+v, want Kind=image Mime=image/png DataURL=%q", got, wantDataURL)
		}
	})

	t.Run("accepts_image_only_prompt_without_text", func(t *testing.T) {
		_, attachments, err := MapPromptBlocksToRunInput([]ContentBlock{
			{Type: "image", MimeType: "image/png", Data: testSamplePNGBase64},
		})
		if err != nil {
			t.Fatalf("expected image-only prompt to succeed, got: %v", err)
		}
		if len(attachments) != 1 {
			t.Fatalf("expected 1 attachment, got %d", len(attachments))
		}
		if attachments[0].Kind != "image" || attachments[0].Mime != "image/png" || attachments[0].DataURL != "data:image/png;base64,"+testSamplePNGBase64 {
			t.Fatalf("unexpected image-only attachment: %+v", attachments[0])
		}
	})

	t.Run("rejects_unsupported_image_mime", func(t *testing.T) {
		_, _, err := MapPromptBlocksToRunInput([]ContentBlock{
			{Type: "image", MimeType: "image/svg+xml", Data: "PHN2Zz48L3N2Zz4="},
		})
		assertRealError(t, err, "unsupported image/svg+xml MIME")
	})

	t.Run("rejects_empty_image_data", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			block ContentBlock
		}{
			{name: "empty_data", block: ContentBlock{Type: "image", MimeType: "image/png", Data: ""}},
			{name: "whitespace_data", block: ContentBlock{Type: "image", MimeType: "image/png", Data: "   \n"}},
			{name: "empty_mime", block: ContentBlock{Type: "image", MimeType: "", Data: testSamplePNGBase64}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := MapPromptBlocksToRunInput([]ContentBlock{tc.block})
				assertRealError(t, err, tc.name)
			})
		}
	})

	t.Run("converts_resource_and_resource_link_to_readable_context", func(t *testing.T) {
		text, attachments, err := MapPromptBlocksToRunInput([]ContentBlock{
			{Type: "text", Text: "Review these files:"},
			{
				Type: "resource",
				Resource: &EmbeddedResource{
					URI:      "file:///workspace/main.go",
					MimeType: "text/x-go",
					Text:     "package main\nfunc main() {}",
				},
			},
			{
				Type:        "resource_link",
				Name:        "ARCHITECTURE.md",
				URI:         "file:///workspace/ARCHITECTURE.md",
				Description: "System architecture overview",
			},
		})
		if err != nil {
			t.Fatalf("expected nil error, got: %v", err)
		}
		if len(attachments) != 0 {
			t.Fatalf("expected 0 attachments for text resources, got %d", len(attachments))
		}
		for _, wantSubstr := range []string{
			"Review these files:",
			"file:///workspace/main.go",
			"package main\nfunc main() {}",
			"ARCHITECTURE.md",
			"file:///workspace/ARCHITECTURE.md",
		} {
			if !strings.Contains(text, wantSubstr) {
				t.Fatalf("expected mapped prompt text to contain %q, got:\n%s", wantSubstr, text)
			}
		}
	})

	t.Run("rejects_empty_and_whitespace_only_prompt", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			blocks []ContentBlock
		}{
			{name: "nil_blocks", blocks: nil},
			{name: "empty_slice", blocks: []ContentBlock{}},
			{name: "whitespace_only_text", blocks: []ContentBlock{{Type: "text", Text: "   \t\n  "}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := MapPromptBlocksToRunInput(tc.blocks)
				assertRealError(t, err, tc.name)
			})
		}
	})
}

func TestMapToolKind(t *testing.T) {
	cases := []struct {
		toolName string
		want     ToolKind
	}{
		{toolName: "file_reader", want: ToolKindRead},
		{toolName: "image_reader", want: ToolKindRead},
		{toolName: "hypercortex_reader", want: ToolKindRead},
		{toolName: "file_editor", want: ToolKindEdit},
		{toolName: "hypercortex_writer", want: ToolKindEdit},
		{toolName: "shell_command", want: ToolKindExecute},
		{toolName: "web_search", want: ToolKindSearch},
		{toolName: "everything", want: ToolKindSearch},
		{toolName: "zhihu_search", want: ToolKindSearch},
		{toolName: "context7", want: ToolKindSearch},
		{toolName: "web_fetch", want: ToolKindFetch},
		{toolName: "custom_plugin_tool", want: ToolKindOther},
		{toolName: "", want: ToolKindOther},
	}

	for _, tc := range cases {
		t.Run(tc.toolName, func(t *testing.T) {
			if got := MapToolKind(tc.toolName); got != tc.want {
				t.Fatalf("MapToolKind(%q) = %q, want %q", tc.toolName, got, tc.want)
			}
		})
	}
}

func TestExtractToolLocations(t *testing.T) {
	t.Run("extracts_from_all_arg_keys_and_fence_deduplicated", func(t *testing.T) {
		args := map[string]any{
			"path":      "/workspace/src/app.go",
			"file_path": "/workspace/src/app.go", // duplicate of path
			"filePath":  "/workspace/src/util.go",
			"directory": "/workspace/src",
			"ignored":   12345,
		}
		fence := &types.ToolWorkspaceFence{
			WorkspaceID: "ws-1",
			Paths: []types.ToolWorkspaceFencePath{
				{
					Argument:        "path",
					RawPath:         "src/app.go",
					AbsolutePath:    "/workspace/src/app.go", // duplicate of args["path"]
					WithinWorkspace: true,
				},
				{
					Argument:        "target",
					RawPath:         "README.md",
					AbsolutePath:    "/workspace/README.md",
					WithinWorkspace: true,
				},
				{
					Argument:        "empty",
					RawPath:         "",
					AbsolutePath:    "   ",
					WithinWorkspace: true,
				},
			},
		}

		locs := ExtractToolLocations("file_editor", args, fence)
		wantPaths := map[string]bool{
			"/workspace/src/app.go":  false,
			"/workspace/src/util.go": false,
			"/workspace/src":         false,
			"/workspace/README.md":   false,
		}
		if len(locs) != len(wantPaths) {
			t.Fatalf("expected %d deduplicated locations, got %d: %+v", len(wantPaths), len(locs), locs)
		}
		for _, loc := range locs {
			seen, ok := wantPaths[loc.Path]
			if !ok {
				t.Fatalf("unexpected extracted location path %q in %+v", loc.Path, locs)
			}
			if seen {
				t.Fatalf("duplicate extracted location path %q in %+v", loc.Path, locs)
			}
			wantPaths[loc.Path] = true
		}
	})

	t.Run("nil_args_and_nil_fence_returns_empty", func(t *testing.T) {
		locs := ExtractToolLocations("shell_command", nil, nil)
		if len(locs) != 0 {
			t.Fatalf("expected empty locations, got %+v", locs)
		}
	})
}

func TestMapToolPartState(t *testing.T) {
	cases := []struct {
		boxState string
		want     ToolCallStatus
	}{
		{boxState: "requested", want: ToolCallStatusPending},
		{boxState: "needs_confirmation", want: ToolCallStatusPending},
		{boxState: "approved", want: ToolCallStatusPending},
		{boxState: "running", want: ToolCallStatusInProgress},
		{boxState: "async_pending", want: ToolCallStatusInProgress},
		{boxState: "completed", want: ToolCallStatusCompleted},
		{boxState: "rejected", want: ToolCallStatusFailed},
		{boxState: "denied", want: ToolCallStatusFailed},
		{boxState: "cancelled", want: ToolCallStatusFailed},
		{boxState: "error", want: ToolCallStatusFailed},
	}

	for _, tc := range cases {
		t.Run(tc.boxState, func(t *testing.T) {
			if got := MapToolPartState(tc.boxState); got != tc.want {
				t.Fatalf("MapToolPartState(%q) = %q, want %q", tc.boxState, got, tc.want)
			}
		})
	}
}

func TestPermissionOptionsAndOutcomeSecurity(t *testing.T) {
	plan := types.ToolRunPlan{
		ID: "plan-1",
		Action: types.ToolAction{
			ID:        "action-1",
			ToolName:  "shell_command",
			Arguments: map[string]any{"command": "echo hi"},
		},
		Decision: types.PermissionDecision{
			ID:       "decision-1",
			ActionID: "action-1",
			ToolName: "shell_command",
			Status:   types.PermissionStatusNeedsConfirmation,
			Reason:   "requires user confirmation",
		},
		PlanStatus: types.ToolPlanStatusNeedsConfirmation,
	}

	options := BuildPermissionOptions(plan)
	if len(options) != 3 {
		t.Fatalf("expected 3 permission options, got %d: %+v", len(options), options)
	}

	byID := make(map[string]PermissionOption, len(options))
	for _, opt := range options {
		if strings.TrimSpace(opt.Name) == "" {
			t.Fatalf("permission option %q must have a non-empty display name", opt.OptionID)
		}
		byID[opt.OptionID] = opt
	}

	allowOnce, ok := byID["allow_once"]
	if !ok || allowOnce.Kind != PermissionOptionAllowOnce {
		t.Fatalf("missing or invalid allow_once option: %+v", options)
	}
	allowSession, ok := byID["allow_session"]
	if !ok || allowSession.Kind != PermissionOptionAllowAlways {
		t.Fatalf("missing or invalid allow_session (kind=allow_always) option: %+v", options)
	}
	rejectOnce, ok := byID["reject_once"]
	if !ok || rejectOnce.Kind != PermissionOptionRejectOnce {
		t.Fatalf("missing or invalid reject_once option: %+v", options)
	}

	outcomeCases := []struct {
		name          string
		outcome       RequestPermissionOutcome
		offered       []PermissionOption
		wantApproved  bool
		wantRemember  bool
		wantCancelled bool
	}{
		{
			name:          "selected_allow_once",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
			offered:       options,
			wantApproved:  true,
			wantRemember:  false,
			wantCancelled: false,
		},
		{
			name:          "selected_allow_session",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: "allow_session"},
			offered:       options,
			wantApproved:  true,
			wantRemember:  true,
			wantCancelled: false,
		},
		{
			name:          "selected_reject_once",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: "reject_once"},
			offered:       options,
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: false,
		},
		{
			name:          "outcome_cancelled",
			outcome:       RequestPermissionOutcome{Outcome: "cancelled"},
			offered:       options,
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: true,
		},
		{
			name:          "forged_unknown_option_id_never_approves",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: "forged_allow_all"},
			offered:       options,
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: false,
		},
		{
			name:          "empty_option_id_never_approves",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: ""},
			offered:       options,
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: false,
		},
		{
			name:          "unoffered_allow_once_never_approves",
			outcome:       RequestPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
			offered:       []PermissionOption{rejectOnce},
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: false,
		},
		{
			name:          "unknown_outcome_kind_never_approves",
			outcome:       RequestPermissionOutcome{Outcome: "approved", OptionID: "allow_once"},
			offered:       options,
			wantApproved:  false,
			wantRemember:  false,
			wantCancelled: false,
		},
	}

	for _, tc := range outcomeCases {
		t.Run(tc.name, func(t *testing.T) {
			approved, remember, cancelled := MapPermissionOutcome(tc.outcome, tc.offered)
			if approved != tc.wantApproved || remember != tc.wantRemember || cancelled != tc.wantCancelled {
				t.Fatalf("MapPermissionOutcome(%+v) = (approved=%v, remember=%v, cancelled=%v), want (%v, %v, %v)",
					tc.outcome, approved, remember, cancelled, tc.wantApproved, tc.wantRemember, tc.wantCancelled)
			}
		})
	}
}

func TestReplaySessionMessagesActiveBranch(t *testing.T) {
	base := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

	session := types.Session{
		ID:       "sess-branch-1",
		RoleID:   "developer",
		Title:    "Branch Replay Test",
		Metadata: map[string]string{"activeBranchId": "branch-b"},
		Messages: []types.Message{
			{
				ID:        "msg-root-user",
				Type:      "user",
				BranchID:  "main",
				Content:   "Inspect the README",
				CreatedAt: base,
				UpdatedAt: base,
			},
			// Ignored sibling branch ("main") messages that must NOT be emitted.
			{
				ID:              "msg-sibling-assistant",
				Type:            "assistant",
				BranchID:        "main",
				ParentMessageID: "msg-root-user",
				Content:         "IGNORED_SIBLING_REPLY",
				Parts: []types.MessagePart{
					{ID: "p-sib-1", Type: "text", Text: "IGNORED_SIBLING_REPLY"},
				},
				CreatedAt: base.Add(1 * time.Second),
				UpdatedAt: base.Add(1 * time.Second),
			},
			{
				ID:              "msg-sibling-user",
				Type:            "user",
				BranchID:        "main",
				ParentMessageID: "msg-sibling-assistant",
				Content:         "IGNORED_SIBLING_FOLLOWUP",
				CreatedAt:       base.Add(2 * time.Second),
				UpdatedAt:       base.Add(2 * time.Second),
			},
			// Active branch ("branch-b") assistant message with reasoning + text + completed tool call.
			{
				ID:              "msg-branch-assistant",
				Type:            "assistant",
				BranchID:        "branch-b",
				ParentMessageID: "msg-root-user",
				Content:         "The README explains eucli-box.",
				Parts: []types.MessagePart{
					{
						ID:   "part-reason-1",
						Type: "reasoning",
						Text: "I should read README.md first.",
					},
					{
						ID:   "part-text-1",
						Type: "text",
						Text: "The README explains eucli-box.",
					},
					{
						ID:       "call-read-1",
						Type:     "tool",
						CallID:   "call-read-1",
						ToolName: "file_reader",
						Input:    map[string]any{"path": "/workspace/README.md"},
						State:    "completed",
						Result: &types.ToolPartResult{
							ID:       "res-read-1",
							ActionID: "call-read-1",
							ToolName: "file_reader",
							Status:   types.ToolStatusSuccess,
							Content:  "# Eucli Box README",
						},
					},
				},
				CreatedAt: base.Add(3 * time.Second),
				UpdatedAt: base.Add(3 * time.Second),
			},
			// Active branch ("branch-b") /compact compression_summary system_control message.
			{
				ID:              "msg-compact-summary",
				Type:            types.MessageTypeSystemControl,
				BranchID:        "branch-b",
				ParentMessageID: "msg-branch-assistant",
				Content:         "Compacted context summary: README inspected.",
				Control: &types.MessageControl{
					Kind:                     types.MessageControlKindCompressionSummary,
					CommandName:              "/compact",
					Source:                   "manual",
					SourceText:               "/compact",
					CompressedUntilMessageID: "msg-branch-assistant",
					SummaryVersion:           1,
				},
				CreatedAt: base.Add(4 * time.Second),
				UpdatedAt: base.Add(4 * time.Second),
			},
		},
	}

	updates := ReplaySessionMessages(session)

	wantTypes := []string{
		"user_message_chunk",
		"agent_thought_chunk",
		"agent_message_chunk",
		"tool_call",
		"tool_call_update",
		"compaction_update",
	}
	if len(updates) != len(wantTypes) {
		raw, _ := json.MarshalIndent(updates, "", "  ")
		t.Fatalf("expected %d replay updates (%v), got %d:\n%s", len(wantTypes), wantTypes, len(updates), string(raw))
	}

	normalized := make([]map[string]any, len(updates))
	rawStrings := make([]string, len(updates))
	for i, upd := range updates {
		data, err := json.Marshal(upd)
		if err != nil {
			t.Fatalf("marshal update %d: %v", i, err)
		}
		rawStrings[i] = string(data)
		if strings.Contains(rawStrings[i], "IGNORED_SIBLING") {
			t.Fatalf("update %d leaked ignored sibling branch content: %s", i, rawStrings[i])
		}
		var obj map[string]any
		if err := json.Unmarshal(data, &obj); err != nil {
			t.Fatalf("unmarshal normalized update %d: %v", i, err)
		}
		normalized[i] = obj

		gotType, _ := obj["sessionUpdate"].(string)
		if gotType != wantTypes[i] {
			t.Fatalf("update[%d].sessionUpdate = %q, want %q (full update: %s)", i, gotType, wantTypes[i], rawStrings[i])
		}
	}

	// Verify content of each emitted update in chronological order.
	assertChunkText(t, normalized[0], "Inspect the README", "user_message_chunk")
	assertChunkText(t, normalized[1], "I should read README.md first.", "agent_thought_chunk")
	assertChunkText(t, normalized[2], "The README explains eucli-box.", "agent_message_chunk")

	if gotID, _ := normalized[3]["toolCallId"].(string); gotID != "call-read-1" {
		t.Fatalf("tool_call.toolCallId = %q, want %q", gotID, "call-read-1")
	}
	if gotKind, _ := normalized[3]["kind"].(string); gotKind != string(ToolKindRead) {
		t.Fatalf("tool_call.kind = %q, want %q", gotKind, ToolKindRead)
	}

	if gotID, _ := normalized[4]["toolCallId"].(string); gotID != "call-read-1" {
		t.Fatalf("tool_call_update.toolCallId = %q, want %q", gotID, "call-read-1")
	}
	if gotStatus, _ := normalized[4]["status"].(string); gotStatus != string(ToolCallStatusCompleted) {
		t.Fatalf("tool_call_update.status = %q, want %q", gotStatus, ToolCallStatusCompleted)
	}
	if !strings.Contains(rawStrings[4], "# Eucli Box README") {
		t.Fatalf("tool_call_update should include tool result content, got: %s", rawStrings[4])
	}

	if !strings.Contains(rawStrings[5], "Compacted context summary: README inspected.") {
		t.Fatalf("compaction_update should include summary text, got: %s", rawStrings[5])
	}
}

func assertChunkText(t *testing.T, update map[string]any, wantText string, label string) {
	t.Helper()
	content, ok := update["content"].(map[string]any)
	if !ok {
		t.Fatalf("%s: expected content object, got %#v", label, update["content"])
	}
	if gotType, _ := content["type"].(string); gotType != "text" {
		t.Fatalf("%s: content.type = %q, want \"text\"", label, gotType)
	}
	if gotText, _ := content["text"].(string); gotText != wantText {
		t.Fatalf("%s: content.text = %q, want %q", label, gotText, wantText)
	}
}
