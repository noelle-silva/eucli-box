package providerplugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"eucli-box/pkg/release"
	"eucli-box/pkg/releasecheck"
	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

const (
	pluginCancelWait        = 10 * time.Second
	pluginOperationIDPrefix = "provider-plugin-operation"
)

func cleanPluginID(pluginID string) (string, error) {
	return cleanSafeID(pluginID, "provider plugin id")
}

func (s *system) pluginProgramRoot(pluginID string) string {
	return filepath.Join(s.sourceDir, pluginID)
}

func (s *system) pluginPackageSource(candidate *releasecheck.ReleaseCandidate) (release.ArtifactPackageSource, error) {
	if candidate != nil && candidate.Local {
		return releasecheck.LocalSource(candidate)
	}
	return candidate.PackageSource()
}

func (s *system) pluginOperationFile(pluginID string) string {
	return filepath.Join(s.pluginProgramRoot(pluginID), "operation.json")
}

func (s *system) pluginProgramStore(pluginID string) (release.ProgramStore, error) {
	return release.NewProgramStore(s.pluginProgramRoot(pluginID), types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID})
}

func (s *system) InstallPlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return s.startPluginOperation(ctx, pluginID, release.OperationActionInstall)
}

func (s *system) UpdatePlugin(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	return s.startPluginOperation(ctx, pluginID, release.OperationActionUpdate)
}

func (s *system) PluginInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	pluginID, err := cleanPluginID(pluginID)
	if err != nil {
		return types.ArtifactInstallState{}, err
	}
	if !s.managedPrograms() {
		return types.ArtifactInstallState{}, pluginInvalid("managed provider plugin programs are not configured", nil)
	}
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	activity := s.activityFor(pluginID)
	if snapshot := activity.runningSnapshot(); snapshot != nil {
		return s.runningState(identity, snapshot), nil
	}
	if err := s.recoverPendingOperation(ctx, pluginID); err != nil {
		return types.ArtifactInstallState{}, err
	}
	state, err := s.buildInstallState(ctx, pluginID)
	if err != nil && state.Artifact.ID == "" {
		return types.ArtifactInstallState{}, err
	}
	return state, nil
}

func (s *system) CancelPluginOperation(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	pluginID, err := cleanPluginID(pluginID)
	if err != nil {
		return types.ArtifactInstallState{}, err
	}
	if !s.managedPrograms() {
		return types.ArtifactInstallState{}, pluginInvalid("managed provider plugin programs are not configured", nil)
	}
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	activity := s.activityFor(pluginID)
	snapshot := activity.runningSnapshot()
	if snapshot == nil {
		return s.PluginInstallState(ctx, pluginID)
	}
	if !release.OperationPhaseAllowsCancel(snapshot.Phase) {
		return s.operationState(identity, snapshot.CurrentVersion, "", types.ArtifactStatusBlocked, snapshot.Phase, types.ArtifactErrorCancelRejected, "已进入切换阶段，无法取消")
	}
	cancel, ok := activity.cancelUpdate()
	if !ok {
		return s.PluginInstallState(ctx, pluginID)
	}
	cancel()
	waitCtx, waitCancel := context.WithTimeout(ctx, pluginCancelWait)
	defer waitCancel()
	if err := activity.waitDone(waitCtx); err != nil {
		return s.PluginInstallState(ctx, pluginID)
	}
	return s.PluginInstallState(ctx, pluginID)
}

func (s *system) ListPluginOperations(ctx context.Context) ([]types.ArtifactInstallState, error) {
	states := []types.ArtifactInstallState{}
	if !s.managedPrograms() {
		return states, nil
	}
	for _, pluginID := range s.runningPluginIDs() {
		state, err := s.PluginInstallState(ctx, pluginID)
		if err == nil && state.Artifact.ID != "" {
			states = append(states, state)
		}
	}
	entries, err := os.ReadDir(s.sourceDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return states, nil
		}
		return nil, pluginReadFailed("failed to read provider plugin program root", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pluginID := entry.Name()
		if s.activityFor(pluginID).runningSnapshot() != nil {
			continue
		}
		record, recordErr := release.ReadOperationRecord(s.pluginOperationFile(pluginID))
		if recordErr != nil {
			continue
		}
		identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
		if record.Artifact != identity || !record.IsTerminal() {
			continue
		}
		state, stateErr := s.buildInstallState(ctx, pluginID)
		if stateErr == nil && state.Artifact.ID != "" {
			states = append(states, state)
		}
	}
	return states, nil
}

func (s *system) runningPluginIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.activities))
	for pluginID, activity := range s.activities {
		if activity.runningSnapshot() != nil {
			ids = append(ids, pluginID)
		}
	}
	return ids
}

func (s *system) PluginActivity(ctx context.Context, pluginID string) (types.ArtifactActivityState, error) {
	pluginID, err := cleanPluginID(pluginID)
	if err != nil {
		return types.ArtifactActivityState{}, err
	}
	state := s.activityFor(pluginID).state()
	state.Artifact = types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	state.Reason = s.pluginActiveReason(pluginID)
	return state, nil
}

func (s *system) pluginActiveReason(pluginID string) string {
	s.mu.Lock()
	process := s.residents[pluginID]
	s.mu.Unlock()
	if process != nil {
		return "供应商插件常驻进程仍在运行"
	}
	return ""
}

func (s *system) startPluginOperation(ctx context.Context, pluginID string, action string) (types.ArtifactInstallState, error) {
	if !s.managedPrograms() {
		return types.ArtifactInstallState{}, pluginInvalid("managed provider plugin programs are not configured", nil)
	}
	pluginID, err := cleanPluginID(pluginID)
	if err != nil {
		return types.ArtifactInstallState{}, err
	}
	if err := ctx.Err(); err != nil {
		return types.ArtifactInstallState{}, pluginExecutionInvalid("operation cancelled", err)
	}
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	activity := s.activityFor(pluginID)
	if snapshot := activity.runningSnapshot(); snapshot != nil {
		return s.operationState(identity, snapshot.CurrentVersion, "", types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorUpdateInProgress, "同一供应商插件已有操作正在进行")
	}
	if err := s.recoverPendingOperation(ctx, pluginID); err != nil {
		return types.ArtifactInstallState{}, err
	}
	currentVersion, installed, stateErr := s.currentPluginVersion(ctx, pluginID)
	if stateErr != nil {
		return types.ArtifactInstallState{}, stateErr
	}
	if action == release.OperationActionUpdate && !installed {
		return s.operationState(identity, "", "", types.ArtifactStatusFailed, types.ArtifactPhaseCandidate, types.ArtifactErrorNotInstalled, "供应商插件尚未安装，无法更新")
	}

	candidate, err := s.candidates.LatestCandidate(ctx, identity)
	if err != nil {
		return s.operationState(identity, currentVersion, "", types.ArtifactStatusFailed, types.ArtifactPhaseCandidate, types.ArtifactErrorReleaseUnavailable, "读取当前来源候选失败："+err.Error())
	}
	if candidate.Artifact != identity {
		return s.operationState(identity, currentVersion, "", types.ArtifactStatusFailed, types.ArtifactPhaseCandidate, types.ArtifactErrorCandidateMismatch, "候选身份与目标供应商插件不一致")
	}
	source, err := s.pluginPackageSource(candidate)
	if err != nil {
		return s.operationState(identity, currentVersion, "", types.ArtifactStatusFailed, types.ArtifactPhaseCandidate, types.ArtifactErrorCandidateMismatch, "候选取包来源无效："+err.Error())
	}
	targetVersion := candidate.Version
	if action == release.OperationActionUpdate {
		order, compareErr := release.CompareVersions(targetVersion, currentVersion)
		if compareErr == nil && order <= 0 {
			return s.buildInstallState(ctx, pluginID)
		}
	}
	compatibility := release.AssessEucliBoxCompatibility(targetVersion, s.boxVersion, *candidate.Compatibility)
	if !compatibility.Compatible {
		return s.operationState(identity, currentVersion, targetVersion, types.ArtifactStatusBlocked, types.ArtifactPhaseCompatibility, types.ArtifactErrorCompatibility, compatibility.Reason)
	}

	operationID := utils.NewID(pluginOperationIDPrefix)
	taskCtx, cancel := context.WithCancel(context.Background())
	if blocked := activity.beginUpdate(operationID, cancel, s.updateWaitTimeout); blocked != "" {
		cancel()
		if blocked == types.ArtifactErrorUpdateInProgress {
			return s.operationState(identity, currentVersion, targetVersion, types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorUpdateInProgress, "同一供应商插件已有操作正在进行")
		}
		return s.operationState(identity, currentVersion, targetVersion, types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorProviderPluginActive, "供应商插件仍有请求进行中，无法开始更新")
	}
	activity.setRunningBase(currentVersion, installed)
	go s.runPluginOperationAsync(taskCtx, pluginID, action, operationID, currentVersion, targetVersion, source)
	snapshot := activity.runningSnapshot()
	if snapshot == nil {
		snapshot = &release.RunningOperationSnapshot{OperationID: operationID, Phase: types.ArtifactPhaseCandidate, CurrentVersion: currentVersion, Installed: installed}
	}
	return s.runningState(identity, snapshot), nil
}

func (s *system) runPluginOperationAsync(ctx context.Context, pluginID string, action string, operationID string, currentVersion string, targetVersion string, source release.ArtifactPackageSource) {
	activity := s.activityFor(pluginID)
	stableCtx := context.WithoutCancel(ctx)
	defer func() {
		activity.endUpdate()
		s.restorePluginLifecycle(stableCtx, pluginID)
		activity.finishUpdate()
	}()
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}

	s.sweepStalePluginWorkDirs(pluginID)
	workDir := filepath.Join(s.pluginProgramRoot(pluginID), "work", operationID)
	defer func() { _ = os.RemoveAll(workDir) }()
	record, err := release.NewOperationRecord(operationID, identity, action, targetVersion, workDir)
	if err != nil {
		return
	}
	record.CurrentVersion = currentVersion
	setPhase := func(phase string) {
		record.Phase = phase
		activity.updatePhase(phase)
		_ = s.writeOperation(pluginID, record)
	}

	setPhase(types.ArtifactPhaseActivity)
	if err := s.stopPluginLifecycles(ctx, pluginID); err != nil {
		if ctx.Err() != nil {
			s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseActivity)
			return
		}
		s.finishOperation(pluginID, record, types.ArtifactPhaseActivity, types.ArtifactErrorProviderPluginActive, "无法确认真实活动结束："+err.Error())
		return
	}
	if ctx.Err() != nil {
		s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseActivity)
		return
	}

	setPhase(types.ArtifactPhaseDownload)
	validated, err := release.AcquireAndValidatePackage(ctx, release.AcquirePackageOptions{
		Source:       source,
		DownloadDir:  filepath.Join(workDir, "download"),
		ExtractedDir: filepath.Join(workDir, "extracted"),
		Client:       s.httpClient,
		OnProgress: func(progress release.DownloadProgress) {
			activity.updateProgress(types.ReleaseOperationProgress{ReceivedBytes: progress.ReceivedBytes, TotalBytes: progress.TotalBytes})
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseDownload)
			return
		}
		code, phase := acquireErrorMapping(err)
		s.finishOperation(pluginID, record, phase, code, err.Error())
		return
	}
	if ctx.Err() != nil {
		s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseDownload)
		return
	}
	s.advancePluginOperation(ctx, pluginID, identity, record, setPhase, currentVersion, validated)
}

func (s *system) advancePluginOperation(ctx context.Context, pluginID string, identity types.ReleaseArtifactIdentity, record release.OperationRecord, setPhase func(string), currentVersion string, validated release.ValidatedPackage) {
	workDir := record.WorkDirectory

	setPhase(types.ArtifactPhasePrepare)
	store, err := s.pluginProgramStore(pluginID)
	if err != nil {
		s.finishOperation(pluginID, record, types.ArtifactPhasePrepare, types.ArtifactErrorPathInvalid, err.Error())
		return
	}
	prepared, err := store.PrepareVersion(ctx, validated.Directory, validated.Files)
	if err != nil {
		if ctx.Err() != nil {
			s.finishOperationCancelled(pluginID, record, types.ArtifactPhasePrepare)
			return
		}
		s.finishOperation(pluginID, record, types.ArtifactPhasePrepare, types.ArtifactErrorPrepareFailed, err.Error())
		return
	}
	if ctx.Err() != nil {
		s.finishOperationCancelled(pluginID, record, types.ArtifactPhasePrepare)
		return
	}

	setPhase(types.ArtifactPhaseProbe)
	probeDataDir := filepath.Join(workDir, "probe-data")
	if err := s.probePlugin(ctx, prepared, probeDataDir); err != nil {
		if ctx.Err() != nil {
			s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseProbe)
			return
		}
		s.finishOperation(pluginID, record, types.ArtifactPhaseProbe, types.ArtifactErrorProbeFailed, err.Error())
		return
	}

	setPhase(types.ArtifactPhaseMigration)
	_, executable, err := s.preparedPluginProgram(prepared)
	if err != nil {
		s.finishOperation(pluginID, record, types.ArtifactPhaseMigration, types.ArtifactErrorDataMigrationFailed, err.Error())
		return
	}
	dataDirectory, err := s.pluginDataDirectory(pluginID)
	if err != nil {
		s.finishOperation(pluginID, record, types.ArtifactPhaseMigration, types.ArtifactErrorDataMigrationFailed, err.Error())
		return
	}
	if err := s.migratePluginData(executable, prepared.Directory, dataDirectory); err != nil {
		if ctx.Err() != nil {
			s.finishOperationCancelled(pluginID, record, types.ArtifactPhaseMigration)
			return
		}
		s.finishOperation(pluginID, record, types.ArtifactPhaseMigration, types.ArtifactErrorDataMigrationFailed, "数据迁移未通过，不切换新版本："+err.Error())
		return
	}

	setPhase(types.ArtifactPhaseSwitch)
	stableCtx := context.WithoutCancel(ctx)
	if err := store.Activate(stableCtx, prepared, currentVersion); err != nil {
		restoreErr := s.restoreVersion(stableCtx, pluginID, store, currentVersion)
		code := types.ArtifactErrorSwitchFailed
		message := "切换失败：" + err.Error()
		if restoreErr != nil {
			code = types.ArtifactErrorRestoreFailed
			message = "切换失败且恢复上一版失败：" + err.Error() + "；" + restoreErr.Error()
		}
		s.finishOperation(pluginID, record, types.ArtifactPhaseSwitch, code, message)
		return
	}
	s.setFailure(pluginID, "")

	setPhase(types.ArtifactPhaseRefresh)
	state, refreshErr := s.buildInstallState(stableCtx, pluginID)
	if refreshErr != nil {
		restoreErr := s.restoreVersion(stableCtx, pluginID, store, currentVersion)
		if restoreErr != nil {
			s.finishOperation(pluginID, record, types.ArtifactPhaseRestore, types.ArtifactErrorRestoreFailed, "刷新失败且恢复上一版失败："+refreshErr.Error()+"；"+restoreErr.Error())
			return
		}
		s.finishOperation(pluginID, record, types.ArtifactPhaseRestore, types.ArtifactErrorSwitchFailed, "刷新失败，已恢复上一版："+refreshErr.Error())
		_ = os.Remove(s.pluginOperationFile(pluginID))
		return
	}
	if state.Status == types.ArtifactStatusUnavailable {
		_ = os.Remove(s.pluginOperationFile(pluginID))
		return
	}
	_ = os.Remove(s.pluginOperationFile(pluginID))
}

func (s *system) currentPluginVersion(ctx context.Context, pluginID string) (string, bool, error) {
	store, err := s.pluginProgramStore(pluginID)
	if err != nil {
		return "", false, err
	}
	current, err := store.Current()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, pluginReadFailed("failed to read current provider plugin version", err)
	}
	return current.Version, true, nil
}

func (s *system) restoreVersion(ctx context.Context, pluginID string, store release.ProgramStore, version string) error {
	if strings.TrimSpace(version) == "" {
		return nil
	}
	if err := store.Restore(ctx, version); err != nil {
		return pluginReadFailed("failed to restore previous provider plugin version", err)
	}
	return nil
}

func (s *system) stopPluginLifecycles(ctx context.Context, pluginID string) error {
	stopCtx, cancel := context.WithTimeout(ctx, s.updateWaitTimeout)
	defer cancel()
	return s.stopResidentSession(stopCtx, pluginID)
}

func (s *system) restorePluginLifecycle(ctx context.Context, pluginID string) {
	record, err := s.findRecord(ctx, pluginID)
	if err != nil || record.status != types.ProviderPluginStatusActive || !record.enabled {
		return
	}
	if !record.manifest.Hosting.Resident || record.manifest.Hosting.Start != types.ProviderPluginStartBoot {
		return
	}
	if _, err := s.ensureResidentSession(ctx, record); err != nil {
		s.setFailure(pluginID, err.Error())
	}
}

func (s *system) preparedPluginProgram(prepared release.PreparedProgram) (types.ProviderPluginManifest, string, error) {
	manifestPath := filepath.Join(prepared.Directory, "manifest.json")
	payload, err := os.ReadFile(manifestPath)
	if err != nil {
		return types.ProviderPluginManifest{}, "", pluginExecutionInvalid("failed to read prepared provider plugin manifest", err)
	}
	var manifest types.ProviderPluginManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return types.ProviderPluginManifest{}, "", pluginExecutionInvalid("prepared provider plugin manifest is invalid", err)
	}
	manifest = normalizeManifest(manifest)
	if err := validateManifestCore(manifest); err != nil {
		return types.ProviderPluginManifest{}, "", pluginExecutionInvalid("prepared provider plugin manifest is invalid: "+err.Error(), err)
	}
	executable, err := selectExecutable(prepared.Directory, manifest.Binaries)
	if err != nil {
		return types.ProviderPluginManifest{}, "", pluginExecutionInvalid("failed to select prepared provider plugin executable", err)
	}
	return manifest, executable, nil
}

func (s *system) probePlugin(ctx context.Context, prepared release.PreparedProgram, probeDataDir string) error {
	manifest, executable, err := s.preparedPluginProgram(prepared)
	if err != nil {
		return err
	}
	record := pluginRecord{
		manifest:      manifest,
		directory:     prepared.Directory,
		dataDirectory: probeDataDir,
		executable:    executable,
	}
	probeCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	instance, err := s.startRecordSession(record)
	if err != nil {
		return pluginExecutionInvalid("provider plugin probe handshake failed: "+err.Error(), err)
	}
	defer instance.kill()
	if err := instance.stop(probeCtx); err != nil {
		return pluginExecutionInvalid("provider plugin probe process did not stop: "+err.Error(), err)
	}
	return nil
}

func (s *system) writeOperation(pluginID string, record release.OperationRecord) error {
	return release.WriteOperationRecord(s.pluginOperationFile(pluginID), record)
}

func (s *system) finishOperation(pluginID string, record release.OperationRecord, phase string, code string, message string) {
	record.Phase = phase
	record.Result = release.OperationResultFailed
	record.ErrorCode = code
	record.ErrorMessage = message
	record.UpdatedAt = time.Now().UTC()
	_ = s.writeOperation(pluginID, record)
}

func (s *system) finishOperationCancelled(pluginID string, record release.OperationRecord, phase string) {
	record.Phase = phase
	record.Result = release.OperationResultCancelled
	record.UpdatedAt = time.Now().UTC()
	_ = s.writeOperation(pluginID, record)
}

func (s *system) sweepStalePluginWorkDirs(pluginID string) {
	workRoot := filepath.Join(s.pluginProgramRoot(pluginID), "work")
	entries, err := os.ReadDir(workRoot)
	if err != nil {
		return
	}
	prefix := pluginOperationIDPrefix + "-"
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			_ = os.RemoveAll(filepath.Join(workRoot, entry.Name()))
		}
	}
}

func (s *system) recoverPendingOperation(ctx context.Context, pluginID string) error {
	if s.activityFor(pluginID).runningSnapshot() != nil {
		return nil
	}
	operationFile := s.pluginOperationFile(pluginID)
	record, err := release.ReadOperationRecord(operationFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return pluginReadFailed("failed to read pending operation", err)
	}
	if record.Result != release.OperationResultRunning {
		return nil
	}
	store, err := s.pluginProgramStore(pluginID)
	if err != nil {
		return err
	}
	if release.OperationPhaseIsPreSwitch(record.Phase) {
		_ = os.RemoveAll(record.WorkDirectory)
		_ = os.Remove(operationFile)
		return nil
	}
	if release.OperationPhaseIsPostSwitch(record.Phase) {
		current, currentErr := store.Current()
		if currentErr != nil {
			record.Result = release.OperationResultFailed
			record.Phase = types.ArtifactPhaseRestore
			record.ErrorCode = types.ArtifactErrorStateUnknown
			record.ErrorMessage = "无法确认当前供应商插件版本，不启用任何版本"
			record.UpdatedAt = time.Now().UTC()
			_ = s.writeOperation(pluginID, record)
			return pluginReadFailed("无法确认当前供应商插件版本："+currentErr.Error(), currentErr)
		}
		if strings.TrimSpace(record.CurrentVersion) != "" && record.CurrentVersion != current.Version {
			if restoreErr := store.Restore(ctx, record.CurrentVersion); restoreErr != nil {
				record.Result = release.OperationResultFailed
				record.Phase = types.ArtifactPhaseRestore
				record.ErrorCode = types.ArtifactErrorRestoreFailed
				record.ErrorMessage = "恢复上一版失败：" + restoreErr.Error()
				record.UpdatedAt = time.Now().UTC()
				_ = s.writeOperation(pluginID, record)
				return pluginReadFailed("恢复上一版失败", restoreErr)
			}
		}
		_ = os.RemoveAll(record.WorkDirectory)
		_ = os.Remove(operationFile)
		return nil
	}
	return nil
}

func (s *system) buildInstallState(ctx context.Context, pluginID string) (types.ArtifactInstallState, error) {
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	currentVersion, installed, err := s.currentPluginVersion(ctx, pluginID)
	if err != nil {
		record, recordErr := release.ReadOperationRecord(s.pluginOperationFile(pluginID))
		if recordErr == nil && record.IsTerminal() && record.Artifact == identity {
			return s.recordState(identity, record)
		}
		return s.operationState(identity, "", "", types.ArtifactStatusFailed, types.ArtifactPhaseRestore, types.ArtifactErrorStateUnknown, "无法确认当前供应商插件版本，不启用任何版本")
	}
	record, recordErr := release.ReadOperationRecord(s.pluginOperationFile(pluginID))
	terminalRecord := recordErr == nil && record.IsTerminal() && record.Artifact == identity
	if terminalRecord && !installed {
		return s.recordState(identity, record)
	}
	if !installed {
		return s.operationState(identity, "", "", types.ArtifactStatusNotInstalled, "", "", "")
	}
	view, err := s.LoadPlugin(ctx, pluginID)
	if err != nil {
		state, _ := s.operationState(identity, currentVersion, "", types.ArtifactStatusUnavailable, "", types.ArtifactErrorStateUnknown, "供应商插件程序资料不能进入正常业务："+err.Error())
		if terminalRecord {
			state.Error = types.ReleaseOperationError{Code: record.ErrorCode, Phase: record.Phase, Message: record.ErrorMessage}
		}
		return state, pluginReadFailed("failed to load installed provider plugin", err)
	}
	state, _ := s.operationState(identity, currentVersion, "", types.ArtifactStatusActive, "", "", "")
	if view.Status != types.ProviderPluginStatusActive {
		state, _ = s.operationState(identity, currentVersion, "", types.ArtifactStatusUnavailable, "", types.ArtifactErrorCompatibility, view.StatusMessage)
	}
	if terminalRecord {
		state.Error = types.ReleaseOperationError{Code: record.ErrorCode, Phase: record.Phase, Message: record.ErrorMessage}
	}
	return state, nil
}

func (s *system) recordState(identity types.ReleaseArtifactIdentity, record release.OperationRecord) (types.ArtifactInstallState, error) {
	status := types.ArtifactStatusFailed
	switch {
	case record.Result == release.OperationResultCancelled:
		status = types.ArtifactStatusCancelled
	case record.ErrorCode == types.ArtifactErrorProviderPluginActive || record.ErrorCode == types.ArtifactErrorUpdateInProgress:
		status = types.ArtifactStatusBlocked
	}
	return s.operationState(identity, record.CurrentVersion, record.TargetVersion, status, record.Phase, record.ErrorCode, record.ErrorMessage)
}

func (s *system) runningState(identity types.ReleaseArtifactIdentity, snapshot *release.RunningOperationSnapshot) types.ArtifactInstallState {
	return types.ArtifactInstallState{
		OperationID:    snapshot.OperationID,
		Artifact:       identity,
		Installed:      snapshot.Installed,
		CurrentVersion: snapshot.CurrentVersion,
		Status:         statusForPhase(snapshot.Phase),
		Phase:          snapshot.Phase,
		Progress:       snapshot.Progress,
	}
}

func statusForPhase(phase string) string {
	switch phase {
	case types.ArtifactPhaseCandidate, types.ArtifactPhaseCompatibility:
		return types.ArtifactStatusCheckingRelease
	case types.ArtifactPhaseActivity:
		return types.ArtifactStatusCheckingActivity
	case types.ArtifactPhaseDownload:
		return types.ArtifactStatusDownloading
	case types.ArtifactPhaseManifest, types.ArtifactPhaseArchive, types.ArtifactPhasePackage:
		return types.ArtifactStatusVerifying
	case types.ArtifactPhasePrepare:
		return types.ArtifactStatusPreparing
	case types.ArtifactPhaseProbe:
		return types.ArtifactStatusStarting
	case types.ArtifactPhaseSwitch, types.ArtifactPhaseRefresh:
		return types.ArtifactStatusSwitching
	case types.ArtifactPhaseRestore:
		return types.ArtifactStatusRestoring
	default:
		return types.ArtifactStatusCheckingRelease
	}
}

func (s *system) operationState(identity types.ReleaseArtifactIdentity, currentVersion string, targetVersion string, status string, phase string, code string, message string) (types.ArtifactInstallState, error) {
	state := types.ArtifactInstallState{
		Artifact:       identity,
		Installed:      status == types.ArtifactStatusActive || status == types.ArtifactStatusUnavailable,
		CurrentVersion: currentVersion,
		TargetVersion:  targetVersion,
		Status:         status,
		Phase:          phase,
	}
	if code != "" {
		state.Error = types.ReleaseOperationError{Code: code, Phase: phase, Message: message}
	} else {
		state.Error.Message = message
	}
	return state, nil
}

func acquireErrorMapping(err error) (string, string) {
	message := err.Error()
	switch {
	case strings.Contains(message, "发行清单无效"), strings.Contains(message, "发行清单与冻结候选不一致"), strings.Contains(message, "清单大小与冻结候选不一致"):
		return types.ArtifactErrorManifestInvalid, types.ArtifactPhaseManifest
	case strings.Contains(message, "解开压缩包失败"):
		return types.ArtifactErrorPackageInvalid, types.ArtifactPhaseArchive
	case strings.Contains(message, "包内核对失败"):
		return types.ArtifactErrorPackageInvalid, types.ArtifactPhasePackage
	case strings.Contains(message, "下载压缩包失败"), strings.Contains(message, "下载发行清单失败"):
		return types.ArtifactErrorDownloadFailed, types.ArtifactPhaseDownload
	default:
		return types.ArtifactErrorDownloadFailed, types.ArtifactPhaseDownload
	}
}
