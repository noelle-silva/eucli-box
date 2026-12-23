package acpsystem

import (
	"context"
	"encoding/json"
	"testing"
)

func TestExtensionRegistryMethodValidation(t *testing.T) {
	reg := NewExtensionRegistry()
	handler := func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage) (any, error) {
		return map[string]any{"pong": true}, nil
	}

	if err := reg.RegisterMethod("_eucli/ping", handler); err != nil {
		t.Fatalf("RegisterMethod(_eucli/ping) expected nil error, got: %v", err)
	}

	invalidCases := []struct {
		name    string
		method  string
		handler ExtensionMethodHandler
	}{
		{name: "empty_method", method: "", handler: handler},
		{name: "whitespace_method", method: "   ", handler: handler},
		{name: "standard_acp_method", method: MethodSessionNew, handler: handler},
		{name: "unprefixed_custom_method", method: "foo/bar", handler: handler},
		{name: "protocol_cancel_request", method: MethodProtocolCancelRequest, handler: handler},
		{name: "duplicate_method", method: "_eucli/ping", handler: handler},
		{name: "nil_handler", method: "_eucli/nil_handler", handler: nil},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := reg.RegisterMethod(tc.method, tc.handler)
			assertRealError(t, err, "RegisterMethod("+tc.method+")")
		})
	}
}

func TestExtensionRegistryNotificationValidation(t *testing.T) {
	reg := NewExtensionRegistry()
	handler := func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage) {}

	if err := reg.RegisterNotification("_eucli/event", handler); err != nil {
		t.Fatalf("RegisterNotification(_eucli/event) expected nil error, got: %v", err)
	}

	invalidCases := []struct {
		name    string
		method  string
		handler ExtensionNotificationHandler
	}{
		{name: "empty_notification", method: "", handler: handler},
		{name: "whitespace_notification", method: "   ", handler: handler},
		{name: "standard_acp_notification", method: MethodSessionUpdate, handler: handler},
		{name: "unprefixed_notification", method: "foo/event", handler: handler},
		{name: "dollar_reserved_notification", method: "$/cancel_request", handler: handler},
		{name: "dollar_custom_notification", method: "$/custom", handler: handler},
		{name: "duplicate_notification", method: "_eucli/event", handler: handler},
		{name: "nil_handler", method: "_eucli/nil_event", handler: nil},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := reg.RegisterNotification(tc.method, tc.handler)
			assertRealError(t, err, "RegisterNotification("+tc.method+")")
		})
	}
}

func TestExtensionRegistryCapabilitiesAdvertisement(t *testing.T) {
	reg := NewExtensionRegistry()
	if meta := reg.CapabilitiesMeta(); len(meta) != 0 {
		t.Fatalf("expected empty CapabilitiesMeta on new registry, got %#v", meta)
	}

	inputValue := map[string]any{
		"version": 1,
		"nested": map[string]any{
			"enabled": true,
		},
		"items": []any{"a"},
	}
	if err := reg.AdvertiseCapability("com.eucli/box", inputValue); err != nil {
		t.Fatalf("AdvertiseCapability(com.eucli/box) expected nil error, got: %v", err)
	}

	// Mutating the caller's original map after registration must not affect stored metadata.
	inputValue["version"] = 999
	inputValue["nested"].(map[string]any)["enabled"] = false
	inputValue["items"].([]any)[0] = "corrupted"

	meta1 := reg.CapabilitiesMeta()
	rawEntry1, ok := meta1["com.eucli/box"]
	if !ok {
		t.Fatalf("CapabilitiesMeta missing key com.eucli/box: %#v", meta1)
	}
	entry1, ok := rawEntry1.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any for com.eucli/box, got %T", rawEntry1)
	}
	assertCapabilityVersionOne(t, entry1["version"])
	if nested1, ok := entry1["nested"].(map[string]any); !ok || nested1["enabled"] != true {
		t.Fatalf("expected isolated nested.enabled=true after caller mutation, got %#v", entry1["nested"])
	}
	if items1, ok := entry1["items"].([]any); !ok || len(items1) != 1 || items1[0] != "a" {
		t.Fatalf("expected isolated items=[\"a\"] after caller mutation, got %#v", entry1["items"])
	}

	// Mutating the returned CapabilitiesMeta (top-level and nested) must not affect subsequent calls.
	meta1["injected"] = "should-not-leak"
	entry1["version"] = 42
	entry1["nested"].(map[string]any)["enabled"] = false
	entry1["items"].([]any)[0] = "tampered"

	meta2 := reg.CapabilitiesMeta()
	if _, leaked := meta2["injected"]; leaked {
		t.Fatalf("top-level mutation leaked into CapabilitiesMeta: %#v", meta2)
	}
	entry2, ok := meta2["com.eucli/box"].(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any for com.eucli/box on second read, got %#v", meta2["com.eucli/box"])
	}
	assertCapabilityVersionOne(t, entry2["version"])
	if nested2, ok := entry2["nested"].(map[string]any); !ok || nested2["enabled"] != true {
		t.Fatalf("nested map mutation leaked into CapabilitiesMeta: %#v", entry2["nested"])
	}
	if items2, ok := entry2["items"].([]any); !ok || len(items2) != 1 || items2[0] != "a" {
		t.Fatalf("nested slice mutation leaked into CapabilitiesMeta: %#v", entry2["items"])
	}

	invalidKeys := []struct {
		name string
		key  string
	}{
		{name: "empty_key", key: ""},
		{name: "whitespace_key", key: "   "},
		{name: "unprefixed_key", key: "box"},
		{name: "bare_agentclientprotocol", key: "agentclientprotocol"},
		{name: "unprefixed_agentclientprotocol_path", key: "agentclientprotocol/foo"},
		{name: "io_agentclientprotocol", key: "io.agentclientprotocol/foo"},
		{name: "com_agentclientprotocol", key: "com.agentclientprotocol/bar"},
		{name: "mixed_case_agentclientprotocol", key: "IO.AgentClientProtocol/baz"},
		{name: "duplicate_key", key: "com.eucli/box"},
	}

	for _, tc := range invalidKeys {
		t.Run(tc.name, func(t *testing.T) {
			err := reg.AdvertiseCapability(tc.key, map[string]any{"version": 1})
			assertRealError(t, err, "AdvertiseCapability("+tc.key+")")
		})
	}
}

func assertCapabilityVersionOne(t *testing.T, v any) {
	t.Helper()
	switch n := v.(type) {
	case int:
		if n != 1 {
			t.Fatalf("expected version=1, got int(%d)", n)
		}
	case float64:
		if n != 1 {
			t.Fatalf("expected version=1, got float64(%v)", n)
		}
	default:
		t.Fatalf("expected numeric version=1, got %T (%#v)", v, v)
	}
}
