// Package server 提供双协议仿真模型上游的 HTTP 服务骨架：
// 公共路由、鉴权校验、SSE 辅助、故障归一化与请求观测。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"devtools/eucli-mock-llm/engine"
)

// Config 是构造仿真服务端的配置。
type Config struct {
	Engine       *engine.Engine                 // 必填，为空时 New 返回错误
	Observer     *engine.RequestObserver        // 可空；为空时使用默认容量的观测器
	APIKey       string                         // 可选通用校验密钥（协议专用 Key 为空时回退到此）
	OpenAIKey    string                         // 可选 OpenAI 协议专用校验密钥
	AnthropicKey string                         // 可选 Anthropic 协议专用校验密钥
	ReloadFunc   func() (*engine.Engine, error) // 可选：供 POST /_mock/reload 热重载
}

// Server 是双协议仿真模型上游的 HTTP 服务。
type Server struct {
	mu           sync.RWMutex
	eng          *engine.Engine
	observer     *engine.RequestObserver
	apiKey       string
	openAIKey    string
	anthropicKey string
	reloadFunc   func() (*engine.Engine, error)
	mux          *http.ServeMux
	idSeq        atomic.Int64
}

// New 构造仿真服务端并注册全部路由；Engine 为必填项。
func New(cfg Config) (*Server, error) {
	if cfg.Engine == nil {
		return nil, errors.New("构造仿真服务端失败：Engine 不能为空")
	}
	observer := cfg.Observer
	if observer == nil {
		observer = engine.NewObserver(0)
	}
	srv := &Server{
		eng:          cfg.Engine,
		observer:     observer,
		apiKey:       cfg.APIKey,
		openAIKey:    cfg.OpenAIKey,
		anthropicKey: cfg.AnthropicKey,
		reloadFunc:   cfg.ReloadFunc,
	}
	srv.mux = srv.routes()
	return srv, nil
}

// routes 使用 Go 1.24 标准 ServeMux 的方法+路径模式注册全部端点。
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /openai/v1/models", s.handleOpenAIListModels)
	mux.HandleFunc("POST /openai/v1/chat/completions", s.handleOpenAIChatCompletions)
	mux.HandleFunc("POST /v1/chat/completions", s.handleOpenAIChatCompletions)
	mux.HandleFunc("GET /anthropic/v1/models", s.handleAnthropicListModels)
	mux.HandleFunc("POST /anthropic/v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("POST /v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("GET /v1/models", s.handleSharedListModels)
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /_mock/scenarios", s.handleListScenarios)
	mux.HandleFunc("GET /_mock/requests", s.handleListRequests)
	mux.HandleFunc("DELETE /_mock/requests", s.handleResetRequests)
	mux.HandleFunc("POST /_mock/reload", s.handleReload)
	return mux
}

// Handler 返回已注册全部路由的 HTTP 处理器。
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Engine 返回当前生效的仿真引擎。
func (s *Server) Engine() *engine.Engine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.eng
}

// SetEngine 原子替换当前生效的仿真引擎；e 为 nil 时忽略。
func (s *Server) SetEngine(e *engine.Engine) {
	if e == nil {
		return
	}
	s.mu.Lock()
	s.eng = e
	s.mu.Unlock()
}

// Observer 返回请求观测器。
func (s *Server) Observer() *engine.RequestObserver {
	return s.observer
}

// handleSharedListModels 按 anthropic-version 请求头把共享模型列表端点分流到对应协议实现。
func (s *Server) handleSharedListModels(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("anthropic-version")) != "" {
		s.handleAnthropicListModels(w, r)
		return
	}
	s.handleOpenAIListModels(w, r)
}

// RunningServer 是一台已启动的仿真服务端实例。
type RunningServer struct {
	Addr             string
	BaseURL          string // http://127.0.0.1:<port> 或 http://<addr>
	OpenAIBaseURL    string // <BaseURL>/openai/v1
	AnthropicBaseURL string // <BaseURL>/anthropic/v1
	Server           *Server

	httpServer *http.Server
}

// Start 监听 addr（如 "127.0.0.1:0" 或 "127.0.0.1:18080"）并后台启动 HTTP 服务。
func Start(addr string, cfg Config) (*RunningServer, error) {
	srv, err := New(cfg)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("监听地址 %s 失败：%w", addr, err)
	}
	baseURL := listenerBaseURL(listener.Addr())
	running := &RunningServer{
		Addr:             listenerAddress(listener.Addr()),
		BaseURL:          baseURL,
		OpenAIBaseURL:    baseURL + "/openai/v1",
		AnthropicBaseURL: baseURL + "/anthropic/v1",
		Server:           srv,
		httpServer:       &http.Server{Handler: srv.Handler()},
	}
	go func() {
		// 监听关闭后 Serve 必然返回，服务生命周期由 Close 统一管理。
		_ = running.httpServer.Serve(listener)
	}()
	return running, nil
}

// Close 优雅关闭 HTTP 服务并等待既有连接退出。
func (r *RunningServer) Close(ctx context.Context) error {
	return r.httpServer.Shutdown(ctx)
}

// listenerAddress 把监听地址规范化为本机可拨号的 host:port；
// 通配地址（0.0.0.0、[::] 与空地址）统一回退到 127.0.0.1。
func listenerAddress(addr net.Addr) string {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok {
		return addr.String()
	}
	if len(tcpAddr.IP) == 0 || tcpAddr.IP.IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(tcpAddr.Port))
	}
	return net.JoinHostPort(tcpAddr.IP.String(), strconv.Itoa(tcpAddr.Port))
}

// listenerBaseURL 由监听地址拼出本机可访问的基础 URL。
func listenerBaseURL(addr net.Addr) string {
	return "http://" + listenerAddress(addr)
}

// nextID 生成带前缀的唯一自增 ID，如 chatcmpl-mock-1。
func (s *Server) nextID(prefix string) string {
	return fmt.Sprintf("%s%d", prefix, s.idSeq.Add(1))
}

// expectedOpenAIKey 返回 OpenAI 协议期望的校验密钥；专用 Key 为空时回退到通用 Key。
func (s *Server) expectedOpenAIKey() string {
	return firstNonEmpty(s.openAIKey, s.apiKey)
}

// expectedAnthropicKey 返回 Anthropic 协议期望的校验密钥；专用 Key 为空时回退到通用 Key。
func (s *Server) expectedAnthropicKey() string {
	return firstNonEmpty(s.anthropicKey, s.apiKey)
}

// checkOpenAIAuth 校验 OpenAI 请求：未配置密钥时直接放行，否则要求 Authorization: Bearer <key>。
func (s *Server) checkOpenAIAuth(r *http.Request) bool {
	expected := s.expectedOpenAIKey()
	if expected == "" {
		return true
	}
	return r.Header.Get("Authorization") == "Bearer "+expected
}

// checkAnthropicAuth 校验 Anthropic 请求：未配置密钥时直接放行，
// 否则接受 x-api-key 或 Authorization: Bearer <key>。
func (s *Server) checkAnthropicAuth(r *http.Request) bool {
	expected := s.expectedAnthropicKey()
	if expected == "" {
		return true
	}
	return r.Header.Get("x-api-key") == expected ||
		r.Header.Get("Authorization") == "Bearer "+expected
}

// flattenHeaders 把 HTTP 头提取首值拷贝为普通字符串映射，供请求观测使用。
func flattenHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	flattened := make(map[string]string, len(h))
	for key, values := range h {
		if len(values) == 0 {
			continue
		}
		flattened[key] = values[0]
	}
	return flattened
}

// writeJSON 以 application/json 写出指定状态码与 JSON 负载。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// prepareSSE 提交 SSE 响应头并立即刷新，返回可用的 Flusher（不支持时为 nil）。
func prepareSSE(w http.ResponseWriter) http.Flusher {
	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	return flusher
}

// abortConnection 供 FaultMidStreamDrop 调用：强关底层 TCP 连接以模拟异常断流；
// 底层不支持 Hijack 时（如 HTTP/2）直接返回。
func abortConnection(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	_ = conn.Close()
}

// normalizeFault 归一化故障方案，补齐状态码、错误类型、错误信息与分片阈值的默认值。
func normalizeFault(f *engine.FaultPlan) (status int, errType string, errMsg string, afterChunks int) {
	status = http.StatusInternalServerError
	afterChunks = 2
	if f != nil {
		if f.StatusCode > 0 {
			status = f.StatusCode
		}
		errType = f.ErrorType
		errMsg = f.ErrorMessage
		if f.AfterChunks > 0 {
			afterChunks = f.AfterChunks
		}
	}
	if errType == "" {
		switch status {
		case http.StatusTooManyRequests:
			errType = "rate_limit_error"
		case http.StatusUnauthorized:
			errType = "authentication_error"
		default:
			errType = "api_error"
		}
	}
	if errMsg == "" {
		errMsg = "mock upstream fault injected"
	}
	return status, errType, errMsg, afterChunks
}

// recordObserved 把一次请求的完整快照统一记录到观测器。
func recordObserved(
	observer *engine.RequestObserver,
	start time.Time,
	req engine.Request,
	turn engine.ResolvedTurn,
	status int,
	cancelled bool,
) {
	observer.Record(engine.CapturedRequest{
		Timestamp:         start,
		Protocol:          req.Protocol,
		Path:              req.Path,
		Model:             req.Model,
		Stream:            req.Stream,
		MatchedScenarioID: turn.ScenarioID,
		ToolRound:         turn.ToolRound,
		StatusCode:        status,
		Cancelled:         cancelled,
		DurationMs:        time.Since(start).Milliseconds(),
		Headers:           req.Headers,
		RawBody:           string(req.RawBody),
	})
}

// firstNonEmpty 返回第一个非空白字符串；全部为空时返回空串。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
