package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"devtools/eucli-mock-llm/engine"
)

// healthSnapshot 是 GET /health 的响应负载。
type healthSnapshot struct {
	Status    string `json:"status"`
	Models    int    `json:"models"`
	Scenarios int    `json:"scenarios"`
}

// scenarioListPayload 是 GET /_mock/scenarios 的响应负载。
type scenarioListPayload struct {
	Scenarios []engine.ScenarioSummary `json:"scenarios"`
}

// requestListPayload 是 GET /_mock/requests 的响应负载。
type requestListPayload struct {
	Requests []engine.CapturedRequest `json:"requests"`
}

// reloadPayload 是 POST /_mock/reload 成功后的响应负载。
type reloadPayload struct {
	Reloaded  bool `json:"reloaded"`
	Models    int  `json:"models"`
	Scenarios int  `json:"scenarios"`
}

// adminErrorPayload 是运维端点的统一错误响应负载。
type adminErrorPayload struct {
	Error string `json:"error"`
}

// handleHealth 汇报服务健康状态与当前加载的模型/场景数量。
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	eng := s.Engine()
	writeJSON(w, http.StatusOK, healthSnapshot{
		Status:    "ok",
		Models:    len(eng.Models("")),
		Scenarios: len(eng.Scenarios()),
	})
}

// handleListScenarios 返回当前生效的全部场景元数据。
func (s *Server) handleListScenarios(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, scenarioListPayload{Scenarios: s.Engine().Scenarios()})
}

// handleListRequests 返回最近的请求观测记录，支持可选 ?limit=N 截取最近的 N 条。
func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	limit, err := parseRequestLimit(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErrorPayload{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, requestListPayload{Requests: s.observer.Recent(limit)})
}

// handleResetRequests 清空全部请求观测记录。
func (s *Server) handleResetRequests(w http.ResponseWriter, _ *http.Request) {
	s.observer.Reset()
	w.WriteHeader(http.StatusNoContent)
}

// handleReload 通过配置的热重载函数原子替换当前引擎；
// 重载失败时保留旧引擎不变，保证运行中的服务持续可用。
func (s *Server) handleReload(w http.ResponseWriter, _ *http.Request) {
	if s.reloadFunc == nil {
		writeJSON(w, http.StatusNotImplemented, adminErrorPayload{Error: "未配置场景热重载能力"})
		return
	}
	eng, err := s.reloadFunc()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErrorPayload{Error: "热重载失败：" + err.Error()})
		return
	}
	if eng == nil {
		writeJSON(w, http.StatusBadRequest, adminErrorPayload{Error: "热重载失败：未返回有效引擎"})
		return
	}
	s.SetEngine(eng)
	writeJSON(w, http.StatusOK, reloadPayload{
		Reloaded:  true,
		Models:    len(eng.Models("")),
		Scenarios: len(eng.Scenarios()),
	})
}

// parseRequestLimit 解析可选的 limit 查询参数：缺省或空串表示不限，负数与非整数一律报错。
func parseRequestLimit(r *http.Request) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return 0, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("limit 参数必须是整数，实际为 %q", raw)
	}
	if limit < 0 {
		return 0, fmt.Errorf("limit 参数不能为负数，实际为 %d", limit)
	}
	return limit, nil
}
