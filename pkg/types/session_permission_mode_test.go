package types

import "testing"

func TestSessionPermissionModeVocabularyAndCanonicalization(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  SessionPermissionMode
		valid bool
	}{
		{input: "strict", want: SessionPermissionModeStrict, valid: true},
		{input: "  strict  ", want: SessionPermissionModeStrict, valid: true},
		{input: "standard", want: SessionPermissionModeStandard, valid: true},
		{input: "auto", want: SessionPermissionModeAuto, valid: true},
		{input: "", want: "", valid: false},
		{input: "   ", want: "", valid: false},
		{input: "yolo", want: "", valid: false},
		{input: "STRICT", want: "", valid: false},
	} {
		got := CanonicalSessionPermissionMode(SessionPermissionMode(tc.input))
		if got != tc.want {
			t.Fatalf("CanonicalSessionPermissionMode(%q) = %q, want %q", tc.input, got, tc.want)
		}
		if IsSessionPermissionMode(SessionPermissionMode(tc.input)) != tc.valid {
			t.Fatalf("IsSessionPermissionMode(%q) = %v, want %v", tc.input, !tc.valid, tc.valid)
		}
	}
}

func TestSessionPermissionModeMetadataRoundTrip(t *testing.T) {
	if got := SessionPermissionModeFromSessionMetadata(nil); got != SessionPermissionModeStandard {
		t.Fatalf("empty metadata mode = %q, want %q", got, SessionPermissionModeStandard)
	}
	if got := SessionPermissionModeFromSessionMetadata(map[string]string{"other": "1"}); got != SessionPermissionModeStandard {
		t.Fatalf("missing key mode = %q, want %q", got, SessionPermissionModeStandard)
	}

	origin := map[string]string{"keep": "yes"}
	strictMeta := PutSessionPermissionMode(origin, SessionPermissionModeStrict)
	if origin[SessionMetadataPermissionMode] != "" {
		t.Fatalf("PutSessionPermissionMode mutated input map: %#v", origin)
	}
	if strictMeta[SessionMetadataPermissionMode] != string(SessionPermissionModeStrict) || strictMeta["keep"] != "yes" {
		t.Fatalf("strict metadata = %#v", strictMeta)
	}
	if got := SessionPermissionModeFromSessionMetadata(strictMeta); got != SessionPermissionModeStrict {
		t.Fatalf("read strict mode = %q, want %q", got, SessionPermissionModeStrict)
	}

	autoMeta := PutSessionPermissionMode(strictMeta, SessionPermissionModeAuto)
	if got := SessionPermissionModeFromSessionMetadata(autoMeta); got != SessionPermissionModeAuto {
		t.Fatalf("read auto mode = %q, want %q", got, SessionPermissionModeAuto)
	}

	resetMeta := PutSessionPermissionMode(autoMeta, SessionPermissionModeStandard)
	if _, exists := resetMeta[SessionMetadataPermissionMode]; exists {
		t.Fatalf("standard mode should omit metadata key, got %#v", resetMeta)
	}
	if resetMeta["keep"] != "yes" {
		t.Fatalf("other metadata key was lost: %#v", resetMeta)
	}

	onlyMode := PutSessionPermissionMode(nil, SessionPermissionModeAuto)
	cleared := PutSessionPermissionMode(onlyMode, "")
	if cleared != nil {
		t.Fatalf("clearing sole metadata key should return nil, got %#v", cleared)
	}
}

func TestSessionPermissionModeOptionsMatchVocabularyAndReturnCopies(t *testing.T) {
	options := SessionPermissionModeOptions()
	if len(options) != 3 {
		t.Fatalf("options count = %d, want 3", len(options))
	}
	seen := map[SessionPermissionMode]bool{}
	for _, option := range options {
		mode := SessionPermissionMode(option.Value)
		if seen[mode] {
			t.Fatalf("duplicate option %q", option.Value)
		}
		seen[mode] = true
		if !IsSessionPermissionMode(mode) {
			t.Fatalf("option %q is not a valid vocabulary value", option.Value)
		}
		if option.Label == "" || option.Description == "" {
			t.Fatalf("option %q missing label or description: %#v", option.Value, option)
		}
	}
	for _, expected := range []SessionPermissionMode{
		SessionPermissionModeStrict,
		SessionPermissionModeStandard,
		SessionPermissionModeAuto,
	} {
		if !seen[expected] {
			t.Fatalf("vocabulary mode %q missing from options", expected)
		}
	}

	options[0].Label = "tampered"
	if SessionPermissionModeOptions()[0].Label == "tampered" {
		t.Fatal("SessionPermissionModeOptions must return a defensive copy")
	}
}
