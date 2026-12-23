package acpsystem

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func assertRealError(t *testing.T, err error, contextMsg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected non-nil error, got nil", contextMsg)
	}
	if strings.Contains(strings.ToLower(err.Error()), "not implemented") {
		t.Fatalf("%s: got stub not-implemented error: %v", contextMsg, err)
	}
}

func TestNDJSONTransportRoundTripAndLargePayload(t *testing.T) {
	ctx := context.Background()

	largeBlob := strings.Repeat("A", 300*1024) // > 256 KiB (far exceeds bufio.Scanner's 64 KiB token limit)
	frame1, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  MethodInitialize,
		Params:  json.RawMessage(`{"protocolVersion":1}`),
	})
	if err != nil {
		t.Fatalf("marshal frame1: %v", err)
	}
	frame2, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		Method:  MethodSessionUpdate,
		Params:  json.RawMessage(`{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk"}}`),
	})
	if err != nil {
		t.Fatalf("marshal frame2: %v", err)
	}
	largeParams, err := json.Marshal(map[string]any{
		"sessionId": "sess-1",
		"blob":      largeBlob,
	})
	if err != nil {
		t.Fatalf("marshal large params: %v", err)
	}
	frame3, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`2`),
		Method:  MethodSessionPrompt,
		Params:  largeParams,
	})
	if err != nil {
		t.Fatalf("marshal frame3: %v", err)
	}
	if len(frame3) <= 256*1024 {
		t.Fatalf("expected large payload > 256 KiB, got %d bytes", len(frame3))
	}

	var written bytes.Buffer
	writerTransport := NewNDJSONTransport(bytes.NewReader(nil), &written, DefaultMaxFrameBytes)
	for i, frame := range [][]byte{frame1, frame2, frame3} {
		if err := writerTransport.WriteMessage(ctx, frame); err != nil {
			t.Fatalf("WriteMessage frame %d failed: %v", i, err)
		}
	}
	if err := writerTransport.Close(); err != nil {
		t.Fatalf("Close writer transport: %v", err)
	}

	// Verify direct round-trip of written NDJSON frames.
	directReader := NewNDJSONTransport(bytes.NewReader(written.Bytes()), io.Discard, DefaultMaxFrameBytes)
	expectedFrames := [][]byte{frame1, frame2, frame3}
	for i, want := range expectedFrames {
		got, err := directReader.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("direct ReadMessage frame %d failed: %v", i, err)
		}
		if !bytes.Equal(bytes.TrimSpace(got), want) {
			t.Fatalf("direct frame %d mismatch: got len=%d want len=%d", i, len(got), len(want))
		}
	}
	if _, err := directReader.ReadMessage(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after direct frames, got %v", err)
	}

	// Verify blank lines and CRLF blank lines are ignored while reading frames including >256 KiB payload.
	var withBlanks bytes.Buffer
	withBlanks.WriteString("\n   \n\r\n")
	withBlanks.Write(frame1)
	withBlanks.WriteString("\n\n\t \n")
	withBlanks.Write(frame2)
	withBlanks.WriteString("\r\n\r\n")
	withBlanks.Write(frame3)
	withBlanks.WriteString("\n   \n")

	blankReader := NewNDJSONTransport(&withBlanks, io.Discard, DefaultMaxFrameBytes)
	for i, want := range expectedFrames {
		got, err := blankReader.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("ReadMessage with blanks frame %d failed: %v", i, err)
		}
		if !bytes.Equal(bytes.TrimSpace(got), want) {
			t.Fatalf("frame %d mismatch with blanks: got len=%d want len=%d", i, len(got), len(want))
		}
	}
	if _, err := blankReader.ReadMessage(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after trailing blank lines, got %v", err)
	}
	if err := blankReader.Close(); err != nil {
		t.Fatalf("Close reader transport: %v", err)
	}
}

func TestNDJSONTransportRejectsOversizedFrame(t *testing.T) {
	ctx := context.Background()
	const maxFrameBytes = 64

	smallFrame := `{"jsonrpc":"2.0","method":"ping"}`
	if len(smallFrame) >= maxFrameBytes {
		t.Fatalf("test setup invalid: smallFrame length %d >= %d", len(smallFrame), maxFrameBytes)
	}
	oversizedFrame := `{"jsonrpc":"2.0","method":"_eucli/big","params":{"blob":"` + strings.Repeat("x", 80) + `"}}`
	if len(oversizedFrame) <= maxFrameBytes {
		t.Fatalf("test setup invalid: oversizedFrame length %d <= %d", len(oversizedFrame), maxFrameBytes)
	}

	input := smallFrame + "\n" + oversizedFrame + "\n"
	tr := NewNDJSONTransport(strings.NewReader(input), io.Discard, maxFrameBytes)

	got, err := tr.ReadMessage(ctx)
	if err != nil {
		t.Fatalf("expected small frame within maxFrameBytes to succeed, got error: %v", err)
	}
	if string(bytes.TrimSpace(got)) != smallFrame {
		t.Fatalf("unexpected small frame payload: got %q want %q", string(got), smallFrame)
	}

	_, err = tr.ReadMessage(ctx)
	assertRealError(t, err, "oversized frame read")
	if errors.Is(err, io.EOF) {
		t.Fatalf("expected frame-size error, got io.EOF")
	}
}

func TestNDJSONTransportConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	const workers = 20

	var buf bytes.Buffer
	tr := NewNDJSONTransport(bytes.NewReader(nil), &buf, DefaultMaxFrameBytes)

	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	blob := strings.Repeat("z", 256)

	for i := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			params, err := json.Marshal(map[string]any{
				"worker": workerID,
				"blob":   blob,
			})
			if err != nil {
				errCh <- err
				return
			}
			payload, err := json.Marshal(RPCMessage{
				JSONRPC: "2.0",
				Method:  MethodSessionUpdate,
				Params:  params,
			})
			if err != nil {
				errCh <- err
				return
			}
			<-start
			if err := tr.WriteMessage(ctx, payload); err != nil {
				errCh <- err
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent WriteMessage error: %v", err)
	}

	raw := strings.TrimRight(buf.String(), "\n")
	if raw == "" {
		t.Fatalf("expected %d written JSON lines, got empty buffer", workers)
	}
	lines := strings.Split(raw, "\n")
	if len(lines) != workers {
		t.Fatalf("expected %d JSON lines, got %d", workers, len(lines))
	}

	seen := make(map[int]bool, workers)
	for idx, line := range lines {
		var msg RPCMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("line %d is not valid JSON: %v (line=%q)", idx, err, line)
		}
		if msg.JSONRPC != "2.0" || msg.Method != MethodSessionUpdate {
			t.Fatalf("line %d unexpected envelope: %+v", idx, msg)
		}
		var params struct {
			Worker int    `json:"worker"`
			Blob   string `json:"blob"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			t.Fatalf("line %d invalid params: %v", idx, err)
		}
		if params.Blob != blob {
			t.Fatalf("line %d corrupted blob: got len=%d want len=%d", idx, len(params.Blob), len(blob))
		}
		if seen[params.Worker] {
			t.Fatalf("duplicate worker ID %d found in output", params.Worker)
		}
		seen[params.Worker] = true
	}
	if len(seen) != workers {
		t.Fatalf("expected %d unique worker messages, got %d", workers, len(seen))
	}
}

func TestWebSocketTransportRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const messageCount = 8
	upgrader := websocket.Upgrader{}

	serverErrCh := make(chan error, 1)
	serverReceivedCh := make(chan []string, 1)
	serverClosedCh := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverErrCh <- err
			return
		}
		tr := NewWebSocketTransport(conn)
		defer tr.Close()

		var wg sync.WaitGroup
		writeErrCh := make(chan error, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range messageCount {
				payload, err := json.Marshal(RPCMessage{
					JSONRPC: "2.0",
					Method:  MethodSessionUpdate,
					Params:  json.RawMessage(`{"seq":` + jsonNumber(i) + `}`),
				})
				if err != nil {
					writeErrCh <- err
					return
				}
				if err := tr.WriteMessage(ctx, payload); err != nil {
					writeErrCh <- err
					return
				}
			}
		}()

		received := make([]string, 0, messageCount)
		for range messageCount {
			msg, err := tr.ReadMessage(ctx)
			if err != nil {
				serverErrCh <- err
				wg.Wait()
				return
			}
			received = append(received, string(msg))
		}

		wg.Wait()
		select {
		case err := <-writeErrCh:
			serverErrCh <- err
			return
		default:
		}

		serverReceivedCh <- received

		// Wait for client Close() to terminate server ReadMessage cleanly.
		_, closeErr := tr.ReadMessage(ctx)
		serverClosedCh <- closeErr
	}))
	defer srv.Close()
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial test websocket server: %v", err)
	}

	clientTr := NewWebSocketTransport(conn)
	defer clientTr.Close()

	// Send concurrently from multiple goroutines while reading server notifications on the main goroutine.
	start := make(chan struct{})
	clientWriteErrCh := make(chan error, messageCount)
	var writeWG sync.WaitGroup
	for i := range messageCount {
		writeWG.Add(1)
		go func(seq int) {
			defer writeWG.Done()
			payload, err := json.Marshal(RPCMessage{
				JSONRPC: "2.0",
				ID:      json.RawMessage(jsonNumber(seq + 1)),
				Method:  MethodSessionPrompt,
				Params:  json.RawMessage(`{"seq":` + jsonNumber(seq) + `}`),
			})
			if err != nil {
				clientWriteErrCh <- err
				return
			}
			<-start
			if err := clientTr.WriteMessage(ctx, payload); err != nil {
				clientWriteErrCh <- err
			}
		}(i)
	}
	close(start)

	clientGotSeq := make(map[int]bool, messageCount)
	for range messageCount {
		raw, err := clientTr.ReadMessage(ctx)
		if err != nil {
			t.Fatalf("client ReadMessage failed: %v", err)
		}
		var msg RPCMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("client received invalid JSON: %v", err)
		}
		var params struct {
			Seq int `json:"seq"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			t.Fatalf("client invalid params: %v", err)
		}
		clientGotSeq[params.Seq] = true
	}
	writeWG.Wait()
	close(clientWriteErrCh)
	for err := range clientWriteErrCh {
		t.Fatalf("client concurrent WriteMessage failed: %v", err)
	}
	if len(clientGotSeq) != messageCount {
		t.Fatalf("expected %d distinct server messages on client, got %d", messageCount, len(clientGotSeq))
	}

	select {
	case err := <-serverErrCh:
		t.Fatalf("server transport error: %v", err)
	case received := <-serverReceivedCh:
		if len(received) != messageCount {
			t.Fatalf("expected server to receive %d messages, got %d", messageCount, len(received))
		}
		serverGotSeq := make(map[int]bool, messageCount)
		for _, raw := range received {
			var msg RPCMessage
			if err := json.Unmarshal([]byte(raw), &msg); err != nil {
				t.Fatalf("server received invalid JSON: %v", err)
			}
			var params struct {
				Seq int `json:"seq"`
			}
			if err := json.Unmarshal(msg.Params, &params); err != nil {
				t.Fatalf("server invalid params: %v", err)
			}
			serverGotSeq[params.Seq] = true
		}
		if len(serverGotSeq) != messageCount {
			t.Fatalf("expected %d distinct client messages on server, got %d", messageCount, len(serverGotSeq))
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server messages: %v", ctx.Err())
	}

	if err := clientTr.Close(); err != nil {
		t.Fatalf("client Close failed: %v", err)
	}

	select {
	case closeErr := <-serverClosedCh:
		if closeErr == nil {
			t.Fatalf("expected server ReadMessage to return error after client Close")
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server to observe clean Close: %v", ctx.Err())
	}
}

func TestRelayStdioToWebSocketBidirectional(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const wantKey = "acp-bearer-secret-42"
	upgrader := websocket.Upgrader{}

	clientPromptJSON := `{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s-1","prompt":[{"type":"text","text":"hello"}]}}`
	serverUpdateJSON := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"working"}}}}`
	serverPermReqJSON := `{"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"sessionId":"s-1","toolCall":{"toolCallId":"tc-1","title":"shell_command"},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"}]}}`
	clientPermReplyJSON := `{"jsonrpc":"2.0","id":99,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`

	serverErrCh := make(chan error, 1)
	serverAuthCh := make(chan string, 1)
	serverPromptCh := make(chan string, 1)
	serverPermReplyCh := make(chan string, 1)
	serverDoneCh := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(serverDoneCh)
		authHeader := r.Header.Get("Authorization")
		serverAuthCh <- authHeader
		if authHeader != "Bearer "+wantKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverErrCh <- err
			return
		}
		defer conn.Close()

		// (a) Read client->server JSON-RPC prompt.
		_, promptMsg, err := conn.ReadMessage()
		if err != nil {
			serverErrCh <- err
			return
		}
		serverPromptCh <- string(promptMsg)

		// (b) Send server->client notification AND server->client permission request.
		if err := conn.WriteMessage(websocket.TextMessage, []byte(serverUpdateJSON)); err != nil {
			serverErrCh <- err
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(serverPermReqJSON)); err != nil {
			serverErrCh <- err
			return
		}

		// (c) Read client reply to permission request.
		_, permReplyMsg, err := conn.ReadMessage()
		if err != nil {
			serverErrCh <- err
			return
		}
		serverPermReplyCh <- string(permReplyMsg)

		// (d) Drain until relay closes the WebSocket after stdin EOF.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	defer cancel()

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	defer stdinW.Close()
	defer stdoutR.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	relayErrCh := make(chan error, 1)
	go func() {
		err := RelayStdioToWebSocket(ctx, stdinR, stdoutW, wsURL, wantKey)
		relayErrCh <- err
		_ = stdoutW.Close()
		_ = stdinR.Close()
	}()

	// Helper goroutine to read NDJSON lines from stdout without blocking select loops.
	type lineResult struct {
		line string
		err  error
	}
	stdoutLines := make(chan lineResult, 4)
	go func() {
		reader := bufio.NewReader(stdoutR)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					stdoutLines <- lineResult{line: trimmed}
				}
				stdoutLines <- lineResult{err: err}
				return
			}
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				stdoutLines <- lineResult{line: trimmed}
			}
		}
	}()

	// (a) Send client->server prompt line over stdin.
	if _, err := io.WriteString(stdinW, clientPromptJSON+"\n"); err != nil {
		select {
		case relayErr := <-relayErrCh:
			t.Fatalf("RelayStdioToWebSocket exited early before stdin write: %v", relayErr)
		default:
			t.Fatalf("write prompt to stdin pipe: %v", err)
		}
	}

	select {
	case relayErr := <-relayErrCh:
		t.Fatalf("RelayStdioToWebSocket exited unexpectedly: %v", relayErr)
	case auth := <-serverAuthCh:
		if auth != "Bearer "+wantKey {
			t.Fatalf("unexpected Authorization header: got %q want %q", auth, "Bearer "+wantKey)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server auth header: %v", ctx.Err())
	}

	select {
	case relayErr := <-relayErrCh:
		t.Fatalf("RelayStdioToWebSocket exited unexpectedly: %v", relayErr)
	case srvErr := <-serverErrCh:
		t.Fatalf("server error: %v", srvErr)
	case gotPrompt := <-serverPromptCh:
		assertJSONEqual(t, gotPrompt, clientPromptJSON, "client->server prompt")
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server to receive prompt: %v", ctx.Err())
	}

	// (b) Assert server->client notification and session/request_permission arrive as NDJSON lines on stdout.
	for i, wantJSON := range []string{serverUpdateJSON, serverPermReqJSON} {
		select {
		case relayErr := <-relayErrCh:
			t.Fatalf("RelayStdioToWebSocket exited before stdout line %d: %v", i, relayErr)
		case srvErr := <-serverErrCh:
			t.Fatalf("server error before stdout line %d: %v", i, srvErr)
		case res := <-stdoutLines:
			if res.err != nil {
				t.Fatalf("reading stdout line %d failed: %v", i, res.err)
			}
			assertJSONEqual(t, res.line, wantJSON, "server->client stdout frame")
		case <-ctx.Done():
			t.Fatalf("timed out waiting for stdout line %d: %v", i, ctx.Err())
		}
	}

	// (c) Send client permission reply on stdin and verify it arrives intact on WS.
	if _, err := io.WriteString(stdinW, clientPermReplyJSON+"\n"); err != nil {
		t.Fatalf("write permission reply to stdin pipe: %v", err)
	}

	select {
	case relayErr := <-relayErrCh:
		t.Fatalf("RelayStdioToWebSocket exited before server got permission reply: %v", relayErr)
	case srvErr := <-serverErrCh:
		t.Fatalf("server error waiting for permission reply: %v", srvErr)
	case gotReply := <-serverPermReplyCh:
		assertJSONEqual(t, gotReply, clientPermReplyJSON, "client->server permission reply")
	case <-ctx.Done():
		t.Fatalf("timed out waiting for server to receive permission reply: %v", ctx.Err())
	}

	// (d) Close stdin and verify RelayStdioToWebSocket exits cleanly with nil error.
	if err := stdinW.Close(); err != nil {
		t.Fatalf("close stdin writer: %v", err)
	}

	select {
	case relayErr := <-relayErrCh:
		if relayErr != nil {
			t.Fatalf("expected clean nil exit on stdin EOF, got: %v", relayErr)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for RelayStdioToWebSocket to exit after stdin close: %v", ctx.Err())
	}

	select {
	case <-serverDoneCh:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for websocket server handler to finish: %v", ctx.Err())
	}
	select {
	case srvErr := <-serverErrCh:
		t.Fatalf("unexpected server error: %v", srvErr)
	default:
	}
}

func TestRelayStdioToWebSocketFailsFastWhenUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	closedAddr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close ephemeral listener: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws://" + closedAddr + "/ws/acp"
	err = RelayStdioToWebSocket(ctx, strings.NewReader(""), io.Discard, wsURL, "unused-key")
	assertRealError(t, err, "unreachable websocket relay")
	if ctx.Err() != nil {
		t.Fatalf("expected RelayStdioToWebSocket to fail fast rather than hit context deadline, ctx.Err()=%v, err=%v", ctx.Err(), err)
	}
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func assertJSONEqual(t *testing.T, gotRaw string, wantRaw string, label string) {
	t.Helper()
	var gotVal any
	if err := json.Unmarshal([]byte(gotRaw), &gotVal); err != nil {
		t.Fatalf("%s: got invalid JSON %q: %v", label, gotRaw, err)
	}
	var wantVal any
	if err := json.Unmarshal([]byte(wantRaw), &wantVal); err != nil {
		t.Fatalf("%s: want invalid JSON %q: %v", label, wantRaw, err)
	}
	gotCanon, err := json.Marshal(gotVal)
	if err != nil {
		t.Fatalf("%s: canonicalize got: %v", label, err)
	}
	wantCanon, err := json.Marshal(wantVal)
	if err != nil {
		t.Fatalf("%s: canonicalize want: %v", label, err)
	}
	if !bytes.Equal(gotCanon, wantCanon) {
		t.Fatalf("%s mismatch:\n got: %s\nwant: %s", label, string(gotCanon), string(wantCanon))
	}
}
