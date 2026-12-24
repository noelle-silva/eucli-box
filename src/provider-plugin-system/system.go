package providerplugin

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
)

const (
	defaultUpdateWaitTimeout = 30 * time.Second
	defaultMigrationTimeout  = 60 * time.Second
)

// HTTPRequest 是 types.ProviderPluginHTTPRequest 的包内别名。
type HTTPRequest = types.ProviderPluginHTTPRequest

type System interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error

	ListPlugins(ctx context.Context) ([]types.ProviderPluginSummary, error)
	ReorderPlugins(ctx context.Context, pluginIDs []string) error
	LoadPlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	EnablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)
	DisablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error)

	ValidateInstanceConfig(ctx context.Context, pluginID string, instanceConfig map[string]any) error
	CleanupInstanceData(ctx context.Context, pluginID string, instanceID string) error

	StartAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthStartRequest) (types.ProviderPluginAuthResult, error)
	PollAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req types.ProviderPluginAuthPollRequest) (types.ProviderPluginAuthResult, error)
	AuthStatus(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) (types.ProviderPluginAuthStatus, error)
	LogoutAuth(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any) error

	ListModels(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, timeout time.Duration) ([]types.ModelInfo, error)
	ExecuteHTTP(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req HTTPRequest) (types.HTTPResponse, error)
	ExecuteHTTPStream(ctx context.Context, pluginID string, instanceID string, instanceConfig map[string]any, req HTTPRequest, onChunk types.HTTPStreamHandler) (types.HTTPResponse, error)

	InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error)
	UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error)
	ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error)
	PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error)
}

type EventObserver func(pluginID string, event string, payload map[string]any)

type Config struct {
	SourceDir        string
	DataDir          string
	Timeout          time.Duration
	MigrationTimeout time.Duration
	BoxVersion       string
	ProgramRoot      string
	Candidates       releasecheck.CandidateReader
	HTTPClient       release.HTTPDoer
	OnEvent          EventObserver
}

type system struct {
	sourceDir   string
	dataDir     string
	timeout     time.Duration
	boxVersion  string
	programRoot string
	candidates  releasecheck.CandidateReader
	httpClient  release.HTTPDoer
	onEvent     EventObserver

	mu                sync.Mutex
	orderMu           sync.Mutex
	residents         map[string]*session
	failures          map[string]string
	activities        map[string]*pluginActivity
	shuttingDown      bool
	updateWaitTimeout time.Duration
	migrationTimeout  time.Duration
}

func NewSystem(config Config) (System, error) {
	sourceDir := strings.TrimSpace(config.SourceDir)
	if sourceDir == "" {
		sourceDir = "provider-plugins"
	}
	dataDir := strings.TrimSpace(config.DataDir)
	if dataDir == "" {
		dataDir = datapaths.ProviderPluginsDataDir("data")
	}
	sourceAbs, err := filepath.Abs(sourceDir)
	if err != nil {
		return nil, pluginInvalid("failed to resolve provider plugin source directory", err)
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, pluginInvalid("failed to resolve provider plugin data directory", err)
	}
	if config.Timeout == 0 {
		config.Timeout = 15 * time.Second
	}
	if config.Timeout < 0 {
		return nil, pluginInvalid("provider plugin timeout cannot be negative", nil)
	}
	if config.MigrationTimeout == 0 {
		config.MigrationTimeout = defaultMigrationTimeout
	}
	if config.MigrationTimeout < 0 {
		return nil, pluginInvalid("provider plugin migration timeout cannot be negative", nil)
	}
	boxVersion := strings.TrimSpace(config.BoxVersion)
	if boxVersion == "" {
		info, err := boxrelease.Load()
		if err != nil {
			return nil, pluginInvalid("eucli-box 发布资料无效", err)
		}
		boxVersion = info.Version
	}
	if err := release.ValidateVersion(boxVersion); err != nil {
		return nil, pluginInvalid(fmt.Sprintf("eucli-box 版本无效：%v", err), err)
	}
	programRoot := strings.TrimSpace(config.ProgramRoot)
	if programRoot != "" {
		if config.Candidates == nil {
			return nil, pluginInvalid("official candidate reader is required for managed provider plugin programs", nil)
		}
		if config.HTTPClient == nil {
			return nil, pluginInvalid("download client is required for managed provider plugin programs", nil)
		}
		programAbs, absErr := filepath.Abs(programRoot)
		if absErr != nil {
			return nil, pluginInvalid("failed to resolve provider plugin program root", absErr)
		}
		programRoot = filepath.Clean(programAbs)
	}
	return &system{
		sourceDir:         filepath.Clean(sourceAbs),
		dataDir:           filepath.Clean(dataAbs),
		timeout:           config.Timeout,
		boxVersion:        boxVersion,
		programRoot:       programRoot,
		candidates:        config.Candidates,
		httpClient:        config.HTTPClient,
		onEvent:           config.OnEvent,
		residents:         map[string]*session{},
		failures:          map[string]string{},
		activities:        map[string]*pluginActivity{},
		updateWaitTimeout: defaultUpdateWaitTimeout,
		migrationTimeout:  config.MigrationTimeout,
	}, nil
}

func (s *system) Start(ctx context.Context) error {
	index, err := s.discover(ctx)
	if err != nil {
		return err
	}
	for _, record := range index.records {
		if record.status != types.ProviderPluginStatusActive || !record.enabled {
			continue
		}
		if !record.manifest.Hosting.Resident || record.manifest.Hosting.Start != types.ProviderPluginStartBoot {
			continue
		}
		if _, err := s.ensureResidentSession(ctx, record); err != nil {
			s.setFailure(record.manifest.ID, err.Error())
		}
	}
	return nil
}

func (s *system) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.shuttingDown = true
	s.mu.Unlock()
	s.stopAllResident(ctx)
	return nil
}

func (s *system) setFailure(pluginID string, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	message = strings.TrimSpace(message)
	if message == "" {
		delete(s.failures, pluginID)
		return
	}
	s.failures[pluginID] = message
}

func (s *system) getFailure(pluginID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failures[pluginID]
}
