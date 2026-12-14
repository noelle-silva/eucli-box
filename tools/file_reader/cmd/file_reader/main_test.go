package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-box/tools/file_reader/internal/toolcontrol"
	"eucli-box/tools/file_reader/internal/types"
)

func TestRunGracefulSearchTimeoutKeepsControlChannelAlive(t *testing.T) {
	root := t.TempDir()
	for d := 0; d < 25; d++ {
		for f := 0; f < 40; f++ {
			p := filepath.Join(root, fmt.Sprintf("d_%02d", d), fmt.Sprintf("f_%02d.txt", f))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("plain line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	token := "test-control-token"
	serverErrCh := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverErrCh <- acceptErr
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		dec := json.NewDecoder(conn)
		enc := json.NewEncoder(conn)

		var hello toolcontrol.Message
		if err := dec.Decode(&hello); err != nil {
			serverErrCh <- fmt.Errorf("decode hello: %w", err)
			return
		}
		if hello.Type != toolcontrol.MessageHello || hello.Token != token {
			serverErrCh <- fmt.Errorf("unexpected hello: %+v", hello)
			return
		}
		if err := enc.Encode(toolcontrol.Message{
			Version: toolcontrol.ProtocolVersion,
			Type:    toolcontrol.MessageReady,
			Token:   token,
		}); err != nil {
			serverErrCh <- fmt.Errorf("encode ready: %w", err)
			return
		}
		// Keep reading until the tool finishes cleanly.
		var msg toolcontrol.Message
		_ = dec.Decode(&msg)
		serverErrCh <- nil
	}()

	t.Setenv("EUCLI_TOOL_CONTROL_ADDR", listener.Addr().String())
	t.Setenv("EUCLI_TOOL_CONTROL_TOKEN", token)
	t.Setenv("EUCLI_TOOL_CONTROL_VERSION", "1")
	t.Setenv("EUCLI_TOOL_CONTROL_REQUIRED", "1")

	input := types.ToolExecutionInput{
		ActionID: "ctrl-timeout-test",
		ToolName: "file_reader",
		Arguments: map[string]any{
			"action":    "grep",
			"path":      ".",
			"query":     "never-match",
			"timeoutMs": 1,
		},
		DefaultConfig:        map[string]any{},
		HostWorkingDirectory: root,
		TimeoutMs:            1,
	}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}

	origStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	defer func() {
		os.Stdin = origStdin
		_ = r.Close()
	}()
	if _, err := bytes.NewReader(payload).WriteTo(w); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()

	output := run()
	if srvErr := <-serverErrCh; srvErr != nil {
		t.Fatalf("control server error: %v", srvErr)
	}
	if output.Status != types.ToolStatusSuccess {
		t.Fatalf("status = %s, error = %s (control channel must not fail graceful timeout)", output.Status, output.Error)
	}
	if output.Metadata["timedOut"] != true {
		t.Fatalf("expected timedOut=true, got %#v", output.Metadata)
	}
}
