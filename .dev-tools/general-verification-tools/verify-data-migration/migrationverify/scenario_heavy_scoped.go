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
	"sort"
	"strconv"
	"strings"
	"time"

	"devtools/common/localinst"
	"devtools/common/toolkit"
	"devtools/eucli-testdata/engine"
	"devtools/eucli-testdata/presets"
	_ "devtools/eucli-testdata/topics/legacymigration"
	"devtools/eucli-testdata/topics/unrelatedblobs"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
	datamigration "eucli-box/src/data-migration-system"
	boxmigrations "eucli-box/src/data-migration-system/migrations"
)

const (
	// heavyV130SourceVersion 是 migration-heavy-v130 预设落盘的起始数据版本。
	heavyV130SourceVersion = "1.3.0"
	// heavyMigrationLatencyRedline 是含 2,100+ 无关文件与多 MB 大文件的范围迁移端到端启动耗时红线。
	heavyMigrationLatencyRedline = 10 * time.Second
	// heavyUnrelatedMinFiles 是重负载无关文件的下限红线。
	heavyUnrelatedMinFiles = 2000
	// heavyUnrelatedMinBytes 是重负载无关目录字节总量的下限红线（确保多 MB 大文件确实落盘）。
	heavyUnrelatedMinBytes int64 = 4 << 20
	// heavyBackupMaxUnrelatedDivisor 约束范围备份总字节必须远小于无关大文件总量（< 1/20，即 < 5%）。
	heavyBackupMaxUnrelatedDivisor int64 = 20
	heavyTestdataSeed                    = int64(20261224)
)

// heavyExcludedUnrelatedDirs 是无论未来迁移链涵盖哪些核心作用域，都绝不允许进入范围备份的非核心目录。
var heavyExcludedUnrelatedDirs = []string{"uploads", "workspaces", "cache"}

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
// 跑真实官方迁移链（1.3.0 → targetVersion）的 Prepare 阶段，硬校验：
//   - uploads/、workspaces/、cache/ 等全部无关非核心目录在备份清单与备份磁盘上 100% 排除；
//   - 备份清单与磁盘上的每一个条目均来自 .meta/version.json 或本次实际执行步骤声明的迁移作用域；
//   - 备份总字节数远小于多 MB 无关大文件总量。
func scenarioHeavyScopedBackupExclusion(ctx context.Context, root string, workDir string, harnessPath string, targetVersion string) error {
	dataDir := caseDataDir(workDir, "case-heavy-backup-scope")
	if err := seedHeavyV130(ctx, root, dataDir, ""); err != nil {
		return err
	}
	unrelatedBytes, err := sumDirectoryBytes(dataDir, unrelatedblobs.DefaultDirectories())
	if err != nil {
		return err
	}
	if unrelatedBytes < heavyUnrelatedMinBytes {
		return fmt.Errorf("重负载无关文件总大小 = %d 字节，期望 >= %d 字节", unrelatedBytes, heavyUnrelatedMinBytes)
	}
	allowedScopes, err := expectedBackupScopesForChain(boxmigrations.Steps(), heavyV130SourceVersion, targetVersion)
	if err != nil {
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
	maxBackupBytes := unrelatedBytes / heavyBackupMaxUnrelatedDivisor
	if err := assertBackupManifestMatchesScopes(manifest, allowedScopes, heavyExcludedUnrelatedDirs, maxBackupBytes); err != nil {
		return err
	}
	return assertBackupDiskMatchesScopes(filepath.Join(runDir, "data"), allowedScopes, heavyExcludedUnrelatedDirs)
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

// expectedBackupScopesForChain 按实际登记的迁移步骤动态计算 fromVersion -> targetVersion 链的预期备份作用域集合
// （固定包含 .meta/version.json 以及本次链路中每一步实际声明的 Scope，绝不硬编码单一目录）。
func expectedBackupScopesForChain(steps []datamigration.Step, fromVersion string, targetVersion string) ([]string, error) {
	byFrom := make(map[string]datamigration.Step, len(steps))
	for _, step := range steps {
		byFrom[step.FromVersion] = step
	}
	scopes := []string{datapaths.RelVersionFile}
	current := fromVersion
	visited := map[string]bool{}
	for current != targetVersion {
		if visited[current] {
			return nil, fmt.Errorf("迁移链存在循环版本 %s", current)
		}
		visited[current] = true
		cmp, err := release.CompareVersions(current, targetVersion)
		if err != nil {
			return nil, fmt.Errorf("比较迁移链版本 %s 与 %s 失败：%w", current, targetVersion, err)
		}
		if cmp > 0 {
			return nil, fmt.Errorf("迁移链从 %s 越过目标版本 %s", fromVersion, targetVersion)
		}
		step, ok := byFrom[current]
		if !ok {
			return nil, fmt.Errorf("官方迁移链缺少从 %s 出发的步骤（目标 %s）", current, targetVersion)
		}
		scopes = append(scopes, step.Scope...)
		current = step.ToVersion
	}
	return normalizeScopeList(scopes), nil
}

func normalizeScopeList(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(entry)), "/")
		if norm == "" || norm == "." {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func pathMatchesAnyPrefix(slashPath string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if slashPath == prefix || strings.HasPrefix(slashPath, prefix+"/") {
			return true
		}
	}
	return false
}

func assertBackupManifestMatchesScopes(manifest inspectedBackupManifest, allowedScopes []string, excludedDirs []string, maxBytes int64) error {
	if len(manifest.Files) == 0 {
		return errors.New("备份清单为空")
	}
	if maxBytes <= 0 || manifest.TotalBytes > maxBytes {
		return fmt.Errorf("备份总大小 = %d 字节，超出范围上限 %d 字节（疑似混入无关大文件）", manifest.TotalBytes, maxBytes)
	}
	stepScopes := nonVersionScopes(allowedScopes)
	sawVersion := false
	sawStepScope := len(stepScopes) == 0
	for _, file := range manifest.Files {
		if pathMatchesAnyPrefix(file.Path, excludedDirs) {
			return fmt.Errorf("备份清单意外包含无关非核心文件 %q", file.Path)
		}
		if !pathMatchesAnyPrefix(file.Path, allowedScopes) {
			return fmt.Errorf("备份清单包含未声明作用域外文件 %q（允许作用域：%v）", file.Path, allowedScopes)
		}
		if file.Path == datapaths.RelVersionFile {
			sawVersion = true
		}
		if pathMatchesAnyPrefix(file.Path, stepScopes) {
			sawStepScope = true
		}
	}
	if !sawVersion || !sawStepScope {
		return fmt.Errorf("备份清单缺少版本或步骤作用域条目：sawVersion=%v sawStepScope=%v scopes=%v files=%#v", sawVersion, sawStepScope, allowedScopes, manifest.Files)
	}
	return nil
}

func nonVersionScopes(allowedScopes []string) []string {
	out := make([]string, 0, len(allowedScopes))
	for _, scope := range allowedScopes {
		if scope == datapaths.RelVersionFile {
			continue
		}
		out = append(out, scope)
	}
	return out
}

func assertBackupDiskMatchesScopes(backupDataDir string, allowedScopes []string, excludedDirs []string) error {
	for _, excluded := range excludedDirs {
		candidate := filepath.Join(backupDataDir, filepath.FromSlash(excluded))
		if _, err := os.Stat(candidate); !os.IsNotExist(err) {
			return fmt.Errorf("备份目录意外复制了无关非核心目录 %s", excluded)
		}
	}
	return filepath.WalkDir(backupDataDir, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(backupDataDir, current)
		if err != nil {
			return err
		}
		slashPath := filepath.ToSlash(rel)
		if pathMatchesAnyPrefix(slashPath, excludedDirs) {
			return fmt.Errorf("备份目录意外包含无关非核心文件 %q", slashPath)
		}
		if !pathMatchesAnyPrefix(slashPath, allowedScopes) {
			return fmt.Errorf("备份目录包含未声明作用域外文件 %q（允许作用域：%v）", slashPath, allowedScopes)
		}
		return nil
	})
}

func sumDirectoryBytes(dataDir string, dirs []string) (int64, error) {
	var total int64
	for _, rel := range dirs {
		full := filepath.Join(dataDir, filepath.FromSlash(rel))
		err := filepath.WalkDir(full, func(_ string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			return nil
		})
		if err != nil {
			return 0, fmt.Errorf("统计无关目录 %s 大小失败：%w", rel, err)
		}
	}
	return total, nil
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
