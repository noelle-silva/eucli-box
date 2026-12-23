package gateway

import "net/http"

// registerACPRoutes 注册 ACP WebSocket 协议端点：
// 仅在装配了 ACP 子系统时注册，复用网关统一业务身份与长期端口连接管理。
func (s *system) registerACPRoutes() {
	if s.acp == nil {
		return
	}
	s.mux.HandleFunc("GET /ws/acp", s.handleACPWebSocket)
}

func (s *system) handleACPWebSocket(w http.ResponseWriter, r *http.Request) {
	longTermKeyID := longTermKeyIDFromContext(r)
	if err := s.validateACPWebSocketRequest(r, longTermKeyID); err != nil {
		writeError(w, err)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	clearWebSocketDeadlines(conn)
	s.addConnection(conn)
	defer func() {
		s.removeConnection(conn)
		if longTermKeyID != "" && s.access != nil {
			s.access.UnregisterConnection(longTermKeyID, conn)
		}
		_ = conn.Close()
	}()
	if longTermKeyID != "" && s.access != nil {
		s.access.RegisterConnection(longTermKeyID, conn)
	}
	_ = s.acp.ServeWebSocket(r.Context(), conn)
}

func (s *system) validateACPWebSocketRequest(r *http.Request, longTermKeyID string) error {
	if longTermKeyID != "" {
		return nil
	}
	if err := s.validateRequestKey(r); err != nil {
		return err
	}
	return s.validateClientCompatibility(r)
}
