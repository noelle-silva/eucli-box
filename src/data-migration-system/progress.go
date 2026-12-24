package datamigration

import (
	"context"
	"fmt"
	"path/filepath"

	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

// ProgressObserver 接收迁移与恢复过程中的实时阶段快照，用于向客户端透传进度。
type ProgressObserver func(types.BoxStartupStatus)

// PreflightPlan 是正式准备迁移前的轻量预检结论（只读版本事实与未完成记录，不扫数据目录）。
type PreflightPlan struct {
	NeedsWork   bool
	Recovering  bool
	FromVersion string
	ToVersion   string
	StepTotal   int
}

// Inspect 在不建立备份、不写状态文件的前提下快速判定本次启动是否需要迁移或崩溃恢复；
// 若数据版本高于程序目标版本或缺少迁移步骤，立即快速失败。
func Inspect(ctx context.Context, dataDir string, targetVersion string) (PreflightPlan, error) {
	if err := ctx.Err(); err != nil {
		return PreflightPlan{}, err
	}
	if err := release.ValidateVersion(targetVersion); err != nil {
		return PreflightPlan{}, migrationInvalid("target data version is invalid", err)
	}
	absolute, err := filepath.Abs(dataDir)
	if err != nil {
		return PreflightPlan{}, migrationPrepareFailed("failed to resolve data directory", err)
	}
	w, err := newWorkspace(absolute)
	if err != nil {
		return PreflightPlan{}, err
	}
	process, exists, err := readProcessRecord(w)
	if err != nil {
		return PreflightPlan{}, migrationRecoveryFailed("unfinished migration record is unreadable", err)
	}
	if exists {
		return PreflightPlan{
			NeedsWork:   true,
			Recovering:  true,
			FromVersion: process.FromVersion,
			ToVersion:   targetVersion,
			StepTotal:   len(process.StepIDs),
		}, nil
	}
	version, versionExists, err := datastorage.ReadStorageVersion(ctx, absolute)
	if err != nil {
		return PreflightPlan{}, migrationPrepareFailed("current data version cannot be read", err)
	}
	if !versionExists {
		return PreflightPlan{NeedsWork: false, FromVersion: targetVersion, ToVersion: targetVersion}, nil
	}
	comparison, err := release.CompareVersions(version.Version, targetVersion)
	if err != nil {
		return PreflightPlan{}, migrationPrepareFailed("current data version cannot be compared", err)
	}
	if comparison > 0 {
		return PreflightPlan{}, migrationVersionTooHigh(fmt.Sprintf("data version %s is higher than program target %s", version.Version, targetVersion), nil)
	}
	if comparison == 0 {
		return PreflightPlan{NeedsWork: false, FromVersion: version.Version, ToVersion: targetVersion}, nil
	}
	chain, err := buildChain(version.Version, targetVersion)
	if err != nil {
		return PreflightPlan{}, err
	}
	return PreflightPlan{
		NeedsWork:   true,
		FromVersion: version.Version,
		ToVersion:   targetVersion,
		StepTotal:   len(chain),
	}, nil
}

func emitProgress(observer ProgressObserver, status types.BoxStartupStatus) {
	if observer == nil {
		return
	}
	if status.Percent < 0 {
		status.Percent = 0
	}
	if status.Percent > 100 {
		status.Percent = 100
	}
	observer(status)
}
