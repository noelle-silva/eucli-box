package migrationverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"devtools/common/localinst"
	"devtools/common/toolkit"
	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/presets"
	_ "devtools/eucli-testdata/topics/legacymigration"
	"devtools/eucli-testdata/topics/unrelatedblobs"
	"eucli-box/pkg/types"
)

const (
	// heavyMigrationLatencyRedline 是含 2,100+ 无关文件与多 MB 大文件的范围迁移端到端启动耗时红线。
	heavyMigrationLatencyRedline = 10 * time.Second
	// heavyBackupMaxBytes 是 1.3.0 -> 1.4.0 范围备份允许的最大总字节数（仅含 .meta/version.json 与 providers/）。
	heavyBackupMaxBytes int64 = 64 * 1024
	// heavyUnrelatedMinFiles 是重负载无关文件的下限红线。
	heavyUnrelatedMinFiles = 2000
	heavyTestdataSeed      = int64(20261224)
)

type inspectedBackupManifest struct {
	SchemaVersion int `json:"schemaVersion"`
	Files         []struct {
		Path      string `json:"path"`
		SizeBytes int64  `json:"sizeBytes"`
		SHA256    string `json:"sha256"`
	} `json:"files"`
	TotalBytes int64 `json:"totalBytes"`
}

// scenarioHeavyScopedBackupExclusion 使用 eucli-testdata 的 migration-heavy-v130 预设
// 跑真实官方 1.3.0 → 1.4.0 迁移链的 Prepare 阶段，硬校验备份清单与备份目录完全排除
// uploads/、workspaces/、cache/ 等全部无关目录，且备份字节远小于多 MB 大文件。
func scenarioHeavyScopedBackupExclusion(ctx context.Context, root string, workDir string, harnessPath string, targetVersion string) error {
	dataDir := caseDataDir(workDir, "case-heavy-backup-scope")
	if err := seedHeavyV130(ctx, root, dataDir, ""); err != nil {
		return err
	}
	result, err := runHarnessTarget(ctx, workDir, harnessPath, dataDir, targetVersion, "-chain", "official", "-stop-after-prepare")
	if err != nil {
		return err
	}
	if result.exitCode != 0 {
		return fmt.Errorf("官方迁移链 Prepare 退出码 = %d：%s", result.exitCode, result.stderr)
	}

	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	runDir, err := locateSingleBackupRunDir(workspaceDir)
	if err != nil {
		return err
	}
	manifest, err := readBackupManifestFile(filepath.Join(runDir, "manifest.json"))
	if err != nil {
		return err
	}
	if err := assertBackupManifestScopedToProviders(manifest); err != nil {
		return err
	}
	return assertBackupDiskExcludesUnrelated(filepath.Join(runDir, "data"))
}

var errProbePending = errors.New("probe pending")

// scenarioHeavyUnrelatedLatencyRedline 用 eucli-testdata 铺设含 2,100+ 无关文件与多 MB 大文件的
// 真实 v1.3.0 数据目录，启动真实 eucli-box 实例，验证：
//   - 迁移与就绪在严格耗时红线内完成（< 10s）；
//   - 遗留供应商已自动补齐 connectionMode: "api"；
//   - 所有无关目录（uploads/、workspaces/unrelated-blobs/、cache/）100% 字节级原样未动。
func scenarioHeavyUnrelatedLatencyRedline(ctx context.Context, root string, boxExe string, targetVersion string) error {
	return runWithIsolatedSession(root, "heavy-scoped", func(session *localinst.Session) error {
		dataDir := session.Dirs.Data
		if err := seedHeavyV130(ctx, root, dataDir, ""); err != nil {
			return err
		}

		unrelatedDirs := unrelatedblobs.DefaultDirectories()
		beforeSnapshots, totalFiles, err := snapshotUnrelatedDirectories(dataDir, unrelatedDirs)
		if err != nil {
			return err
		}
		if totalFiles < heavyUnrelatedMinFiles {
			return fmt.Errorf("重负载无关文件数 = %d，期望 >= %d", totalFiles, heavyUnrelatedMinFiles)
		}

		if err := runHeavyMigrationLiveCheck(ctx, session, boxExe); err != nil {
			return err
		}
		if err := verifyHeavyMigrationMetadata(dataDir, targetVersion); err != nil {
			return err
		}
		return verifyUnrelatedSnapshotsUnchanged(dataDir, unrelatedDirs, beforeSnapshots, totalFiles)
	})
}

func runHeavyMigrationLiveCheck(ctx context.Context, session *localinst.Session, boxExe string) error {
	startedAt := time.Now()
	if err := upSession(ctx, session, boxExe); err != nil {
		return err
	}
	providers, err := waitForProvidersReady(ctx, session.Ports["api"], migrationKey, heavyMigrationLatencyRedline)
	if err != nil {
		_ = downSession(context.Background(), session)
		return err
	}
	elapsed := time.Since(startedAt)
	if elapsed > heavyMigrationLatencyRedline {
		_ = downSession(context.Background(), session)
		return fmt.Errorf("重负载范围迁移耗时 %s 超出红线 %s", elapsed.Round(time.Millisecond), heavyMigrationLatencyRedline)
	}
	if err := assertLegacyProvidersMigrated(providers, []string{"td-legacy-openai", "td-legacy-anthropic"}); err != nil {
		_ = downSession(context.Background(), session)
		return err
	}
	return downSession(ctx, session)
}

func verifyHeavyMigrationMetadata(dataDir string, targetVersion string) error {
	version, err := readDataVersion(dataDir)
	if err != nil {
		return err
	}
	if version != targetVersion {
		return fmt.Errorf("迁移后数据版本 = %s，期望 %s", version, targetVersion)
	}
	status, err := readMigrationStatus(dataDir)
	if err != nil {
		return err
	}
	if status.Outcome != "migrated" || !status.Completed || status.FromVersion != "1.3.0" || status.TargetVersion != targetVersion {
		return fmt.Errorf("重负载迁移状态记录 = %#v", status)
	}
	workspaceDir := filepath.Join(filepath.Dir(dataDir), "data.migration")
	if _, err := os.Stat(filepath.Join(workspaceDir, backupDirectoryName)); !os.IsNotExist(err) {
		return errors.New("迁移完成后 backup 目录未清理")
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, processFileName)); !os.IsNotExist(err) {
		return errors.New("迁移完成后 process.json 未清理")
	}
	return nil
}

func verifyUnrelatedSnapshotsUnchanged(dataDir string, unrelatedDirs []string, beforeSnapshots map[string]string, totalFiles int) error {
	afterSnapshots, afterFiles, err := snapshotUnrelatedDirectories(dataDir, unrelatedDirs)
	if err != nil {
		return err
	}
	if afterFiles != totalFiles {
		return fmt.Errorf("迁移后无关文件数量变化：%d -> %d", totalFiles, afterFiles)
	}
	for _, dir := range unrelatedDirs {
		if err := toolkit.CompareSnapshots("无关目录 "+dir, beforeSnapshots[dir], afterSnapshots[dir]); err != nil {
			return err
		}
	}
	return nil
}

func seedHeavyV130(ctx context.Context, repoRoot string, outDir string, customJSON string) error {
	_, err := engine.Generate(ctx, engine.GenerateRequest{
		OutDir:     outDir,
		RepoRoot:   repoRoot,
		Seed:       heavyTestdataSeed,
		Preset:     presets.MigrationHeavyV130,
		Mode:       engine.WriteModeFresh,
		Scale:      1,
		CustomJSON: customJSON,
	})
	if err != nil {
		return fmt.Errorf("通过 eucli-testdata 铺设 migration-heavy-v130 失败：%w", err)
	}
	return nil
}

func runHarnessTarget(ctx context.Context, workDir string, harnessPath string, dataDir string, target string, extraArgs ...string) (harnessResult, error) {
	args := append([]string{"-data-dir", dataDir, "-target", target}, extraArgs...)
	return runHarnessRaw(ctx, workDir, harnessPath, args...)
}

func locateSingleBackupRunDir(workspaceDir string) (string, error) {
	backupRoot := filepath.Join(workspaceDir, backupDirectoryName)
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		return "", fmt.Errorf("读取备份目录 %s 失败：%w", backupRoot, err)
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "run-") {
			dirs = append(dirs, filepath.Join(backupRoot, entry.Name()))
		}
	}
	if len(dirs) != 1 {
		return "", fmt.Errorf("期望恰好 1 个备份运行目录，实际找到 %d 个：%v", len(dirs), dirs)
	}
	return dirs[0], nil
}

func readBackupManifestFile(path string) (inspectedBackupManifest, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return inspectedBackupManifest{}, fmt.Errorf("读取备份清单失败：%w", err)
	}
	var manifest inspectedBackupManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return inspectedBackupManifest{}, fmt.Errorf("解析备份清单失败：%w", err)
	}
	return manifest, nil
}

func assertBackupManifestScopedToProviders(manifest inspectedBackupManifest) error {
	if len(manifest.Files) == 0 {
		return errors.New("备份清单为空")
	}
	if manifest.TotalBytes > heavyBackupMaxBytes {
		return fmt.Errorf("备份总大小 = %d 字节，超出范围上限 %d 字节（疑似混入无关大文件）", manifest.TotalBytes, heavyBackupMaxBytes)
	}
	sawVersion := false
	sawProvider := false
	for _, file := range manifest.Files {
		switch {
		case file.Path == ".meta/version.json":
			sawVersion = true
		case strings.HasPrefix(file.Path, "providers/"):
			sawProvider = true
		default:
			return fmt.Errorf("备份清单包含范围外文件 %q（应仅覆盖 .meta/version.json 与 providers/）", file.Path)
		}
	}
	if !sawVersion || !sawProvider {
		return fmt.Errorf("备份清单缺少版本或供应商条目：sawVersion=%v sawProvider=%v files=%#v", sawVersion, sawProvider, manifest.Files)
	}
	return nil
}

func assertBackupDiskExcludesUnrelated(backupDataDir string) error {
	for _, forbidden := range []string{"uploads", "workspaces", "cache", "roles", "sessions"} {
		candidate := filepath.Join(backupDataDir, forbidden)
		if _, err := os.Stat(candidate); !os.IsNotExist(err) {
			return fmt.Errorf("备份目录意外复制了范围外目录 %s", forbidden)
		}
	}
	return nil
}

func snapshotUnrelatedDirectories(dataDir string, dirs []string) (map[string]string, int, error) {
	snapshots := make(map[string]string, len(dirs))
	totalFiles := 0
	for _, rel := range dirs {
		full := filepath.Join(dataDir, filepath.FromSlash(rel))
		snap, err := toolkit.DirectorySnapshot(full)
		if err != nil {
			return nil, 0, fmt.Errorf("建立无关目录 %s 快照失败：%w", rel, err)
		}
		count, err := countRegularFiles(full)
		if err != nil {
			return nil, 0, fmt.Errorf("统计无关目录 %s 文件数失败：%w", rel, err)
		}
		snapshots[rel] = snap
		totalFiles += count
	}
	return snapshots, totalFiles, nil
}

func countRegularFiles(root string) (int, error) {
	count := 0
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			count++
		}
		return nil
	})
	return count, err
}

func waitForProvidersReady(ctx context.Context, port int, key string, timeout time.Duration) ([]types.ProviderSummary, error) {
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/api/providers"
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		providers, err := fetchProvidersOnce(ctx, client, endpoint, key)
		if err == nil {
			return providers, nil
		}
		if !errors.Is(err, errProbePending) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待迁移后 /api/providers 就绪超时（%s）", timeout)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func fetchProvidersOnce(ctx context.Context, client *http.Client, endpoint string, key string) ([]types.ProviderSummary, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProbePending, err)
	}
	payload, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		return nil, errProbePending
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /api/providers 返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	var env struct {
		Data []types.ProviderSummary `json:"data"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, fmt.Errorf("解析 /api/providers 响应失败：%w", err)
	}
	return env.Data, nil
}

func assertLegacyProvidersMigrated(providers []types.ProviderSummary, expectedIDs []string) error {
	byID := make(map[string]types.ProviderSummary, len(providers))
	for _, p := range providers {
		byID[p.ID] = p
	}
	for _, id := range expectedIDs {
		p, ok := byID[id]
		if !ok {
			return fmt.Errorf("迁移后缺少遗留供应商 %s", id)
		}
		if p.ConnectionMode != types.ProviderConnectionModeAPI {
			return fmt.Errorf("遗留供应商 %s 的 connectionMode = %q，期望 api", id, p.ConnectionMode)
		}
	}
	return nil
}
