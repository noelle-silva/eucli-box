package providerplugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	proto "eucli-box/pkg/providerplugin"
	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

const (
	defaultPingInterval = 5 * time.Second
	minPingInterval     = 100 * time.Millisecond
	restartDelay        = time.Second
	requestIDPrefix     = "pplug-req"
	streamChannelBuffer = 64
)

type sessionConfig struct {
	pluginID      string
	hostVersion   string
	executable    string
	directory     string
	dataDirectory string
	defaultConfig map[string]any
	timeout       time.Duration
	stopTimeout   time.Duration
	onEvent       func(pluginID string, event string, payload map[string]any)
}

type streamWaiter struct {
	ch     chan proto.Message
	closed bool
}

type session struct {
	config  sessionConfig
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	encoder *json.Encoder
	decoder *json.Decoder

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]chan proto.Message
	streams map[string]*streamWaiter

	pingSequence uint64
	pingPending  bool
	pingDeadline time.Time

	readErr  error
	waitErr  error
	stopping atomic.Bool
	done     chan struct{}
}

func startSession(config sessionConfig) (*session, error) {
	if config.timeout <= 0 {
		return nil, pluginExecutionFailed("provider plugin timeout must be positive", nil)
	}
	if config.stopTimeout <= 0 {
		return nil, pluginExecutionFailed("provider plugin stop timeout must be positive", nil)
	}
	if config.dataDirectory == "" {
		return nil, pluginExecutionFailed("provider plugin data directory is unavailable", nil)
	}
	if err := os.MkdirAll(config.dataDirectory, 0o755); err != nil {
		return nil, pluginExecutionFailed("failed to create provider plugin data directory", err)
	}
	cmd := exec.Command(config.executable)
	cmd.Dir = config.directory
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, pluginExecutionFailed("failed to open provider plugin control input", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, pluginExecutionFailed("failed to open provider plugin control output", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, pluginExecutionFailed("failed to start provider plugin", err)
	}
	instance := &session{
		config:  config,
		cmd:     cmd,
		stdin:   stdin,
		encoder: json.NewEncoder(stdin),
		decoder: json.NewDecoder(stdout),
		pending: map[string]chan proto.Message{},
		streams: map[string]*streamWaiter{},
		done:    make(chan struct{}),
	}
	go instance.waitProcess()
	hello := proto.NewMessage(proto.MessageHello)
	hello.PluginID = config.pluginID
	hello.HostVersion = config.hostVersion
	hello.DataDirectory = config.dataDirectory
	hello.DefaultConfig = config.defaultConfig
	if err := instance.write(hello); err != nil {
		instance.kill()
		return nil, pluginExecutionFailed("供应商插件控制通道写入失败", err)
	}
	ready, err := instance.readHandshake(config.timeout)
	if err != nil {
		instance.kill()
		return nil, pluginExecutionFailed("供应商插件未完成握手", err)
	}
	if err := proto.ValidateReady(ready, config.pluginID); err != nil {
		instance.kill()
		return nil, pluginExecutionFailed("供应商插件握手校验失败", err)
	}
	go instance.readLoop()
	go instance.pingLoop()
	return instance, nil
}

func (p *session) waitProcess() {
	err := p.cmd.Wait()
	p.mu.Lock()
	p.waitErr = err
	p.mu.Unlock()
	close(p.done)
}

func (p *session) readHandshake(timeout time.Duration) (proto.Message, error) {
	type readResult struct {
		message proto.Message
		err     error
	}
	result := make(chan readResult, 1)
	go func() {
		message, err := proto.Read(p.decoder)
		result <- readResult{message: message, err: err}
	}()
	select {
	case item := <-result:
		return item.message, item.err
	case <-time.After(timeout):
		return proto.Message{}, fmt.Errorf("等待供应商插件握手应答超时")
	case <-p.done:
		return proto.Message{}, fmt.Errorf("供应商插件进程提前退出")
	}
}

func (p *session) readLoop() {
	for {
		message, err := proto.Read(p.decoder)
		if err != nil {
			p.fail(fmt.Errorf("控制通道读取失败：%w", err))
			return
		}
		p.dispatch(message)
	}
}

func (p *session) dispatch(message proto.Message) {
	switch message.Type {
	case proto.MessageModelsResult, proto.MessageHTTPResponse, proto.MessageAuthResult:
		p.mu.Lock()
		waiter := p.pending[message.RequestID]
		p.mu.Unlock()
		if waiter != nil {
			select {
			case waiter <- message:
			default:
			}
		}
	case proto.MessageHTTPHead, proto.MessageHTTPChunk, proto.MessageHTTPEnd:
		p.mu.Lock()
		waiter := p.streams[message.RequestID]
		if waiter != nil && !waiter.closed {
			ch := waiter.ch
			p.mu.Unlock()
			select {
			case ch <- message:
			case <-p.done:
			}
			return
		}
		p.mu.Unlock()
	case proto.MessagePong:
		p.mu.Lock()
		if p.pingPending && message.Sequence == p.pingSequence {
			p.pingPending = false
		}
		p.mu.Unlock()
	case proto.MessageEvent:
		if p.config.onEvent != nil {
			p.config.onEvent(p.config.pluginID, message.Event, message.Payload)
		}
	}
}

func (p *session) pingLoop() {
	interval := p.config.timeout / 2
	if interval > defaultPingInterval {
		interval = defaultPingInterval
	}
	if interval < minPingInterval {
		interval = minPingInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			if err := p.pingOnce(); err != nil {
				p.fail(err)
				return
			}
		}
	}
}

func (p *session) pingOnce() error {
	p.mu.Lock()
	if p.pingPending {
		expired := time.Now().After(p.pingDeadline)
		p.mu.Unlock()
		if expired {
			return fmt.Errorf("供应商插件心跳超时")
		}
		return nil
	}
	p.pingSequence++
	sequence := p.pingSequence
	p.pingPending = true
	p.pingDeadline = time.Now().Add(p.config.timeout)
	p.mu.Unlock()
	return p.write(proto.Message{Type: proto.MessagePing, Sequence: sequence})
}

type invokeFailure struct {
	message string
	cause   error
	fatal   bool
}

func (f *invokeFailure) Error() string {
	if f.cause != nil {
		return f.message + "：" + f.cause.Error()
	}
	return f.message
}

func (f *invokeFailure) Unwrap() error {
	return f.cause
}

func fatalInvokeFailure(err error) bool {
	var failure *invokeFailure
	if errors.As(err, &failure) {
		return failure.fatal
	}
	return false
}

// callUnary 发起一次单响应 RPC 调用（list_models / auth_* / 非流式 http_request）。
func (p *session) callUnary(ctx context.Context, message proto.Message, timeout time.Duration) (proto.Message, error) {
	if timeout <= 0 {
		timeout = p.config.timeout
	}
	requestID := utils.NewID(requestIDPrefix)
	message.RequestID = requestID
	waiter := make(chan proto.Message, 1)
	p.mu.Lock()
	if p.readErr != nil {
		readErr := p.readErr
		p.mu.Unlock()
		return proto.Message{}, &invokeFailure{message: "控制通道已断开", cause: readErr, fatal: true}
	}
	p.pending[requestID] = waiter
	p.mu.Unlock()
	cleanup := func() {
		p.mu.Lock()
		delete(p.pending, requestID)
		p.mu.Unlock()
	}
	if err := p.write(message); err != nil {
		cleanup()
		return proto.Message{}, &invokeFailure{message: "控制通道写入失败", cause: err, fatal: true}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply := <-waiter:
		cleanup()
		return reply, nil
	case <-ctx.Done():
		cleanup()
		_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
		return proto.Message{}, &invokeFailure{message: "供应商插件请求已取消", cause: ctx.Err()}
	case <-timer.C:
		cleanup()
		_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
		return proto.Message{}, &invokeFailure{message: "供应商插件请求超时", fatal: false}
	case <-p.done:
		cleanup()
		return proto.Message{}, &invokeFailure{message: "控制通道已断开", cause: p.failureError(), fatal: true}
	}
}

type streamAccumulator struct {
	startedAt  time.Time
	statusCode int
	headers    map[string][]string
	bodyBuf    bytes.Buffer
	headSeen   bool
}

func (a *streamAccumulator) response() types.HTTPResponse {
	return types.HTTPResponse{
		StatusCode: a.statusCode,
		Headers:    a.headers,
		Body:       a.bodyBuf.Bytes(),
		Duration:   time.Since(a.startedAt),
	}
}

func (p *session) registerStream(requestID string) (*streamWaiter, error) {
	waiter := &streamWaiter{ch: make(chan proto.Message, streamChannelBuffer)}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.readErr != nil {
		return nil, &invokeFailure{message: "控制通道已断开", cause: p.readErr, fatal: true}
	}
	p.streams[requestID] = waiter
	return waiter, nil
}

func (p *session) unregisterStream(requestID string, waiter *streamWaiter) {
	p.mu.Lock()
	waiter.closed = true
	delete(p.streams, requestID)
	p.mu.Unlock()
	for {
		select {
		case <-waiter.ch:
		default:
			return
		}
	}
}

func (p *session) applyStreamFrame(requestID string, frame proto.Message, acc *streamAccumulator, onChunk types.HTTPStreamHandler) (bool, error) {
	switch frame.Type {
	case proto.MessageHTTPHead:
		acc.headSeen = true
		acc.statusCode = frame.StatusCode
		acc.headers = cloneHeaders(frame.ResponseHeaders)
		return false, nil
	case proto.MessageHTTPChunk:
		raw, err := base64.StdEncoding.DecodeString(frame.DataBase64)
		if err != nil {
			_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
			return true, pluginExecutionInvalid("供应商插件流式分片解码失败", err)
		}
		if len(raw) == 0 {
			return false, nil
		}
		acc.bodyBuf.Write(raw)
		if onChunk == nil {
			return false, nil
		}
		if err := onChunk(types.HTTPStreamChunk{Data: raw}); err != nil {
			_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
			return true, err
		}
		return false, nil
	case proto.MessageHTTPEnd:
		if frame.Status != "" && frame.Status != proto.StatusSuccess {
			return true, pluginExecutionFailed(nonEmpty(frame.Error, "provider plugin stream failed"), nil)
		}
		if !acc.headSeen && frame.StatusCode > 0 {
			acc.statusCode = frame.StatusCode
		}
		return true, nil
	default:
		return false, nil
	}
}

// callStream 发起一次流式 HTTP 代理请求：依次消费 http_head → 若干 http_chunk → http_end，
// 每次收到帧即重置空闲计时；取消或回调出错立即发送 cancel 通知插件终止上游连接。
func (p *session) callStream(ctx context.Context, message proto.Message, idleTimeout time.Duration, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error) {
	if idleTimeout <= 0 {
		idleTimeout = p.config.timeout
	}
	requestID := utils.NewID(requestIDPrefix)
	message.RequestID = requestID
	waiter, err := p.registerStream(requestID)
	if err != nil {
		return types.HTTPResponse{}, err
	}
	defer p.unregisterStream(requestID, waiter)

	if err := p.write(message); err != nil {
		return types.HTTPResponse{}, &invokeFailure{message: "控制通道写入失败", cause: err, fatal: true}
	}

	acc := &streamAccumulator{startedAt: time.Now()}
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	for {
		select {
		case frame := <-waiter.ch:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idleTimeout)
			done, frameErr := p.applyStreamFrame(requestID, frame, acc, onChunk)
			if done {
				return acc.response(), frameErr
			}
		case <-ctx.Done():
			_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
			return types.HTTPResponse{}, &invokeFailure{message: "供应商插件流式请求已取消", cause: ctx.Err()}
		case <-timer.C:
			_ = p.write(proto.Message{Type: proto.MessageCancel, RequestID: requestID})
			return types.HTTPResponse{}, &invokeFailure{message: "供应商插件流式响应空闲超时"}
		case <-p.done:
			return types.HTTPResponse{}, &invokeFailure{message: "控制通道已断开", cause: p.failureError(), fatal: true}
		}
	}
}

func (p *session) stop(ctx context.Context) error {
	p.stopping.Store(true)
	_ = p.write(proto.NewMessage(proto.MessageStop))
	limit := p.config.stopTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < limit {
			limit = remaining
		}
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
	case <-timer.C:
	}
	p.kill()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *session) kill() {
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *session) write(message proto.Message) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return proto.Write(p.encoder, message)
}

func (p *session) fail(err error) {
	p.mu.Lock()
	if p.readErr == nil {
		p.readErr = err
	}
	p.mu.Unlock()
	p.kill()
}

func (p *session) stoppingByHost() bool {
	return p.stopping.Load()
}

func (p *session) failureError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.readErr != nil {
		return p.readErr
	}
	if p.waitErr != nil {
		return p.waitErr
	}
	return nil
}

func cloneHeaders(headers map[string][]string) map[string][]string {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string][]string, len(headers))
	for k, v := range headers {
		copied := make([]string, len(v))
		copy(copied, v)
		out[k] = copied
	}
	return out
}
