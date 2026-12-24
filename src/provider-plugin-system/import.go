package providerplugin

import (
	"context"
	"os"
	"path/filepath"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

func (s *system) ImportPluginPackage(ctx context.Context, archivePath string) (types.ArtifactInstallState, error) {
	if !s.managedPrograms() {
		return types.ArtifactInstallState{}, pluginInvalid("managed provider plugin programs are not configured", nil)
	}
	if err := ctx.Err(); err != nil {
		return types.ArtifactInstallState{}, pluginExecutionInvalid("import cancelled", err)
	}
	importDir, err := os.MkdirTemp("", "eucli-provider-plugin-import-*")
	if err != nil {
		return types.ArtifactInstallState{}, pluginWriteFailed("failed to create import workspace", err)
	}
	if err := release.ExtractArchive(release.ExtractArchiveOptions{ArchivePath: archivePath, TargetDir: importDir}); err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, pluginInvalid("导入包解压失败："+err.Error(), err)
	}
	validated, err := release.ValidatePackageDirectory(release.ValidatePackageDirectoryOptions{Directory: importDir, Kind: types.ReleaseArtifactKindProviderPlugin})
	if err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, pluginInvalid("导入包核验失败："+err.Error(), err)
	}
	pluginID, err := cleanPluginID(validated.Artifact.ID)
	if err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, err
	}
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}
	manifest, err := release.ReadProviderPluginPackageDefinition(importDir)
	if err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, pluginInvalid("导入包核验失败："+err.Error(), err)
	}
	compatibility := release.AssessEucliBoxCompatibility(validated.Version, s.boxVersion, manifest.EucliBoxCompatibility)
	if !compatibility.Compatible {
		_ = os.RemoveAll(importDir)
		return s.operationState(identity, "", validated.Version, types.ArtifactStatusBlocked, types.ArtifactPhaseCompatibility, types.ArtifactErrorCompatibility, compatibility.Reason)
	}
	activity := s.activityFor(pluginID)
	if snapshot := activity.runningSnapshot(); snapshot != nil {
		_ = os.RemoveAll(importDir)
		return s.operationState(identity, snapshot.CurrentVersion, validated.Version, types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorUpdateInProgress, "同一供应商插件已有操作正在进行")
	}
	if err := s.recoverPendingOperation(ctx, pluginID); err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, err
	}
	currentVersion, installed, err := s.currentPluginVersion(ctx, pluginID)
	if err != nil {
		_ = os.RemoveAll(importDir)
		return types.ArtifactInstallState{}, err
	}
	operationID := utils.NewID(pluginOperationIDPrefix)
	taskCtx, cancel := context.WithCancel(context.Background())
	if blocked := activity.beginUpdate(operationID, cancel, s.updateWaitTimeout); blocked != "" {
		cancel()
		_ = os.RemoveAll(importDir)
		if blocked == types.ArtifactErrorUpdateInProgress {
			return s.operationState(identity, currentVersion, validated.Version, types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorUpdateInProgress, "同一供应商插件已有操作正在进行")
		}
		return s.operationState(identity, currentVersion, validated.Version, types.ArtifactStatusBlocked, types.ArtifactPhaseActivity, types.ArtifactErrorProviderPluginActive, "供应商插件仍有请求进行中，无法开始安装")
	}
	activity.setRunningBase(currentVersion, installed)
	go s.runPluginImportAsync(taskCtx, pluginID, operationID, currentVersion, validated, importDir)
	snapshot := activity.runningSnapshot()
	if snapshot == nil {
		snapshot = &release.RunningOperationSnapshot{OperationID: operationID, Phase: types.ArtifactPhaseActivity, CurrentVersion: currentVersion, Installed: installed}
	}
	return s.runningState(identity, snapshot), nil
}

func (s *system) runPluginImportAsync(ctx context.Context, pluginID string, operationID string, currentVersion string, validated release.ValidatedPackage, importDir string) {
	activity := s.activityFor(pluginID)
	stableCtx := context.WithoutCancel(ctx)
	defer func() {
		activity.endUpdate()
		s.restorePluginLifecycle(stableCtx, pluginID)
		activity.finishUpdate()
	}()
	defer func() { _ = os.RemoveAll(importDir) }()
	identity := types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID}

	s.sweepStalePluginWorkDirs(pluginID)
	workDir := filepath.Join(s.pluginProgramRoot(pluginID), "work", operationID)
	defer func() { _ = os.RemoveAll(workDir) }()
	record, err := release.NewOperationRecord(operationID, identity, release.OperationActionInstall, validated.Version, workDir)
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
	s.advancePluginOperation(ctx, pluginID, identity, record, setPhase, currentVersion, validated)
}
