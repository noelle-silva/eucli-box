// Command mockplugin 是 verify-provider-plugins 真机验收专用的确定性单文件供应商插件：
// 严格遵循 eucli-box/pkg/providerplugin 控制协议（stdin/stdout 按行 JSON），
// 支持 --data-migration、握手探活、双实例隔离认证、多协议模型发现以及非流式/流式对话代理。
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	proto "eucli-box/pkg/providerplugin"
)

const (
	pluginDataMigrationFlag = "--data-migration"
	authFileName            = "auth.json"
	defaultRegion           = "cn"
)

type persistedAuth struct {
	AccountLabel string `json:"accountLabel"`
	MethodID     string `json:"methodId"`
}

type authSession struct {
	region   string
	methodID string
}

type server struct {
	enc     *json.Encoder
	writeMu sync.Mutex

	stateMu  sync.Mutex
	sessions map[string]authSession
	cancels  map[string]chan struct{}
}

func newServer() *server {
	return &server{
		enc:      json.NewEncoder(os.Stdout),
		sessions: make(map[string]authSession),
		cancels:  make(map[string]chan struct{}),
	}
}

func main() {
	if len(os.Args) >= 3 && os.Args[1] == pluginDataMigrationFlag {
		if err := runDataMigration(os.Args[2]); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	srv := newServer()
	srv.serve(json.NewDecoder(os.Stdin))
}

func runDataMigration(dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	_, err := fmt.Fprintln(os.Stdout, `{"status":"success","migrationState":"data-unchanged"}`)
	return err
}

func (s *server) send(msg proto.Message) {
	msg.ProtocolVersion = proto.ProtocolVersion
	s.writeMu.Lock()
	_ = proto.Write(s.enc, msg)
	s.writeMu.Unlock()
}

func (s *server) serve(dec *json.Decoder) {
	for {
		req, err := proto.Read(dec)
		if err != nil {
			return
		}
		if s.dispatch(req) {
			return
		}
	}
}

func (s *server) dispatch(req proto.Message) bool {
	switch req.Type {
	case proto.MessageHello:
		reply := proto.NewMessage(proto.MessageReady)
		reply.PluginID = req.PluginID
		s.send(reply)
	case proto.MessagePing:
		reply := proto.NewMessage(proto.MessagePong)
		reply.Sequence = req.Sequence
		s.send(reply)
	case proto.MessageStop:
		return true
	case proto.MessageCancel:
		s.cancelRequest(req.RequestID)
	case proto.MessageAuthStatus:
		s.handleAuthStatus(req)
	case proto.MessageAuthStart:
		s.handleAuthStart(req)
	case proto.MessageAuthPoll:
		s.handleAuthPoll(req)
	case proto.MessageAuthLogout:
		s.handleAuthLogout(req)
	case proto.MessageListModels:
		s.handleListModels(req)
	case proto.MessageHTTPRequest:
		go s.handleHTTPRequest(req)
	default:
		reply := proto.NewMessage(proto.MessageEvent)
		reply.RequestID = req.RequestID
		reply.Status = proto.StatusError
		reply.Error = "unsupported message type: " + req.Type
		s.send(reply)
	}
	return false
}

func (s *server) cancelRequest(requestID string) {
	s.stateMu.Lock()
	if ch := s.cancels[requestID]; ch != nil {
		close(ch)
		delete(s.cancels, requestID)
	}
	s.stateMu.Unlock()
}

func (s *server) handleAuthStatus(req proto.Message) {
	reply := proto.NewMessage(proto.MessageAuthResult)
	reply.RequestID = req.RequestID
	reply.Status = proto.StatusSuccess

	saved, ok := readSavedAuth(req.InstanceDataDir)
	if !ok {
		reply.Auth = &proto.AuthResult{Authenticated: false, Message: "未登录"}
		s.send(reply)
		return
	}
	reply.Auth = &proto.AuthResult{
		Authenticated: true,
		AccountLabel:  saved.AccountLabel,
		MethodID:      saved.MethodID,
	}
	s.send(reply)
}

func (s *server) handleAuthStart(req proto.Message) {
	region := regionFromConfig(req.InstanceConfig)
	methodID := strings.TrimSpace(req.MethodID)
	if methodID == "" {
		methodID = "browser"
	}
	sessionID := "mock-auth-" + strings.TrimSpace(req.InstanceID) + "-" + methodID
	s.stateMu.Lock()
	s.sessions[sessionID] = authSession{region: region, methodID: methodID}
	s.stateMu.Unlock()

	reply := proto.NewMessage(proto.MessageAuthResult)
	reply.RequestID = req.RequestID
	reply.Status = proto.StatusSuccess
	reply.Auth = &proto.AuthResult{
		Status:          "pending",
		AuthSessionID:   sessionID,
		MethodID:        methodID,
		VerificationURL: "https://mock-provider.local/auth?sid=" + sessionID,
		UserCode:        "MOCK-2026",
		Instructions:    "Deterministic mock browser login",
	}
	s.send(reply)
}

func (s *server) handleAuthPoll(req proto.Message) {
	reply := proto.NewMessage(proto.MessageAuthResult)
	reply.RequestID = req.RequestID

	s.stateMu.Lock()
	session, ok := s.sessions[req.AuthSessionID]
	s.stateMu.Unlock()
	if !ok {
		reply.Status = proto.StatusError
		reply.Error = "unknown auth session: " + req.AuthSessionID
		s.send(reply)
		return
	}

	label := fmt.Sprintf("mock-user@%s:%s", session.region, strings.TrimSpace(req.InstanceID))
	if err := writeSavedAuth(req.InstanceDataDir, persistedAuth{
		AccountLabel: label,
		MethodID:     session.methodID,
	}); err != nil {
		reply.Status = proto.StatusError
		reply.Error = "persist auth failed: " + err.Error()
		s.send(reply)
		return
	}

	reply.Status = proto.StatusSuccess
	reply.Auth = &proto.AuthResult{
		Status:        "completed",
		AuthSessionID: req.AuthSessionID,
		MethodID:      session.methodID,
		Authenticated: true,
		AccountLabel:  label,
	}
	s.send(reply)
}

func (s *server) handleAuthLogout(req proto.Message) {
	_ = os.Remove(filepath.Join(req.InstanceDataDir, authFileName))
	reply := proto.NewMessage(proto.MessageAuthResult)
	reply.RequestID = req.RequestID
	reply.Status = proto.StatusSuccess
	reply.Auth = &proto.AuthResult{Authenticated: false}
	s.send(reply)
}

func (s *server) handleListModels(req proto.Message) {
	reply := proto.NewMessage(proto.MessageModelsResult)
	reply.RequestID = req.RequestID
	reply.Status = proto.StatusSuccess
	reply.Models = []proto.ModelEntry{
		{
			ID:                     "mock-gpt-fast",
			Name:                   "Mock GPT Fast",
			Protocol:               "openai",
			SupportsReasoning:      true,
			DefaultReasoningEffort: "medium",
		},
		{
			ID:                     "mock-claude-pro",
			Name:                   "Mock Claude Pro",
			Protocol:               "anthropic_latest",
			SupportsReasoning:      true,
			DefaultReasoningEffort: "high",
		},
	}
	s.send(reply)
}

func (s *server) handleHTTPRequest(req proto.Message) {
	cancelCh := make(chan struct{})
	s.stateMu.Lock()
	s.cancels[req.RequestID] = cancelCh
	s.stateMu.Unlock()
	defer func() {
		s.stateMu.Lock()
		delete(s.cancels, req.RequestID)
		s.stateMu.Unlock()
	}()

	region := regionFromConfig(req.InstanceConfig)
	account := "anonymous"
	if saved, ok := readSavedAuth(req.InstanceDataDir); ok && saved.AccountLabel != "" {
		account = saved.AccountLabel
	}
	if strings.TrimSpace(req.Protocol) == "anthropic_latest" {
		s.serveAnthropic(req, region, account)
		return
	}
	s.serveOpenAI(req, region, account)
}

func (s *server) serveOpenAI(req proto.Message, region string, account string) {
	text := fmt.Sprintf("plugin-openai-ok:%s:%s:%s", req.ModelID, region, account)
	if !req.Stream {
		payload, _ := json.Marshal(map[string]any{
			"id":     "chatcmpl-mock-1",
			"object": "chat.completion",
			"model":  req.ModelID,
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": text,
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     10,
				"completion_tokens": 6,
				"total_tokens":      16,
			},
		})
		s.sendUnaryHTTP(req.RequestID, payload)
		return
	}
	part1, part2 := splitHalf(text)
	chunks := []string{
		mustSSEData(map[string]any{
			"id":     "chatcmpl-mock-stream",
			"object": "chat.completion.chunk",
			"model":  req.ModelID,
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{"role": "assistant", "content": part1},
			}},
		}),
		mustSSEData(map[string]any{
			"id":     "chatcmpl-mock-stream",
			"object": "chat.completion.chunk",
			"model":  req.ModelID,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"content": part2},
				"finish_reason": "stop",
			}},
		}),
		"data: [DONE]\n\n",
	}
	s.sendStreamHTTP(req.RequestID, chunks)
}

func (s *server) serveAnthropic(req proto.Message, region string, account string) {
	text := fmt.Sprintf("plugin-anthropic-ok:%s:%s:%s", req.ModelID, region, account)
	if !req.Stream {
		payload, _ := json.Marshal(map[string]any{
			"id":    "msg-mock-1",
			"type":  "message",
			"role":  "assistant",
			"model": req.ModelID,
			"content": []map[string]any{{
				"type": "text",
				"text": text,
			}},
			"stop_reason": "end_turn",
			"usage": map[string]any{
				"input_tokens":  12,
				"output_tokens": 8,
			},
		})
		s.sendUnaryHTTP(req.RequestID, payload)
		return
	}
	part1, part2 := splitHalf(text)
	chunks := []string{
		mustNamedSSE("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":      "msg-mock-stream",
				"type":    "message",
				"role":    "assistant",
				"model":   req.ModelID,
				"content": []any{},
				"usage":   map[string]any{"input_tokens": 12, "output_tokens": 1},
			},
		}),
		mustNamedSSE("content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         0,
			"content_block": map[string]any{"type": "text", "text": ""},
		}),
		mustNamedSSE("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "text_delta", "text": part1},
		}),
		mustNamedSSE("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "text_delta", "text": part2},
		}),
		mustNamedSSE("content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": 0,
		}),
		mustNamedSSE("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn"},
			"usage": map[string]any{"output_tokens": 8},
		}),
		mustNamedSSE("message_stop", map[string]any{
			"type": "message_stop",
		}),
	}
	s.sendStreamHTTP(req.RequestID, chunks)
}

func (s *server) sendUnaryHTTP(requestID string, body []byte) {
	reply := proto.NewMessage(proto.MessageHTTPResponse)
	reply.RequestID = requestID
	reply.Status = proto.StatusSuccess
	reply.StatusCode = 200
	reply.ResponseHeaders = map[string][]string{"Content-Type": {"application/json"}}
	reply.BodyBase64 = base64.StdEncoding.EncodeToString(body)
	s.send(reply)
}

func (s *server) sendStreamHTTP(requestID string, chunks []string) {
	head := proto.NewMessage(proto.MessageHTTPHead)
	head.RequestID = requestID
	head.StatusCode = 200
	head.ResponseHeaders = map[string][]string{"Content-Type": {"text/event-stream"}}
	s.send(head)

	for _, chunk := range chunks {
		frame := proto.NewMessage(proto.MessageHTTPChunk)
		frame.RequestID = requestID
		frame.DataBase64 = base64.StdEncoding.EncodeToString([]byte(chunk))
		s.send(frame)
	}

	end := proto.NewMessage(proto.MessageHTTPEnd)
	end.RequestID = requestID
	end.Status = proto.StatusSuccess
	s.send(end)
}

func regionFromConfig(cfg map[string]any) string {
	if raw, ok := cfg["region"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	return defaultRegion
}

func readSavedAuth(instanceDir string) (persistedAuth, bool) {
	raw, err := os.ReadFile(filepath.Join(instanceDir, authFileName))
	if err != nil {
		return persistedAuth{}, false
	}
	var saved persistedAuth
	if err := json.Unmarshal(raw, &saved); err != nil {
		return persistedAuth{}, false
	}
	return saved, true
}

func writeSavedAuth(instanceDir string, saved persistedAuth) error {
	if err := os.MkdirAll(instanceDir, 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(instanceDir, authFileName), append(payload, '\n'), 0o600)
}

func splitHalf(text string) (string, string) {
	mid := len(text) / 2
	if mid == 0 {
		return text, ""
	}
	return text[:mid], text[mid:]
}

func mustSSEData(obj any) string {
	payload, _ := json.Marshal(obj)
	return "data: " + string(payload) + "\n\n"
}

func mustNamedSSE(event string, obj any) string {
	payload, _ := json.Marshal(obj)
	return "event: " + event + "\ndata: " + string(payload) + "\n\n"
}
