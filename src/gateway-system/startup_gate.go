package gateway

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

// StartupGateConfig 描述启动闸门监听所需的最小依赖：只需端口、鉴权身份与版本资料，
// 不依赖业务存储或核心系统，可在数据迁移前第一时间打开端口。
type StartupGateConfig struct {
	Addr         string
	Key          string
	BoxRelease   types.EucliBoxRelease
	Access       AccessSystem
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

// StartupGate 在数据迁移与系统初始化期间率先接管网关监听端口：
//   - 未激活前：仅放行经鉴权的 GET /api/release 返回实时迁移进度，所有业务读写一律返回 503；
//   - Activate 后：在同一监听器上原子切换至完整网关处理入口，零断连、零重绑端口。
type StartupGate struct {
	config   StartupGateConfig
	server   *http.Server
	endpoint string

	mu     sync.RWMutex
	status types.BoxStartupStatus

	active atomic.Pointer[http.Handler]
}

// StartStartupGate 立即监听网关端口并启动启动闸门 HTTP 服务。
func StartStartupGate(config StartupGateConfig, initial types.BoxStartupStatus) (*StartupGate, error) {
	if strings.TrimSpace(config.Addr) == "" {
		return nil, gatewayInvalid("startup gate listen address is required", nil)
	}
	if config.ReadTimeout == 0 {
		config.ReadTimeout = 15 * time.Second
	}
	if config.WriteTimeout == 0 {
		config.WriteTimeout = 60 * time.Second
	}
	listener, err := net.Listen("tcp", config.Addr)
	if err != nil {
		return nil, gatewayServerFailed("failed to listen gateway address", err)
	}
	gate := &StartupGate{
		config:   config,
		endpoint: endpointFromListener(listener.Addr()),
		status:   initial,
	}
	gate.server = &http.Server{
		Addr:         config.Addr,
		Handler:      gate.Handler(),
		ReadTimeout:  config.ReadTimeout,
		WriteTimeout: config.WriteTimeout,
	}
	go func() {
		err := gate.server.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("gateway startup gate error: %v", err)
		}
	}()
	return gate, nil
}

// Endpoint 返回已绑定的实际本地地址（http://127.0.0.1:<port>）。
func (g *StartupGate) Endpoint() string {
	return g.endpoint
}

// UpdateStatus 原子刷新当前启动与迁移进度快照。
func (g *StartupGate) UpdateStatus(status types.BoxStartupStatus) {
	g.mu.Lock()
	g.status = status
	g.mu.Unlock()
}

// Status 返回当前进度快照副本。
func (g *StartupGate) Status() types.BoxStartupStatus {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.status
}

// Activate 原子切换到正式业务网关入口，此后所有请求直接由完整网关处理。
func (g *StartupGate) Activate(handler http.Handler) {
	if handler == nil {
		return
	}
	g.mu.Lock()
	g.status = types.BoxStartupStatus{
		Phase:   types.StartupPhaseReady,
		Ready:   true,
		Percent: 100,
		Message: "eucli-box 已就绪",
	}
	g.mu.Unlock()
	g.active.Store(&handler)
}

// Shutdown 优雅关闭启动闸门承载的 HTTP 服务。
func (g *StartupGate) Shutdown(ctx context.Context) error {
	if g.server == nil {
		return nil
	}
	if err := g.server.Shutdown(ctx); err != nil {
		return gatewayServerFailed("failed to shutdown gateway server", err)
	}
	return nil
}

// Handler 返回支持原子切换的根 HTTP 处理器。
func (g *StartupGate) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if active := g.active.Load(); active != nil {
			(*active).ServeHTTP(w, r)
			return
		}
		g.servePending(w, r)
	})
}

func (g *StartupGate) servePending(w http.ResponseWriter, r *http.Request) {
	if err := g.validateKey(r); err != nil {
		writeError(w, err)
		return
	}
	status := g.Status()
	if r.Method == http.MethodGet && r.URL.Path == "/api/release" {
		info := types.EucliBoxReleaseInfo{
			Version:     g.config.BoxRelease.Version,
			DataVersion: g.config.BoxRelease.DataVersion,
			Startup:     &status,
		}
		if compat := clientCompatibilityForVersion(r, g.config.BoxRelease.Version); compat != nil {
			info.ClientCompatibility = compat
		}
		writeData(w, http.StatusOK, info)
		return
	}
	message := strings.TrimSpace(status.Message)
	if message == "" {
		message = "eucli-box 正在升级数据，请稍候完成后再试"
	}
	writeError(w, gatewayBoxMigrating(message, status))
}

func (g *StartupGate) validateKey(r *http.Request) error {
	requestKey := extractRequestKey(r)
	if fixedKey := strings.TrimSpace(g.config.Key); fixedKey != "" {
		if requestKey == fixedKey {
			return nil
		}
	}
	if g.config.Access != nil && g.config.Access.VerifyKey(r.Context(), requestKey).Valid {
		return nil
	}
	if strings.TrimSpace(g.config.Key) == "" && g.config.Access == nil {
		return nil
	}
	return gatewayNotAuthorized("eucli-box key mismatch", nil)
}

func clientCompatibilityForVersion(r *http.Request, boxVersion string) *types.CompatibilityStatus {
	version := strings.TrimSpace(r.Header.Get(clientVersionHeader))
	minimum := strings.TrimSpace(r.Header.Get(clientMinimumVersionHeader))
	maximum := strings.TrimSpace(r.Header.Get(clientMaximumVersionHeader))
	if version == "" && minimum == "" && maximum == "" {
		return nil
	}
	compatibility := types.EucliBoxCompatibility{MinimumVersion: minimum, MaximumVersionExclusive: maximum}
	status := release.AssessEucliBoxCompatibility(version, boxVersion, compatibility)
	return &status
}
