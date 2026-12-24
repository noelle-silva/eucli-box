package types

import (
	"reflect"
	"testing"
)

func TestStandardToolCapabilitiesAreCompleteAndIsomorphic(t *testing.T) {
	specs := StandardToolCapabilities()
	if len(specs) < 11 {
		t.Fatalf("expected at least 11 standard capabilities, got %d", len(specs))
	}
	requiredKeys := []string{
		ToolCapabilityGrantKey(ToolCapabilityWorkspace, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilityWorkspaceIdentity, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilityWorkspaceDirectory, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilitySessionState, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilitySessionDirectory, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilitySessionMessages, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilitySessionMessage, ToolCapabilityAccessWrite),
		ToolCapabilityGrantKey(ToolCapabilitySessionAttachments, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilitySessionAttachments, ToolCapabilityAccessWrite),
		ToolCapabilityGrantKey(ToolCapabilitySessionAttachments, ToolCapabilityAccessReference),
		ToolCapabilityGrantKey(ToolCapabilityRoleDirectory, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilityRoleProfile, ToolCapabilityAccessRead),
		ToolCapabilityGrantKey(ToolCapabilityToolConfirmation, ToolCapabilityAccessWrite),
	}
	byKey := make(map[string]ToolCapabilitySpec, len(specs))
	for _, spec := range specs {
		key := ToolCapabilityGrantKey(spec.ID, spec.Access)
		if _, dup := byKey[key]; dup {
			t.Fatalf("duplicate standard capability spec: %s", key)
		}
		if spec.Domain == "" {
			t.Fatalf("spec %s must declare domain", key)
		}
		if spec.Delivery != ToolCapabilityDeliveryInject && spec.Delivery != ToolCapabilityDeliveryRequest && spec.Delivery != ToolCapabilityDeliveryBoth {
			t.Fatalf("spec %s has invalid delivery %q", key, spec.Delivery)
		}
		if !ToolCapabilityGrantRequired(spec.ID, spec.Access) {
			t.Fatalf("all standard capabilities must be governed uniformly by permission layer: %s", key)
		}
		byKey[key] = spec
	}
	for _, key := range requiredKeys {
		if _, ok := byKey[key]; !ok {
			t.Fatalf("missing required standard capability spec: %s", key)
		}
	}
}

func TestDecorateToolCapabilitiesDerivesHostMetadata(t *testing.T) {
	input := []ToolCapability{
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径"},
		{ID: ToolCapabilityWorkspaceIdentity, Access: ToolCapabilityAccessRead, Name: "工作区标识"},
		{ID: ToolCapabilitySessionMessages, Access: ToolCapabilityAccessRead, Name: "读取会话消息"},
	}
	decorated := DecorateToolCapabilities(input)
	if len(decorated) != len(input) {
		t.Fatalf("len = %d, want %d", len(decorated), len(input))
	}
	if input[0].GrantRequired || input[0].Domain != "" || input[0].Delivery != "" {
		t.Fatalf("DecorateToolCapabilities must not mutate input slice: %#v", input[0])
	}
	if !decorated[0].GrantRequired || decorated[0].Domain != ToolCapabilityDomainWorkspace || decorated[0].Delivery != ToolCapabilityDeliveryBoth {
		t.Fatalf("decorated[0] = %#v", decorated[0])
	}
	if !decorated[1].GrantRequired || decorated[1].Domain != ToolCapabilityDomainWorkspace || decorated[1].Delivery != ToolCapabilityDeliveryInject {
		t.Fatalf("decorated[1] = %#v", decorated[1])
	}
	if !decorated[2].GrantRequired || decorated[2].Domain != ToolCapabilityDomainSession || decorated[2].Delivery != ToolCapabilityDeliveryRequest {
		t.Fatalf("decorated[2] = %#v", decorated[2])
	}
}

func TestHasDeclaredCapabilityGrantFlagsRejectsForgedHostMetadata(t *testing.T) {
	if HasDeclaredCapabilityGrantFlags([]ToolCapability{{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径"}}) {
		t.Fatal("clean capability declaration must pass")
	}
	for _, forged := range []ToolCapability{
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径", GrantRequired: true},
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径", Domain: ToolCapabilityDomainWorkspace},
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径", Delivery: ToolCapabilityDeliveryInject},
	} {
		if !HasDeclaredCapabilityGrantFlags([]ToolCapability{forged}) {
			t.Fatalf("forged host metadata must be rejected: %#v", forged)
		}
	}
}

func TestToolCapabilityDefaultAllowAndExplicitDisable(t *testing.T) {
	wsKey := ToolCapabilityGrantKey(ToolCapabilityWorkspace, ToolCapabilityAccessRead)
	msgKey := ToolCapabilityGrantKey(ToolCapabilitySessionMessages, ToolCapabilityAccessRead)
	unDeclaredKey := ToolCapabilityGrantKey(ToolCapabilityRoleProfile, ToolCapabilityAccessRead)

	tool := ToolDefinition{
		Capabilities: []ToolCapability{
			{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径"},
			{ID: ToolCapabilitySessionMessages, Access: ToolCapabilityAccessRead, Name: "读取会话消息"},
		},
	}
	// 默认全开：未设置任何禁用项时，所有已声明能力均允许，未声明能力不允许。
	if !ToolCapabilityGranted(tool, ToolCapabilityWorkspace, ToolCapabilityAccessRead) {
		t.Fatal("declared inject capability must be allowed by default")
	}
	if !ToolCapabilityGranted(tool, ToolCapabilitySessionMessages, ToolCapabilityAccessRead) {
		t.Fatal("declared request capability must be allowed by default")
	}
	if ToolCapabilityGranted(tool, ToolCapabilityRoleProfile, ToolCapabilityAccessRead) {
		t.Fatal("undeclared capability must never be allowed")
	}

	// 显式关闭后，无论是注入还是索取均被拒绝；未声明键即使填 true 仍不允许。
	tool.CapabilityGrants = map[string]bool{
		wsKey:         false,
		msgKey:        true,
		unDeclaredKey: true,
	}
	if ToolCapabilityGranted(tool, ToolCapabilityWorkspace, ToolCapabilityAccessRead) {
		t.Fatal("explicitly disabled inject capability must be denied")
	}
	if !ToolCapabilityGranted(tool, ToolCapabilitySessionMessages, ToolCapabilityAccessRead) {
		t.Fatal("explicitly enabled capability must remain allowed")
	}
	if ToolCapabilityGranted(tool, ToolCapabilityRoleProfile, ToolCapabilityAccessRead) {
		t.Fatal("undeclared capability must never be granted even when map contains true")
	}

	resolved := ResolveToolCapabilityGrants(tool.Capabilities, tool.CapabilityGrants)
	wantResolved := map[string]bool{wsKey: false, msgKey: true}
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("ResolveToolCapabilityGrants = %#v, want %#v", resolved, wantResolved)
	}

	disabled := ExtractDisabledToolCapabilities(resolved)
	if !reflect.DeepEqual(disabled, []string{wsKey}) {
		t.Fatalf("ExtractDisabledToolCapabilities = %#v, want [%s]", disabled, wsKey)
	}
}

func TestToolCapabilitiesMatchSet(t *testing.T) {
	a := []ToolCapability{
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区"},
		{ID: ToolCapabilitySessionAttachments, Access: ToolCapabilityAccessWrite, Name: "写图"},
	}
	b := []ToolCapability{
		{ID: ToolCapabilitySessionAttachments, Access: ToolCapabilityAccessWrite, Name: "写入会话图片"},
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径"},
	}
	c := []ToolCapability{
		{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Name: "工作区路径"},
	}
	if !ToolCapabilitiesMatchSet(a, b) {
		t.Fatal("same capability set in different order must match")
	}
	if ToolCapabilitiesMatchSet(a, c) {
		t.Fatal("different capability sets must not match")
	}
	if !ToolCapabilitiesMatchSet(nil, []ToolCapability{}) {
		t.Fatal("empty capability sets must match")
	}
}
