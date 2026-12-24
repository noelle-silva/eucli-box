package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"eucli-box/internal/boxrelease"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/installsource"
	"eucli-box/pkg/launchconfig"
	"eucli-box/pkg/localrun"
	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/serviceprofile"
	"eucli-box/pkg/types"
	accesssystem "eucli-box/src/access-system"
	acpsystem "eucli-box/src/acp-system"
	agentruntime "eucli-box/src/agent-runtime-system"
	aiassist "eucli-box/src/ai-assist-system"
	apirelay "eucli-box/src/api-relay-system"
	datamigration "eucli-box/src/data-migration-system"
	boxmigrations "eucli-box/src/data-migration-system/migrations"
	datastorage "eucli-box/src/data-storage-system"
	gateway "eucli-box/src/gateway-system"
	modelprovider "eucli-box/src/model-provider-system"
	networkrequest "eucli-box/src/network-request-system"
	permission "eucli-box/src/permission-system"
	placeholdersystem "eucli-box/src/placeholder-system"
	providerplugin "eucli-box/src/provider-plugin-system"
	releasesourcesystem "eucli-box/src/release-source-system"
	requestrecord "eucli-box/src/request-record-system"
	roleprompt "eucli-box/src/role-prompt-system"
	systemplugin "eucli-box/src/system-plugin-system"
	toolcalling "eucli-box/src/tool-calling-system"
)

const (
	envDataDir       = "EUCLI_BOX_DATA_DIR"
	envInstance      = "EUCLI_BOX_INSTANCE"
	envPort          = "EUCLI_BOX_PORT"
	envSecretKeyPath = "EUCLI_BOX_SECRET_KEY_PATH"
)

type cliOptions struct {
	dataDir       string
	instance      string
	port          string
	secretKeyPath string
	acp           bool
	acpURL        string
	acpKey        string
}

func parseCLIOptions(args []string, stderr io.Writer) (cliOptions, bool, error) {
	flags := flag.NewFlagSet("eucli-box", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "覆盖数据目录的绝对路径（可用 "+envDataDir+" 覆盖）")
	instance := flags.String("instance", "", "当前实例标识，记录在启动日志中（可用 "+envInstance+" 覆盖）")
	port := flags.String("port", "", "覆盖网关监听端口（1-65535，或 0 表示由系统动态分配空闲端口；可用 "+envPort+" 覆盖）")
	secretKeyPath := flags.String("secret-key-path", "", "非 Windows 平台本地主密钥文件的绝对路径（可用 "+envSecretKeyPath+" 覆盖）")
	acpMode := flags.Bool("acp", false, "以 ACP stdio 桥接模式启动，连接已运行的单实例 eucli-box 服务")
	acpURL := flags.String("acp-url", "", "ACP 模式目标主服务地址（HTTP/WS URL，可用 "+envACPURL+" 覆盖；留空时读取 service-profile.json）")
	acpKey := flags.String("acp-key", "", "ACP 模式目标主服务访问密钥（可用 "+envACPKey+" 覆盖；留空时读取 service-profile.json）")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cliOptions{}, true, nil
		}
		return cliOptions{}, false, err
	}
	if flags.NArg() > 0 {
		return cliOptions{}, false, fmt.Errorf("eucli-box 不接受位置参数：%v", flags.Args())
	}
	return cliOptions{
		dataDir:       strings.TrimSpace(*dataDir),
		instance:      strings.TrimSpace(*instance),
		port:          strings.TrimSpace(*port),
		secretKeyPath: strings.TrimSpace(*secretKeyPath),
		acp:           *acpMode,
		acpURL:        strings.TrimSpace(*acpURL),
		acpKey:        strings.TrimSpace(*acpKey),
	}, false, nil
}

func main() {
	opts, helpShown, err := parseCLIOptions(os.Args[1:], os.Stderr)
	if err != nil {
		log.Fatal(err)
	}
	if helpShown {
		return
	}
	if err := run(opts); err != nil {
		log.Fatal(err)
	}
}

func run(opts cliOptions) (runErr error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if opts.acp {
		log.SetOutput(os.Stderr)
		return runACPRelay(ctx, opts, os.Stdin, os.Stdout, os.Getenv)
	}
	boxRelease, err := boxrelease.Load()
	if err != nil {
		return fmt.Errorf("load eucli-box release metadata: %w", err)
	}
	log.Printf("eucli-box v%s", boxRelease.Version)

	networkSystem, err := networkrequest.NewSystem(networkrequest.Config{MaxTimeout: time.Millisecond * time.Duration(types.ModelRequestCompletionTimeoutMaxMs)})
	if err != nil {
		return fmt.Errorf("start network request system: %w", err)
	}
	log.Printf("[1/13] network-request-system ✓")

	officialDoer := boxOfficialHTTPDoer{network: networkSystem}
	officialChecker, err := releasecheck.New(releasecheck.Config{
		Client:       officialDoer,
		IndexBase:    strings.TrimSpace(os.Getenv("EUCLI_BOX_RELEASE_INDEX_BASE")),
		DownloadBase: strings.TrimSpace(os.Getenv("EUCLI_BOX_RELEASE_DOWNLOAD_BASE")),
	})
	if err != nil {
		return fmt.Errorf("create official candidate checker: %w", err)
	}

	layout, runtimeCfg, err := prepareInstance(opts)
	if err != nil {
		return err
	}
	if runtimeCfg.secretKeyPath != "" && runtime.GOOS != "windows" {
		if err := os.Setenv(envSecretKeyPath, runtimeCfg.secretKeyPath); err != nil {
			return fmt.Errorf("设置本地主密钥路径失败：%w", err)
		}
	}
	dataLock, err := localrun.AcquireDataLock(layout.dataDir)
	if err != nil {
		return err
	}
	defer func() {
		if releaseErr := dataLock.Release(); releaseErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("释放数据目录锁失败：%w", releaseErr))
		}
	}()

	early, migrationSession, err := runStartupMigration(ctx, layout.dataDir, runtimeCfg, boxRelease)
	if err != nil {
		return err
	}
	defer func() {
		if early != nil && early.gate != nil && !early.handedOff {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = early.gate.Shutdown(shutdownCtx)
		}
	}()
	migrationCompleted := false
	defer func() {
		if !migrationCompleted {
			if recoverErr := migrationSession.Recover(context.Background()); recoverErr != nil {
				log.Printf("数据恢复失败：%v（现场保留在迁移工作区，需要人工处理）", recoverErr)
			}
		}
	}()
	storageSystem, err := datastorage.NewSystem(datastorage.Config{RootDir: layout.dataDir, ToolBodiesRoot: layout.toolBodiesRoot})
	if err != nil {
		return fmt.Errorf("start data storage system: %w", err)
	}
	if err := storageSystem.Initialize(ctx); err != nil {
		return fmt.Errorf("initialize data storage system: %w", err)
	}
	log.Printf("[3/13] data-storage-system     ✓  (%s)", layout.dataDir)

	// 安装来源配置按发布物类别各自独立：每类一份配置与货架注册表，互不牵连；
	// 某类配置损坏时该类进入「配置不可用」状态，本体照常启动，重新设置即可重建。
	install, err := loadInstallContext(ctx, storageSystem, officialChecker, officialDoer)
	if err != nil {
		return err
	}
	log.Printf("[2.6/13] candidate reader %s (tool-source: %s, plugin-source: %s, provider-plugin-source: %s)", programStatusLabel(layout.programsRoot), installSourceLabel(install.toolState), installSourceLabel(install.pluginState), installSourceLabel(install.providerPluginState))

	systems, err := startCoreSystems(ctx, networkSystem, storageSystem, layout, boxRelease, officialChecker, install)
	if err != nil {
		return err
	}

	binding, err := startGateway(layout.dataDir, runtimeCfg.port, runtimeCfg.ephemeralPort, boxRelease.Version, systems, install, early)
	if err != nil {
		return err
	}
	endpoint, actualPort, err := activateGatewayListener(ctx, binding, early)
	if err != nil {
		return err
	}
	binding.access.SetLocalEntrypointPort(actualPort)
	if err := migrationSession.Complete(ctx); err != nil {
		return fmt.Errorf("数据迁移收尾失败：%w", err)
	}
	migrationCompleted = true
	if early != nil && early.gate != nil {
		early.gate.Activate(binding.gateway.Handler())
		early.handedOff = true
	}
	binding.access.Start(ctx)
	log.Printf("eucli-box v%s is ready — listening on %s", boxRelease.Version, endpoint)
	stopMaintenance, maintenanceDone := startStartupMaintenance(ctx, storageSystem, systems.runtime)

	<-ctx.Done()
	stopMaintenance()
	return shutdownRuntime(binding, early, systems, maintenanceDone)
}

func runStartupMigration(ctx context.Context, dataDir string, runtimeCfg runtimeOverrides, boxRelease types.EucliBoxRelease) (*earlyMigrationGate, *datamigration.Session, error) {
	if err := boxmigrations.RegisterAll(); err != nil {
		return nil, nil, fmt.Errorf("登记正式数据迁移步骤失败：%w", err)
	}
	plan, err := datamigration.Inspect(ctx, dataDir, boxRelease.DataVersion)
	if err != nil {
		return nil, nil, fmt.Errorf("数据迁移准备失败：%w", err)
	}
	early, err := startEarlyMigrationGateIfNeeded(dataDir, runtimeCfg, boxRelease, plan)
	if err != nil {
		return nil, nil, err
	}
	var progressObserver datamigration.ProgressObserver
	if early != nil && early.gate != nil {
		progressObserver = early.gate.UpdateStatus
	}
	migrationSession, err := datamigration.PrepareWithProgress(ctx, dataDir, boxRelease.DataVersion, progressObserver)
	if err != nil {
		shutdownEarlyGate(early)
		return nil, nil, fmt.Errorf("数据迁移准备失败：%w", err)
	}
	if err := migrationSession.Run(ctx); err != nil {
		shutdownEarlyGate(early)
		return nil, nil, fmt.Errorf("数据迁移执行失败：%w", err)
	}
	outcome := migrationSession.Outcome()
	log.Printf("数据迁移结果：%s（数据版本 %s → %s）", outcome.State, outcome.From, outcome.To)
	if early != nil && early.gate != nil {
		early.gate.UpdateStatus(types.BoxStartupStatus{
			Phase:       types.StartupPhaseInitializing,
			Ready:       false,
			Stage:       types.StartupStageStartingSystems,
			FromVersion: plan.FromVersion,
			ToVersion:   plan.ToVersion,
			StepTotal:   plan.StepTotal,
			Percent:     90,
			Message:     "数据迁移已完成，正在启动核心服务…",
		})
	}
	return early, migrationSession, nil
}

func shutdownEarlyGate(early *earlyMigrationGate) {
	if early == nil || early.gate == nil || early.handedOff {
		return
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = early.gate.Shutdown(shutdownCtx)
}

func shutdownRuntime(binding gatewayBinding, early *earlyMigrationGate, systems *coreSystems, maintenanceDone <-chan struct{}) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	binding.access.Shutdown(shutdownCtx)
	if early != nil && early.gate != nil {
		if err := early.gate.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown gateway startup gate: %w", err)
		}
	}
	if err := binding.gateway.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown gateway system: %w", err)
	}
	if err := systems.tools.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown tool calling system: %w", err)
	}
	if err := systems.systemPlugins.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown system plugin system: %w", err)
	}
	if systems.providerPlugins != nil {
		if err := systems.providerPlugins.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown provider plugin system: %w", err)
		}
	}
	select {
	case <-maintenanceDone:
	case <-shutdownCtx.Done():
		log.Printf("eucli-box: 后台启动维护未在停机预算内收尾：%v", shutdownCtx.Err())
	}
	return nil
}

// startStartupMaintenance 在服务就绪并开放网关后异步执行非关键维护：
// 先增量校验全领域索引，再按索引精准收口遗留崩溃会话；
// 返回的 cancel 与 done 供停机路径收口，确保在释放数据目录锁前停止全部后台写入。
func startStartupMaintenance(parent context.Context, storage datastorage.System, runtime agentruntime.System) (context.CancelFunc, <-chan struct{}) {
	maintenanceCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if storage != nil {
			if err := storage.SyncIndexes(maintenanceCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("data-storage-system: 后台索引维护未完成（不阻断服务，相关读取会如实报错）：%v", err)
			}
		}
		if maintenanceCtx.Err() == nil && runtime != nil {
			runtime.RecoverPersistedSessions(maintenanceCtx)
		}
	}()
	return cancel, done
}

// instanceLayout 汇总本体程序区与数据目录的定位结果。
type instanceLayout struct {
	dataDir                 string
	programsRoot            string
	toolBodiesRoot          string
	pluginSourceDir         string
	providerPluginSourceDir string
}

// runtimeOverrides 汇总按「命令行 > 环境变量 > launch.local.json」解析后的运行期隔离参数。
type runtimeOverrides struct {
	instance      string
	dataDir       string
	explicitData  bool
	port          *int
	ephemeralPort bool
	secretKeyPath string
}

func resolveRuntimeOverrides(opts cliOptions, launchCfg launchconfig.Config, getenv func(string) string) (runtimeOverrides, error) {
	var out runtimeOverrides
	out.instance = launchCfg.Instance
	if raw := firstNonEmpty(opts.instance, getenv(envInstance)); raw != "" {
		validated, err := launchconfig.ValidateInstance(raw)
		if err != nil {
			return out, err
		}
		out.instance = validated
	}

	if opts.dataDir != "" {
		validated, err := launchconfig.ValidateDataDir(opts.dataDir)
		if err != nil {
			return out, err
		}
		out.dataDir = validated
		out.explicitData = true
	} else if envDir := strings.TrimSpace(getenv(envDataDir)); envDir != "" {
		out.dataDir = filepath.Clean(envDir)
		out.explicitData = true
	} else if launchCfg.DataDir != "" {
		out.dataDir = filepath.Join(launchCfg.DataDir, "data")
		out.explicitData = true
	}

	out.port = launchCfg.Port
	if rawPort := firstNonEmpty(opts.port, getenv(envPort)); rawPort != "" {
		parsed, err := strconv.Atoi(rawPort)
		if err != nil || parsed < 0 || parsed > 65535 {
			return out, fmt.Errorf("port %q 无效：必须是 0 或 1-65535 之间的整数", rawPort)
		}
		if parsed == 0 {
			out.port = nil
			out.ephemeralPort = true
		} else {
			p := parsed
			out.port = &p
		}
	}

	if opts.secretKeyPath != "" {
		validated, err := launchconfig.ValidateDataDir(opts.secretKeyPath)
		if err != nil {
			return out, fmt.Errorf("secret-key-path 必须是绝对路径：%w", err)
		}
		out.secretKeyPath = validated
	} else if strings.TrimSpace(getenv(envSecretKeyPath)) == "" && out.explicitData {
		// 显式指定隔离数据目录且未单独配置主密钥路径时，自动把非 Windows 主密钥收口进本实例数据目录，避免越界写入 ~/.config。
		out.secretKeyPath = filepath.Join(out.dataDir, "secret.key")
	}

	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseEndpointPort(endpoint string) (int, bool) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

// prepareInstance 定位本体实例根、加载启动配置并按优先级应用运行期隔离参数。
func prepareInstance(opts cliOptions) (instanceLayout, runtimeOverrides, error) {
	var layout instanceLayout
	var overrides runtimeOverrides
	executablePath, err := os.Executable()
	if err != nil {
		return layout, overrides, fmt.Errorf("locate eucli-box executable: %w", err)
	}
	instanceRoot := filepath.Dir(filepath.Clean(executablePath))
	launchCfg, err := launchconfig.LoadFromDir(instanceRoot)
	if err != nil {
		return layout, overrides, fmt.Errorf("加载启动配置失败：%w", err)
	}
	overrides, err = resolveRuntimeOverrides(opts, launchCfg, os.Getenv)
	if err != nil {
		return layout, overrides, fmt.Errorf("运行期隔离参数无效：%w", err)
	}
	if overrides.instance != "" {
		log.Printf("launch instance: %s", overrides.instance)
	}
	layout = instanceLayout{
		programsRoot:            filepath.Join(instanceRoot, "programs"),
		toolBodiesRoot:          filepath.Join(instanceRoot, "programs", "ai-tools"),
		pluginSourceDir:         filepath.Join(instanceRoot, "programs", "system-plugins"),
		providerPluginSourceDir: filepath.Join(instanceRoot, "programs", "provider-plugins"),
	}
	for _, directory := range []string{layout.programsRoot, layout.toolBodiesRoot, layout.pluginSourceDir, layout.providerPluginSourceDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return layout, overrides, fmt.Errorf("建立程序区 %s 失败：%w", directory, err)
		}
	}
	if overrides.dataDir != "" {
		if err := os.MkdirAll(overrides.dataDir, 0o755); err != nil {
			return layout, overrides, fmt.Errorf("建立数据目录 %s 失败：%w", overrides.dataDir, err)
		}
		layout.dataDir = overrides.dataDir
		return layout, overrides, nil
	}
	layout.dataDir = filepath.Join(instanceRoot, "data")
	return layout, overrides, nil
}

// installContext 汇总某次启动的安装来源状态与按类别隔离的候选读取能力。
type installContext struct {
	toolState                *installsource.State
	pluginState              *installsource.State
	providerPluginState      *installsource.State
	remote                   remoteStoreDoer
	fetch                    releaseFetchDoer
	toolCandidates           *installsource.CandidateSelector
	pluginCandidates         *installsource.CandidateSelector
	providerPluginCandidates *installsource.CandidateSelector
}

// loadInstallContext 加载三类发布物的安装来源，并装配来源门控与候选选择器。
func loadInstallContext(ctx context.Context, storage datastorage.System, officialChecker *releasecheck.Checker, officialDoer boxOfficialHTTPDoer) (installContext, error) {
	var install installContext
	toolState, err := loadInstallSourceState(ctx, storage, types.ReleaseArtifactKindTool)
	if err != nil {
		return install, err
	}
	pluginState, err := loadInstallSourceState(ctx, storage, types.ReleaseArtifactKindPlugin)
	if err != nil {
		return install, err
	}
	providerPluginState, err := loadInstallSourceState(ctx, storage, types.ReleaseArtifactKindProviderPlugin)
	if err != nil {
		return install, err
	}
	install.toolState = toolState
	install.pluginState = pluginState
	install.providerPluginState = providerPluginState
	install.remote = newRemoteStoreDoer(officialDoer.network, toolState, pluginState, providerPluginState)
	install.fetch = releaseFetchDoer{official: officialDoer, remote: install.remote}
	install.toolCandidates, err = installsource.NewCandidateSelector(toolState, officialChecker, install.remote, types.ReleaseArtifactKindTool)
	if err != nil {
		return install, err
	}
	install.pluginCandidates, err = installsource.NewCandidateSelector(pluginState, officialChecker, install.remote, types.ReleaseArtifactKindPlugin)
	if err != nil {
		return install, err
	}
	install.providerPluginCandidates, err = installsource.NewCandidateSelector(providerPluginState, officialChecker, install.remote, types.ReleaseArtifactKindProviderPlugin)
	if err != nil {
		return install, err
	}
	return install, nil
}

// coreSystems 汇总网关启动所需的业务系统。
type coreSystems struct {
	storage         datastorage.System
	requestRecord   requestrecord.System
	providerPlugins providerplugin.System
	provider        modelprovider.System
	relay           apirelay.System
	roles           roleprompt.System
	permission      permission.System
	tools           toolcalling.System
	systemPlugins   systemplugin.System
	placeholders    placeholdersystem.System
	runtime         agentruntime.System
	acp             acpsystem.System
	assist          aiassist.System
	releaseSource   releasesourcesystem.System
}

// startCoreSystems 按依赖顺序启动业务系统，并连接工具消息与确认能力。
func startCoreSystems(ctx context.Context, networkSystem networkrequest.System, storageSystem datastorage.System, layout instanceLayout, boxRelease types.EucliBoxRelease, officialChecker *releasecheck.Checker, install installContext) (*coreSystems, error) {
	systems := &coreSystems{storage: storageSystem}
	var err error
	if systems.requestRecord, err = requestrecord.NewSystem(networkSystem, storageSystem); err != nil {
		return nil, fmt.Errorf("start request record system: %w", err)
	}
	log.Printf("[3.5/13] request-record-system    ✓")

	providerPluginDataDir := datapaths.ProviderPluginsDataDir(layout.dataDir)
	if systems.providerPlugins, err = providerplugin.NewSystem(providerplugin.Config{
		SourceDir:   layout.providerPluginSourceDir,
		DataDir:     providerPluginDataDir,
		BoxVersion:  boxRelease.Version,
		ProgramRoot: layout.providerPluginSourceDir,
		Candidates:  install.providerPluginCandidates,
		HTTPClient:  install.fetch,
		OnEvent: func(pluginID string, event string, _ map[string]any) {
			log.Printf("[provider-plugin:%s] event %s", pluginID, event)
		},
	}); err != nil {
		return nil, fmt.Errorf("start provider plugin system: %w", err)
	}
	if err := systems.providerPlugins.Start(ctx); err != nil {
		return nil, fmt.Errorf("initialize provider plugin system: %w", err)
	}
	log.Printf("[3.8/13] provider-plugin-system   ✓")

	if systems.provider, err = modelprovider.NewSystem(modelprovider.Config{ProviderPlugins: systems.providerPlugins}, systems.requestRecord, storageSystem); err != nil {
		return nil, fmt.Errorf("start model provider system: %w", err)
	}
	log.Printf("[4/13] model-provider-system   ✓")

	if systems.relay, err = apirelay.NewSystem(systems.provider); err != nil {
		return nil, fmt.Errorf("start api relay system: %w", err)
	}
	log.Printf("[4.5/13] api-relay-system        ✓")

	if systems.roles, err = roleprompt.NewSystem(roleprompt.Config{}, storageSystem, systems.provider); err != nil {
		return nil, fmt.Errorf("start role prompt system: %w", err)
	}
	log.Printf("[5/13] role-prompt-system      ✓")

	if systems.permission, err = permission.NewSystem(permission.Config{}, systems.roles); err != nil {
		return nil, fmt.Errorf("start permission system: %w", err)
	}
	log.Printf("[6/13] permission-system       ✓")

	if systems.tools, err = toolcalling.NewSystem(toolcalling.Config{
		BoxVersion:  boxRelease.Version,
		ProgramRoot: layout.toolBodiesRoot,
		DataRoot:    layout.dataDir,
		Candidates:  install.toolCandidates,
		HTTPClient:  install.fetch,
	}, systems.permission, storageSystem); err != nil {
		return nil, fmt.Errorf("start tool calling system: %w", err)
	}
	if err := systems.tools.StartWarmup(ctx); err != nil {
		return nil, fmt.Errorf("start tool warmup scheduler: %w", err)
	}
	log.Printf("[7/13] tool-calling-system     ✓")

	pluginDataDir := datapaths.SystemPluginsDataDir(layout.dataDir)
	if systems.systemPlugins, err = systemplugin.NewSystem(systemplugin.Config{
		SourceDir:   layout.pluginSourceDir,
		DataDir:     pluginDataDir,
		BoxVersion:  boxRelease.Version,
		ProgramRoot: layout.pluginSourceDir,
		Candidates:  install.pluginCandidates,
		HTTPClient:  install.fetch,
		OnEvent: func(pluginID string, event string, _ map[string]any) {
			log.Printf("[system-plugin:%s] event %s", pluginID, event)
		},
	}); err != nil {
		return nil, fmt.Errorf("start system plugin system: %w", err)
	}
	if err := systems.systemPlugins.Start(ctx); err != nil {
		return nil, fmt.Errorf("initialize system plugin system: %w", err)
	}
	log.Printf("[8/13] system-plugin-system    ✓")

	if systems.placeholders, err = placeholdersystem.NewSystem(placeholdersystem.Config{RootDir: layout.dataDir, SystemPlugins: systems.systemPlugins}); err != nil {
		return nil, fmt.Errorf("start placeholder system: %w", err)
	}
	log.Printf("[9/13] placeholder-system      ✓")

	if systems.runtime, err = agentruntime.NewSystem(agentruntime.Config{}, storageSystem, systems.roles, systems.provider, systems.tools, systems.placeholders); err != nil {
		return nil, fmt.Errorf("start agent runtime system: %w", err)
	}
	if err := systems.tools.SetMessageSystem(systems.runtime); err != nil {
		return nil, fmt.Errorf("connect tool message capability: %w", err)
	}
	if err := systems.tools.SetConfirmationBridge(systems.runtime); err != nil {
		return nil, fmt.Errorf("connect tool confirmation capability: %w", err)
	}
	log.Printf("[10/13] agent-runtime-system    ✓")

	if systems.acp, err = acpsystem.NewSystem(acpsystem.Config{
		AgentName:    "eucli-box",
		AgentTitle:   "Eucli Box",
		AgentVersion: boxRelease.Version,
	}, systems.runtime, storageSystem, systems.roles, storageSystem, systems.provider); err != nil {
		return nil, fmt.Errorf("start acp system: %w", err)
	}
	log.Printf("[10.5/13] acp-system            ✓")

	if systems.assist, err = aiassist.NewSystem(aiassist.Config{}, storageSystem, systems.provider); err != nil {
		return nil, fmt.Errorf("start ai assist system: %w", err)
	}
	log.Printf("[11/13] ai-assist-system        ✓")

	if systems.releaseSource, err = releasesourcesystem.NewSystemWithChecker(releasesourcesystem.Config{
		BoxVersion:      boxRelease.Version,
		RemoteClient:    install.remote,
		ProviderPlugins: systems.providerPlugins,
		States: map[string]releasesourcesystem.SourceState{
			types.ReleaseArtifactKindTool:           install.toolState,
			types.ReleaseArtifactKindPlugin:         install.pluginState,
			types.ReleaseArtifactKindProviderPlugin: install.providerPluginState,
		},
	}, officialChecker, systems.tools, systems.systemPlugins); err != nil {
		return nil, fmt.Errorf("start release source system: %w", err)
	}
	log.Printf("[12/13] release-source-system   ✓")
	return systems, nil
}

// gatewayBinding 汇总已建立的本地访问入口与服务画像端口。
type gatewayBinding struct {
	access  accesssystem.System
	gateway gateway.System
	port    int
}

// earlyMigrationGate 在需要执行数据迁移或恢复时预先开放网关端口并回报实时进度。
type earlyMigrationGate struct {
	access    accesssystem.System
	profile   serviceprofile.Profile
	gate      *gateway.StartupGate
	handedOff bool
}

func startEarlyMigrationGateIfNeeded(dataDir string, runtimeCfg runtimeOverrides, boxRelease types.EucliBoxRelease, plan datamigration.PreflightPlan) (*earlyMigrationGate, error) {
	if !plan.NeedsWork {
		return nil, nil
	}
	accessSystem, err := accesssystem.NewSystem(dataDir)
	if err != nil {
		return nil, fmt.Errorf("start access system: %w", err)
	}
	profile, err := serviceprofile.EnsureWithPortOverride(dataDir, runtimeCfg.port)
	if err != nil {
		return nil, fmt.Errorf("准备启动配置画像失败：%w", err)
	}
	listenAddr := profile.ListenAddr()
	if runtimeCfg.ephemeralPort {
		listenAddr = "127.0.0.1:0"
	}
	initial := types.BoxStartupStatus{
		Phase:       types.StartupPhaseMigrating,
		Ready:       false,
		Stage:       types.StartupStagePreparing,
		FromVersion: plan.FromVersion,
		ToVersion:   plan.ToVersion,
		StepTotal:   plan.StepTotal,
		Percent:     1,
		Message:     fmt.Sprintf("正在准备数据升级（%s → %s）…", plan.FromVersion, plan.ToVersion),
	}
	if plan.Recovering {
		initial.Stage = types.StartupStageRecovering
		initial.Message = "检测到上次未完成的迁移，正在自动恢复…"
	}
	gate, err := gateway.StartStartupGate(gateway.StartupGateConfig{
		Addr:       listenAddr,
		Key:        profile.Key,
		BoxRelease: boxRelease,
		Access:     accessSystem,
	}, initial)
	if err != nil {
		return nil, fmt.Errorf("start early migration gateway listener: %w", err)
	}
	log.Printf("eucli-box v%s is ready — listening on %s (migrating data %s → %s)", boxRelease.Version, gate.Endpoint(), plan.FromVersion, plan.ToVersion)
	return &earlyMigrationGate{access: accessSystem, profile: profile, gate: gate}, nil
}

func activateGatewayListener(ctx context.Context, binding gatewayBinding, early *earlyMigrationGate) (string, int, error) {
	if early != nil && early.gate != nil {
		endpoint := early.gate.Endpoint()
		actualPort := binding.port
		if parsedPort, ok := parseEndpointPort(endpoint); ok {
			actualPort = parsedPort
		}
		return endpoint, actualPort, nil
	}
	if err := binding.gateway.Start(ctx); err != nil {
		return "", 0, fmt.Errorf("start gateway listener: %w", err)
	}
	endpoint := binding.gateway.Endpoint()
	actualPort := binding.port
	if parsedPort, ok := parseEndpointPort(endpoint); ok {
		actualPort = parsedPort
	}
	return endpoint, actualPort, nil
}

// startGateway 建立访问系统、服务画像与网关系统，并把网关接到本地入口。
func startGateway(dataDir string, portOverride *int, ephemeralPort bool, boxVersion string, systems *coreSystems, install installContext, early *earlyMigrationGate) (gatewayBinding, error) {
	var binding gatewayBinding
	var (
		accessSystem accesssystem.System
		profile      serviceprofile.Profile
		err          error
	)
	if early != nil {
		accessSystem = early.access
		profile = early.profile
	} else {
		accessSystem, err = accesssystem.NewSystem(dataDir)
		if err != nil {
			return binding, fmt.Errorf("start access system: %w", err)
		}
		log.Printf("[12.5/13] access-system            ✓")
		profile, err = serviceprofile.EnsureWithPortOverride(dataDir, portOverride)
		if err != nil {
			return binding, fmt.Errorf("准备启动配置画像失败：%w", err)
		}
	}
	listenAddr := profile.ListenAddr()
	if ephemeralPort {
		listenAddr = "127.0.0.1:0"
	}
	gatewayConfig := gateway.Config{
		Addr:            listenAddr,
		Key:             profile.Key,
		BoxVersion:      boxVersion,
		Access:          accessSystem,
		Relay:           systems.relay,
		ACP:             systems.acp,
		ProviderPlugins: systems.providerPlugins,
		SessionChanges:  systems.storage,
		InstallSources: map[string]gateway.InstallSourceSystem{
			types.ReleaseArtifactKindTool:           install.toolState,
			types.ReleaseArtifactKindPlugin:         install.pluginState,
			types.ReleaseArtifactKindProviderPlugin: install.providerPluginState,
		},
	}
	gatewaySystem, err := gateway.NewSystem(gatewayConfig, systems.runtime, systems.roles, systems.storage, systems.provider, systems.tools, systems.storage, systems.storage, systems.storage, systems.placeholders, systems.systemPlugins, systems.assist, systems.releaseSource, systems.requestRecord, systems.storage, systems.storage, systems.storage)
	if err != nil {
		return binding, fmt.Errorf("start gateway system: %w", err)
	}
	accessSystem.SetHandler(gatewaySystem.LongTermHandler())
	log.Printf("[13/13] gateway-system         ✓ (key: active)")
	return gatewayBinding{access: accessSystem, gateway: gatewaySystem, port: profile.Port}, nil
}

// loadInstallSourceState 加载某类别安装来源状态：文件缺失按默认形态，损坏进入「配置不可用」。
func loadInstallSourceState(ctx context.Context, storage datastorage.System, kind string) (*installsource.State, error) {
	store, err := storage.InstallSourceStore(kind)
	if err != nil {
		return nil, fmt.Errorf("准备安装来源存储（%s）失败：%w", kind, err)
	}
	loaded, loadErr := store.LoadInstallSource(ctx)
	var state *installsource.State
	switch {
	case loadErr == nil:
		state = installsource.NewState(loaded, store)
	case errors.Is(loadErr, os.ErrNotExist):
		state = installsource.NewState(installsource.DefaultConfig(), store)
	default:
		state = installsource.NewStateUnavailable(loadErr, store)
	}
	if problem := state.Problem(); problem != "" {
		log.Printf("安装来源配置不可用（%s）：%s（本体继续启动，商店相关读取会如实报错，重新设置来源或注册货架即可修复）", kind, problem)
	}
	return state, nil
}

// installSourceLabel 返回来源选择标签；配置不可用时显示 unavailable。
func installSourceLabel(state *installsource.State) string {
	label := state.CurrentSource()
	if label == "" {
		return "unavailable"
	}
	return label
}

func programStatusLabel(programsRoot string) string {
	if programsRoot == "" {
		return "(instance root missing)"
	}
	return "✓  (" + programsRoot + ")"
}

// networkDoer 是业务端网络系统的最小请求能力。
type networkDoer interface {
	Do(ctx context.Context, request types.HTTPRequest) (types.HTTPResponse, error)
}

// boxOfficialHTTPDoer 是业务端网络系统对官方发行检查的只读适配器；
// 只允许固定官方 HTTPS 地址和隔离验证地址，不能成为通用请求通道。
type boxOfficialHTTPDoer struct {
	network networkDoer
}

func (d boxOfficialHTTPDoer) Do(request *http.Request) (*http.Response, error) {
	target := request.URL.String()
	if !d.allows(target) {
		return nil, fmt.Errorf("发行检查只能访问固定官方地址")
	}
	headers := make(map[string]string, len(request.Header))
	for name, values := range request.Header {
		if len(values) > 0 {
			headers[name] = values[0]
		}
	}
	response, err := d.network.Do(request.Context(), types.HTTPRequest{Method: request.Method, URL: target, Headers: headers})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: response.StatusCode,
		Header:     http.Header(response.Headers),
		Body:       io.NopCloser(bytes.NewReader(response.Body)),
		Request:    request,
	}, nil
}

// allows 判断地址是否属于固定官方发行地址与隔离验证地址。
func (d boxOfficialHTTPDoer) allows(target string) bool {
	return strings.HasPrefix(target, "https://api.github.com/") ||
		strings.HasPrefix(target, "https://github.com/") ||
		strings.HasPrefix(target, "https://raw.githubusercontent.com/") ||
		strings.HasPrefix(target, "https://objects.githubusercontent.com/") ||
		strings.HasPrefix(target, "https://release-assets.githubusercontent.com/") ||
		strings.HasPrefix(target, "http://127.0.0.1:")
}

var _ release.HTTPDoer = boxOfficialHTTPDoer{}

// remoteStoreDoer 是网络商店的只读适配器：只放行已注册网络来源的清单主机。
// 官方来源与网络来源各自约束自己的范围，互不扩张对方。
type remoteStoreDoer struct {
	network networkDoer
	states  []*installsource.State
}

func newRemoteStoreDoer(network networkDoer, states ...*installsource.State) remoteStoreDoer {
	return remoteStoreDoer{network: network, states: states}
}

func (d remoteStoreDoer) Do(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" {
		return nil, fmt.Errorf("网络商店只能访问 HTTPS 地址")
	}
	if !d.allowsHost(request.URL.Hostname()) {
		return nil, fmt.Errorf("网络商店只能访问已注册来源的主机")
	}
	headers := make(map[string]string, len(request.Header))
	for name, values := range request.Header {
		if len(values) > 0 {
			headers[name] = values[0]
		}
	}
	response, err := d.network.Do(request.Context(), types.HTTPRequest{Method: request.Method, URL: request.URL.String(), Headers: headers})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: response.StatusCode,
		Header:     http.Header(response.Headers),
		Body:       io.NopCloser(bytes.NewReader(response.Body)),
		Request:    request,
	}, nil
}

// allowsHost 判断主机是否属于任一已注册网络来源的清单地址。
func (d remoteStoreDoer) allowsHost(host string) bool {
	for _, state := range d.states {
		if state == nil {
			continue
		}
		for _, source := range state.Sources() {
			if source.Kind != installsource.SourceKindRemote {
				continue
			}
			parsed, err := url.Parse(source.IndexURL)
			if err != nil {
				continue
			}
			if strings.EqualFold(parsed.Hostname(), host) {
				return true
			}
		}
	}
	return false
}

// releaseFetchDoer 是发行读取与下载的统一门控：
// 官方地址走固定白名单，已注册网络来源的主机走来源门控，其余一律拒绝。
type releaseFetchDoer struct {
	official boxOfficialHTTPDoer
	remote   remoteStoreDoer
}

func (d releaseFetchDoer) Do(request *http.Request) (*http.Response, error) {
	if d.official.allows(request.URL.String()) {
		return d.official.Do(request)
	}
	return d.remote.Do(request)
}
