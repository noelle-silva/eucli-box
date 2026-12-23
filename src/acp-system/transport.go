package acpsystem

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// DefaultMaxFrameBytes 是单条 JSON-RPC 消息的最大允许字节数（32 MiB，容纳图片附件）。
const DefaultMaxFrameBytes = 32 * 1024 * 1024

const (
	ndjsonMaxReadBuffer = 64 * 1024
	wsCloseWriteTimeout = 500 * time.Millisecond
)

// Transport 抽象单条双向 JSON-RPC 消息帧通道（可由 stdio NDJSON、WebSocket 或内存管道实现）。
type Transport interface {
	ReadMessage(ctx context.Context) ([]byte, error)
	WriteMessage(ctx context.Context, payload []byte) error
	Close() error
}

// NewNDJSONTransport 创建基于行分隔 JSON 的传输通道。
func NewNDJSONTransport(reader io.Reader, writer io.Writer, maxFrameBytes int) Transport {
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxFrameBytes
	}
	src := reader
	if src == nil {
		src = bytes.NewReader(nil)
	}
	bufSize := min(maxFrameBytes+2, ndjsonMaxReadBuffer)
	return &ndjsonTransport{
		reader:        bufio.NewReaderSize(src, bufSize),
		rawReader:     reader,
		rawWriter:     writer,
		maxFrameBytes: maxFrameBytes,
	}
}

type ndjsonTransport struct {
	readMu        sync.Mutex
	writeMu       sync.Mutex
	reader        *bufio.Reader
	rawReader     io.Reader
	rawWriter     io.Writer
	maxFrameBytes int

	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func (t *ndjsonTransport) ReadMessage(ctx context.Context) ([]byte, error) {
	t.readMu.Lock()
	defer t.readMu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if t.closed.Load() {
			return nil, io.ErrClosedPipe
		}
		line, err := readBoundedLine(t.reader, t.maxFrameBytes)
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		return trimmed, nil
	}
}

func (t *ndjsonTransport) WriteMessage(ctx context.Context, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.closed.Load() {
		return io.ErrClosedPipe
	}
	if t.rawWriter == nil {
		return errors.New("acp transport: writer is nil")
	}

	frame, err := encodeNDJSONFrame(payload)
	if err != nil {
		return err
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if t.closed.Load() {
		return io.ErrClosedPipe
	}
	_, err = t.rawWriter.Write(frame)
	return err
}

func (t *ndjsonTransport) Close() error {
	t.closeOnce.Do(func() {
		t.closed.Store(true)
		t.closeErr = closeReaderWriter(t.rawReader, t.rawWriter)
	})
	return t.closeErr
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(line)+len(frag) > maxBytes+1 {
				return nil, fmt.Errorf("acp transport: frame exceeds max size of %d bytes", maxBytes)
			}
			line = append(line, frag...)
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return finalizeBoundedLine(line, frag, errors.Is(err, io.EOF), maxBytes)
	}
}

func finalizeBoundedLine(prefix []byte, frag []byte, atEOF bool, maxBytes int) ([]byte, error) {
	if len(prefix) == 0 && atEOF && len(frag) == 0 {
		return nil, io.EOF
	}
	if len(prefix) > 0 {
		combined := trimLineEnding(append(prefix, frag...))
		if len(combined) > maxBytes {
			return nil, fmt.Errorf("acp transport: frame exceeds max size of %d bytes", maxBytes)
		}
		return combined, nil
	}
	trimmed := trimLineEnding(frag)
	if len(trimmed) > maxBytes {
		return nil, fmt.Errorf("acp transport: frame exceeds max size of %d bytes", maxBytes)
	}
	out := make([]byte, len(trimmed))
	copy(out, trimmed)
	return out, nil
}

func trimLineEnding(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte{'\n'})
	return bytes.TrimSuffix(b, []byte{'\r'})
}

func encodeNDJSONFrame(payload []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, errors.New("acp transport: empty frame payload")
	}
	if bytes.ContainsAny(trimmed, "\r\n") {
		var compact bytes.Buffer
		if err := json.Compact(&compact, trimmed); err != nil {
			return nil, fmt.Errorf("acp transport: payload must be single-line JSON: %w", err)
		}
		trimmed = compact.Bytes()
	}
	frame := make([]byte, len(trimmed)+1)
	copy(frame, trimmed)
	frame[len(trimmed)] = '\n'
	return frame, nil
}

func closeReaderWriter(r io.Reader, w io.Writer) error {
	rCloser, hasR := r.(io.Closer)
	wCloser, hasW := w.(io.Closer)

	var firstErr error
	if hasR {
		firstErr = rCloser.Close()
	}
	if !hasW || (hasR && sameCloser(rCloser, wCloser)) {
		return firstErr
	}
	err := wCloser.Close()
	if firstErr == nil {
		return err
	}
	return firstErr
}

func sameCloser(a io.Closer, b io.Closer) bool {
	ta := reflect.TypeOf(a)
	tb := reflect.TypeOf(b)
	if ta == nil || ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

// NewWebSocketTransport 创建基于 WebSocket 文本帧的传输通道。
func NewWebSocketTransport(conn *websocket.Conn) Transport {
	if conn != nil {
		conn.SetReadLimit(DefaultMaxFrameBytes)
	}
	return &wsTransport{conn: conn}
}

type wsTransport struct {
	conn    *websocket.Conn
	readMu  sync.Mutex
	writeMu sync.Mutex

	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func (t *wsTransport) ReadMessage(ctx context.Context) ([]byte, error) {
	if t.conn == nil {
		return nil, io.ErrClosedPipe
	}
	t.readMu.Lock()
	defer t.readMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.closed.Load() {
		return nil, io.ErrClosedPipe
	}

	stopWatch := t.watchReadContext(ctx)
	defer stopWatch()

	return t.readNextFrame(ctx)
}

func (t *wsTransport) watchReadContext(ctx context.Context) func() {
	var done atomic.Bool
	var mu sync.Mutex
	stopCancel := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if !done.Load() {
			_ = t.conn.SetReadDeadline(time.Now())
		}
	})
	return func() {
		mu.Lock()
		done.Store(true)
		mu.Unlock()
		stopCancel()
		if ctx.Err() == nil && !t.closed.Load() {
			_ = t.conn.SetReadDeadline(time.Time{})
		}
	}
}

func (t *wsTransport) readNextFrame(ctx context.Context) ([]byte, error) {
	for {
		msgType, payload, err := t.conn.ReadMessage()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		trimmed := bytes.TrimSpace(payload)
		if len(trimmed) == 0 {
			continue
		}
		return trimmed, nil
	}
}

func (t *wsTransport) WriteMessage(ctx context.Context, payload []byte) error {
	if t.conn == nil {
		return io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return errors.New("acp transport: empty websocket payload")
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if t.closed.Load() {
		return io.ErrClosedPipe
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = t.conn.SetWriteDeadline(deadline)
		defer func() { _ = t.conn.SetWriteDeadline(time.Time{}) }()
	}
	return t.conn.WriteMessage(websocket.TextMessage, trimmed)
}

func (t *wsTransport) Close() error {
	t.closeOnce.Do(func() {
		t.closed.Store(true)
		if t.conn == nil {
			return
		}
		t.writeMu.Lock()
		_ = t.conn.SetWriteDeadline(time.Now().Add(wsCloseWriteTimeout))
		_ = t.conn.WriteMessage(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		)
		t.writeMu.Unlock()
		t.closeErr = t.conn.Close()
	})
	return t.closeErr
}

// RelayStdioToWebSocket 把外部 ACP 客户端的 stdio NDJSON 管道实时桥接到运行中单实例盒子的 /ws/acp 入口。
func RelayStdioToWebSocket(ctx context.Context, stdin io.Reader, stdout io.Writer, wsURL string, bearerKey string) error {
	conn, err := dialRelayWebSocket(ctx, wsURL, bearerKey)
	if err != nil {
		return err
	}

	relayCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	wsTr := NewWebSocketTransport(conn)
	stdioTr := NewNDJSONTransport(stdin, writerOnly{w: stdout}, DefaultMaxFrameBytes)
	defer func() { _ = wsTr.Close() }()

	stopWatch := context.AfterFunc(relayCtx, func() {
		_ = wsTr.Close()
		_ = stdioTr.Close()
	})
	defer stopWatch()

	var stdinEOF atomic.Bool
	var stdinErr error
	var wsErr error
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		stdinErr = pumpStdioToWS(relayCtx, stdioTr, wsTr, &stdinEOF, cancel)
	}()
	go func() {
		defer wg.Done()
		wsErr = pumpWSToStdio(relayCtx, wsTr, stdioTr, cancel)
	}()

	wg.Wait()
	return selectRelayError(ctx, stdinEOF.Load(), stdinErr, wsErr)
}

func dialRelayWebSocket(ctx context.Context, wsURL string, bearerKey string) (*websocket.Conn, error) {
	wsURL = strings.TrimSpace(wsURL)
	if wsURL == "" {
		return nil, errors.New("acp relay: websocket URL is required")
	}

	headers := http.Header{}
	if key := strings.TrimSpace(bearerKey); key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}

	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, headers)
	statusCode := 0
	if resp != nil {
		statusCode = resp.StatusCode
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	if err != nil {
		if statusCode != 0 {
			return nil, fmt.Errorf("acp relay: dial %s failed (HTTP %d): %w", wsURL, statusCode, err)
		}
		return nil, fmt.Errorf("acp relay: dial %s failed: %w", wsURL, err)
	}
	if statusCode != 0 && statusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("acp relay: unexpected HTTP status %d from %s", statusCode, wsURL)
	}
	return conn, nil
}

func pumpStdioToWS(ctx context.Context, stdioTr Transport, wsTr Transport, stdinEOF *atomic.Bool, cancel context.CancelFunc) error {
	defer cancel()
	for {
		msg, err := stdioTr.ReadMessage(ctx)
		if errors.Is(err, io.EOF) {
			stdinEOF.Store(true)
			_ = wsTr.Close()
			return nil
		}
		if err != nil {
			return err
		}
		if err := wsTr.WriteMessage(ctx, msg); err != nil {
			return err
		}
	}
}

func pumpWSToStdio(ctx context.Context, wsTr Transport, stdioTr Transport, cancel context.CancelFunc) error {
	defer cancel()
	for {
		msg, err := wsTr.ReadMessage(ctx)
		if err != nil {
			return err
		}
		if err := stdioTr.WriteMessage(ctx, msg); err != nil {
			return err
		}
	}
}

func selectRelayError(ctx context.Context, stdinEOF bool, stdinErr error, wsErr error) error {
	if stdinEOF {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if stdinErr != nil && !isShutdownReadError(stdinErr) {
		return stdinErr
	}
	if wsErr == nil || websocket.IsCloseError(wsErr, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
		return nil
	}
	return wsErr
}

func isShutdownReadError(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, os.ErrClosed) ||
		errors.Is(err, context.Canceled)
}

type writerOnly struct {
	w io.Writer
}

func (wo writerOnly) Write(p []byte) (int, error) {
	if wo.w == nil {
		return 0, errors.New("acp transport: writer is nil")
	}
	return wo.w.Write(p)
}
