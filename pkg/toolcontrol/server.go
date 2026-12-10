package toolcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Timeout      time.Duration
	PingInterval time.Duration
	// OnOutputUpdate relays accepted output updates to the host when set.
	OnOutputUpdate func(update OutputUpdate)
	// OnCapabilityRequest serves runtime capability requests from the tool.
	// The host is the passive side: it only answers what the tool asks.
	OnCapabilityRequest func(ctx context.Context, request CapabilityRequest) CapabilityResult
}

type FailureKind string

const (
	FailureUnresponsive FailureKind = "tool_unresponsive"
	FailureProtocol     FailureKind = "tool_protocol_failed"
)

type Server struct {
	listener net.Listener
	config   Config
	token    string

	mu                 sync.Mutex
	conn               net.Conn
	decoder            *json.Decoder
	encoder            *json.Encoder
	writeMu            sync.Mutex
	closeOnce          sync.Once
	outputUpdates      uint64
	capabilityRequests uint64
	capabilitySlots    chan struct{}
	outputUpdateC      chan OutputUpdate
	outputUpdateStop   chan struct{}
}

func NewServer(config Config) (*Server, error) {
	if config.Timeout <= 0 {
		return nil, errors.New("tool control timeout must be positive")
	}
	if config.PingInterval <= 0 {
		return nil, errors.New("tool control ping interval must be positive")
	}
	if config.PingInterval >= config.Timeout {
		return nil, errors.New("tool control ping interval must be less than timeout")
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for tool control: %w", err)
	}
	return &Server{
		listener:         listener,
		config:           config,
		token:            token,
		capabilitySlots:  make(chan struct{}, MaxCapabilityConcurrency),
		outputUpdateC:    make(chan OutputUpdate, 64),
		outputUpdateStop: make(chan struct{}),
	}, nil
}

func (s *Server) Address() string {
	if s == nil || s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

func (s *Server) Token() string {
	if s == nil {
		return ""
	}
	return s.token
}

func (s *Server) AcceptAndHandshake(ctx context.Context) error {
	if s == nil || s.listener == nil {
		return errors.New("tool control server is not initialized")
	}
	conn, err := acceptWithContext(ctx, s.listener)
	if err != nil {
		return err
	}
	_ = s.listener.Close()

	decoder := json.NewDecoder(conn)
	encoder := json.NewEncoder(conn)
	message, err := decodeWithContext(ctx, conn, decoder)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("read tool control hello: %w", err)
	}
	if err := validateHello(message, s.token); err != nil {
		_ = conn.Close()
		return err
	}
	if err := setConnectionDeadline(conn, ctx); err != nil {
		_ = conn.Close()
		return err
	}
	if err := encoder.Encode(Message{Version: ProtocolVersion, Type: MessageReady, Token: s.token}); err != nil {
		_ = conn.Close()
		return fmt.Errorf("write tool control ready: %w", err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return fmt.Errorf("clear tool control deadline: %w", err)
	}
	s.mu.Lock()
	s.conn = conn
	s.decoder = decoder
	s.encoder = encoder
	s.mu.Unlock()
	return nil
}

func (s *Server) Watch(ctx context.Context) <-chan FailureKind {
	result := make(chan FailureKind, 1)
	s.mu.Lock()
	conn := s.conn
	decoder := s.decoder
	s.mu.Unlock()
	if conn == nil || decoder == nil {
		result <- FailureProtocol
		close(result)
		return result
	}
	if s.config.OnOutputUpdate != nil {
		go s.forwardOutputUpdates()
	}
	go func() {
		defer close(result)
		defer func() { _ = conn.Close() }()
		s.watchConnection(ctx, conn, decoder, result)
	}()
	return result
}

// forwardOutputUpdates 把已接受输出更新按顺序转发给宿主，直到服务器关闭。
func (s *Server) forwardOutputUpdates() {
	for {
		select {
		case update := <-s.outputUpdateC:
			s.config.OnOutputUpdate(update)
		case <-s.outputUpdateStop:
			return
		}
	}
}

// watchState 是连接监视循环的心跳状态。
type watchState struct {
	pendingSequence uint64
	nextSequence    uint64
	deadlineTimer   *time.Timer
	deadline        <-chan time.Time
}

// watchConnection 在已建立的控制连接上维持心跳并处理工具入站消息；
// 结束时向 result 写入失败类别（正常结束不写）。
func (s *Server) watchConnection(ctx context.Context, conn net.Conn, decoder *json.Decoder, result chan<- FailureKind) {
	messages := make(chan messageResult, 1)
	go readMessages(decoder, messages)

	ticker := time.NewTicker(s.config.PingInterval)
	defer ticker.Stop()
	state := &watchState{}
	for {
		select {
		case <-ctx.Done():
			stopTimer(state.deadlineTimer)
			return
		case <-ticker.C:
			if err := s.sendPing(state); err != nil {
				result <- FailureProtocol
				return
			}
		case <-state.deadline:
			result <- FailureUnresponsive
			return
		case message := <-messages:
			failure, stop := s.handleIncoming(ctx, message, state)
			if !stop {
				continue
			}
			if failure != "" {
				result <- failure
			}
			return
		}
	}
}

// sendPing 在上一条心跳仍待确认时跳过本轮；否则发送心跳并启动超时计时。
func (s *Server) sendPing(state *watchState) error {
	if state.pendingSequence != 0 {
		return nil
	}
	state.nextSequence++
	message := Message{Version: ProtocolVersion, Type: MessagePing, Token: s.token, Sequence: state.nextSequence}
	if err := s.write(message); err != nil {
		return err
	}
	state.pendingSequence = state.nextSequence
	stopTimer(state.deadlineTimer)
	state.deadlineTimer = time.NewTimer(s.config.Timeout)
	state.deadline = state.deadlineTimer.C
	return nil
}

// handleIncoming 处理一条工具入站消息；stop 表示监视循环应结束，
// failure 非空表示需要向上报告对应的失败类别。
func (s *Server) handleIncoming(ctx context.Context, incoming messageResult, state *watchState) (failure FailureKind, stop bool) {
	if incoming.err != nil {
		if ctx.Err() != nil || errors.Is(incoming.err, io.EOF) || isClosedConnError(incoming.err) {
			return "", true
		}
		return FailureProtocol, true
	}
	switch incoming.message.Type {
	case MessageCapabilityRequest:
		return s.handleCapabilityRequestMessage(ctx, incoming.message)
	case MessageOutputUpdate:
		return s.handleOutputUpdateMessage(incoming.message)
	}
	if err := validatePong(incoming.message, s.token, state.pendingSequence); err != nil || state.pendingSequence == 0 {
		return FailureProtocol, true
	}
	state.pendingSequence = 0
	stopTimer(state.deadlineTimer)
	state.deadlineTimer = nil
	state.deadline = nil
	return "", false
}

// handleCapabilityRequestMessage 校验并响应一次能力请求。
func (s *Server) handleCapabilityRequestMessage(ctx context.Context, message Message) (FailureKind, bool) {
	if err := validateCapabilityRequest(message, s.token); err != nil {
		return FailureProtocol, true
	}
	s.serveCapabilityRequest(ctx, message)
	return "", false
}

// handleOutputUpdateMessage 校验并接收一次输出更新。
func (s *Server) handleOutputUpdateMessage(message Message) (FailureKind, bool) {
	if err := validateOutputUpdate(message, s.token); err != nil {
		return FailureProtocol, true
	}
	s.mu.Lock()
	if s.outputUpdates < MaxOutputUpdates {
		s.outputUpdates++
	}
	s.mu.Unlock()
	if s.config.OnOutputUpdate != nil && message.Update != nil {
		select {
		case s.outputUpdateC <- *message.Update:
		default:
		}
	}
	return "", false
}

// serveCapabilityRequest 在受控范围内响应一次能力请求：
// 总请求数超过上限时直接回执失败；并发处理数超过上限时在队列中等待，
// 不阻塞心跳与输出更新，也不丢弃请求；执行结束通道关闭时写入失败被忽略。
func (s *Server) serveCapabilityRequest(ctx context.Context, request Message) {
	handler := s.config.OnCapabilityRequest
	s.mu.Lock()
	overLimit := s.capabilityRequests >= MaxCapabilityRequests
	if !overLimit {
		s.capabilityRequests++
	}
	s.mu.Unlock()
	if overLimit {
		s.writeCapabilityResult(request, CapabilityResult{Status: CapabilityStatusFailed, Error: "capability request limit exceeded"})
		return
	}
	go func() {
		select {
		case s.capabilitySlots <- struct{}{}:
			defer func() { <-s.capabilitySlots }()
		case <-ctx.Done():
			return
		}
		result := CapabilityResult{Status: CapabilityStatusFailed, Error: "capability request handler is not available"}
		if handler != nil {
			result = handler(ctx, CapabilityRequest{Capability: request.Capability, Access: request.Access, Payload: request.Payload})
		}
		s.writeCapabilityResult(request, result)
	}()
}

func (s *Server) writeCapabilityResult(request Message, result CapabilityResult) {
	if result.Status == "" {
		result.Status = CapabilityStatusSuccess
	}
	var payload json.RawMessage
	if result.Payload != nil {
		encoded, err := json.Marshal(result.Payload)
		if err != nil {
			result.Status = CapabilityStatusFailed
			result.Error = "capability response payload is invalid"
		} else {
			payload = encoded
		}
	}
	_ = s.write(Message{Version: ProtocolVersion, Type: MessageCapabilityResponse, Token: s.token, RequestID: request.RequestID, Capability: request.Capability, Access: request.Access, Status: result.Status, Error: result.Error, Payload: payload})
}

func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		if s.listener != nil {
			err = s.listener.Close()
		}
		close(s.outputUpdateStop)
		s.mu.Lock()
		conn := s.conn
		s.mu.Unlock()
		if conn != nil {
			if closeErr := conn.Close(); err == nil {
				err = closeErr
			}
		}
	})
	return err
}

// OutputUpdateCount returns how many output updates the host has accepted.
func (s *Server) OutputUpdateCount() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outputUpdates
}

func (s *Server) write(message Message) error {
	s.mu.Lock()
	conn := s.conn
	encoder := s.encoder
	s.mu.Unlock()
	if conn == nil || encoder == nil {
		return errors.New("tool control connection is not ready")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := conn.SetWriteDeadline(time.Now().Add(s.config.Timeout)); err != nil {
		return err
	}
	if err := encoder.Encode(message); err != nil {
		return err
	}
	return conn.SetWriteDeadline(time.Time{})
}

type messageResult struct {
	message Message
	err     error
}

func readMessages(decoder *json.Decoder, result chan<- messageResult) {
	for {
		var message Message
		if err := decoder.Decode(&message); err != nil {
			result <- messageResult{err: err}
			return
		}
		result <- messageResult{message: message}
	}
}

func decodeWithContext(ctx context.Context, conn net.Conn, decoder *json.Decoder) (Message, error) {
	result := make(chan messageResult, 1)
	go func() {
		var message Message
		err := decoder.Decode(&message)
		result <- messageResult{message: message, err: err}
	}()
	select {
	case decoded := <-result:
		return decoded.message, decoded.err
	case <-ctx.Done():
		_ = conn.Close()
		return Message{}, ctx.Err()
	}
}

func acceptWithContext(ctx context.Context, listener net.Listener) (net.Conn, error) {
	result := make(chan struct {
		conn net.Conn
		err  error
	}, 1)
	go func() {
		conn, err := listener.Accept()
		result <- struct {
			conn net.Conn
			err  error
		}{conn: conn, err: err}
	}()
	select {
	case accepted := <-result:
		return accepted.conn, accepted.err
	case <-ctx.Done():
		_ = listener.Close()
		return nil, ctx.Err()
	}
}

func setConnectionDeadline(conn net.Conn, ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok {
		return conn.SetDeadline(deadline)
	}
	return conn.SetDeadline(time.Now().Add(10 * time.Second))
}

func stopTimer(timer *time.Timer) {
	if timer == nil {
		return
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func isClosedConnError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "use of closed network connection") || strings.Contains(text, "broken pipe") || strings.Contains(text, "connection reset") || strings.Contains(text, "connection refused")
}
