package providerplugin

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	req := NewMessage(MessageHTTPRequest)
	req.RequestID = "req-1"
	req.InstanceID = "prov-1"
	req.ModelID = "deepseek-v3"
	req.Protocol = "openai"
	req.Stream = true
	req.BodyBase64 = "e30="

	if err := Write(enc, req); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	got, err := Read(json.NewDecoder(&buf))
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if got.ProtocolVersion != ProtocolVersion || got.Type != MessageHTTPRequest || got.RequestID != "req-1" || got.InstanceID != "prov-1" || !got.Stream {
		t.Fatalf("unexpected round-trip message: %+v", got)
	}
}

func TestValidateReadyRejectsMismatches(t *testing.T) {
	valid := NewMessage(MessageReady)
	valid.PluginID = "workbuddy"
	if err := ValidateReady(valid, "workbuddy"); err != nil {
		t.Fatalf("expected valid ready message, got %v", err)
	}

	wrongVersion := valid
	wrongVersion.ProtocolVersion = ProtocolVersion + 1
	if err := ValidateReady(wrongVersion, "workbuddy"); err == nil {
		t.Fatalf("expected version mismatch error")
	}

	wrongType := valid
	wrongType.Type = MessagePong
	if err := ValidateReady(wrongType, "workbuddy"); err == nil {
		t.Fatalf("expected message type mismatch error")
	}

	wrongID := valid
	wrongID.PluginID = "other"
	if err := ValidateReady(wrongID, "workbuddy"); err == nil {
		t.Fatalf("expected plugin id mismatch error")
	}
}
