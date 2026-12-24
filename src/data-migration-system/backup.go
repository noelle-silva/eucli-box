package datamigration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	backupSchemaVersion = 1
	versionFileScope    = datapaths.RelVersionFile
	spaceReserveBytes   = 1 << 20
)

// backupManifest 是备份清单：每个文件的相对路径、字节大小与 SHA-256。
type backupManifest struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Files         []backupManifestFile `json:"files"`
	TotalBytes    int64                `json:"totalBytes"`
	CreatedAt     string               `json:"createdAt"`
}

type backupManifestFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
}

// backupScopeForChain 返回本次实际执行迁移链的恢复范围并集加上版本事实文件，
// 绝不把未参与本次迁移的历史旧步骤目录拉入备份。
func backupScopeForChain(chain []Step) []string {
	scope := []string{versionFileScope}
	for _, step := range chain {
		scope = append(scope, step.Scope...)
	}
	return normalizeBackupScope(scope)
}

// backupScopeFor 返回指定步骤的恢复范围并集加上版本事实文件。
func backupScopeFor(stepIDs []string) ([]string, error) {
	byID := make(map[string]Step, len(registry))
	for _, step := range registeredSteps() {
		byID[step.ID] = step
	}
	scope := []string{versionFileScope}
	for _, id := range stepIDs {
		step, exists := byID[id]
		if !exists {
			return nil, fmt.Errorf("backup scope references unregistered step %s", id)
		}
		scope = append(scope, step.Scope...)
	}
	return normalizeBackupScope(scope), nil
}

// normalizeBackupScope 归一化并去重范围条目，同时剔除已被更宽父目录包含的子条目。
func normalizeBackupScope(raw []string) []string {
	cleaned := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(entry)), "/")
		if norm == "" || norm == "." {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		cleaned = append(cleaned, norm)
	}
	sort.Slice(cleaned, func(i, j int) bool {
		di := strings.Count(cleaned[i], "/")
		dj := strings.Count(cleaned[j], "/")
		if di != dj {
			return di < dj
		}
		return cleaned[i] < cleaned[j]
	})
	result := make([]string, 0, len(cleaned))
	for _, entry := range cleaned {
		if scopeMatches(result, entry) {
			continue
		}
		result = append(result, entry)
	}
	return result
}

// scopeMatches 判断以 / 分隔的相对路径是否落在范围前缀内。
// 范围条目本身可以是文件也可以是目录前缀。
func scopeMatches(scope []string, slashPath string) bool {
	for _, entry := range scope {
		if slashPath == entry || strings.HasPrefix(slashPath, entry+"/") {
			return true
		}
	}
	return false
}

// scopeContainsDir 判断目录是否位于范围覆盖的树内（用于恢复时清理迁移新产生的目录）。
func scopeContainsDir(scope []string, slashDir string) bool {
	for _, entry := range scope {
		if slashDir == entry || strings.HasPrefix(slashDir, entry+"/") || strings.HasPrefix(entry, slashDir+"/") {
			return true
		}
	}
	return false
}

// checkPathReparseSafe 校验从 dataDir 到目标相对路径的每一级已存在祖先目录，
// 确保不包含符号链接或重解析点，而不扫描任何无关兄弟目录。
func checkPathReparseSafe(dataDir string, slashTarget string) error {
	rootInfo, err := os.Lstat(dataDir)
	if err != nil {
		return err
	}
	reparse, err := isReparsePoint(dataDir, rootInfo)
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("data directory contains a reparse point: %s", dataDir)
	}
	parts := strings.Split(slashTarget, "/")
	current := dataDir
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil
			}
			return statErr
		}
		isRP, rpErr := isReparsePoint(current, info)
		if rpErr != nil {
			return rpErr
		}
		if isRP {
			return fmt.Errorf("data directory contains a reparse point: %s", current)
		}
	}
	return nil
}

// walkScopedEntries 仅遍历 scope 覆盖的目标文件与目录，绝不全盘遍历无关数据目录。
func walkScopedEntries(ctx context.Context, dataDir string, scope []string, visit func(slashPath string, info os.FileInfo, fullPath string) error) error {
	normalized := normalizeBackupScope(scope)
	visited := make(map[string]struct{})
	for _, entry := range normalized {
		if err := walkSingleScopeEntry(ctx, dataDir, entry, visited, visit); err != nil {
			return err
		}
	}
	return nil
}

func walkSingleScopeEntry(ctx context.Context, dataDir string, entry string, visited map[string]struct{}, visit func(slashPath string, info os.FileInfo, fullPath string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkPathReparseSafe(dataDir, entry); err != nil {
		return err
	}
	target := filepath.Join(dataDir, filepath.FromSlash(entry))
	info, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		if _, dup := visited[entry]; dup {
			return nil
		}
		visited[entry] = struct{}{}
		return visit(entry, info, target)
	}
	return walkScopedDir(ctx, dataDir, target, visited, visit)
}

func walkScopedDir(ctx context.Context, dataDir string, root string, visited map[string]struct{}, visit func(slashPath string, info os.FileInfo, fullPath string) error) error {
	return filepath.WalkDir(root, func(current string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		isRP, err := isReparsePoint(current, fi)
		if err != nil {
			return err
		}
		if isRP {
			return fmt.Errorf("data directory contains a reparse point: %s", current)
		}
		rel, err := filepath.Rel(dataDir, current)
		if err != nil {
			return err
		}
		slashPath := filepath.ToSlash(rel)
		if _, dup := visited[slashPath]; dup {
			return nil
		}
		visited[slashPath] = struct{}{}
		return visit(slashPath, fi, current)
	})
}

// collectBackupFiles 仅扫描 scope 覆盖的目标文件与目录，返回相对路径（/ 分隔）与字节总量。
// 遇到范围内的符号链接或重解析点立即失败，不跟随；范围外的无关目录零触碰。
func collectBackupFiles(ctx context.Context, dataDir string, scope []string) ([]string, int64, error) {
	files := make([]string, 0)
	var total int64
	err := walkScopedEntries(ctx, dataDir, scope, func(slashPath string, info os.FileInfo, _ string) error {
		if info.IsDir() {
			return nil
		}
		if scopeMatches(scope, slashPath) {
			files = append(files, slashPath)
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return nil, 0, migrationPrepareFailed("failed to walk data directory for backup", err)
	}
	sort.Strings(files)
	return files, total, nil
}

type backupProgressContext struct {
	fromVersion string
	toVersion   string
	stepTotal   int
	observer    ProgressObserver
}

// establishBackup 建立本次迁移运行的恢复资料（无进度回调便捷入口）。
func establishBackup(ctx context.Context, dataDir string, w workspace, runID string, scope []string) (backupManifest, error) {
	return establishBackupWithProgress(ctx, dataDir, w, runID, scope, backupProgressContext{})
}

// establishBackupWithProgress 建立本次迁移运行的恢复资料：复制范围内文件、写清单、重新核对，并按文件上报备份进度。
func establishBackupWithProgress(ctx context.Context, dataDir string, w workspace, runID string, scope []string, prog backupProgressContext) (backupManifest, error) {
	emitProgress(prog.observer, types.BoxStartupStatus{
		Phase:       types.StartupPhaseMigrating,
		Stage:       types.StartupStagePreparing,
		FromVersion: prog.fromVersion,
		ToVersion:   prog.toVersion,
		StepTotal:   prog.stepTotal,
		Percent:     2,
		Message:     fmt.Sprintf("正在扫描本次升级（%s → %s）涉及的目录…", prog.fromVersion, prog.toVersion),
	})
	files, total, err := collectBackupFiles(ctx, dataDir, scope)
	if err != nil {
		return backupManifest{}, err
	}
	required := 2*uint64(total) + spaceReserveBytes
	if err := checkDiskSpace(w.dir, required); err != nil {
		return backupManifest{}, migrationPrepareFailed("insufficient space for migration backup", err)
	}
	dataBackupDir := w.backupDataDir(runID)
	if err := os.MkdirAll(dataBackupDir, 0o700); err != nil {
		return backupManifest{}, migrationPrepareFailed("failed to create backup directory", err)
	}
	manifest := backupManifest{
		SchemaVersion: backupSchemaVersion,
		Files:         make([]backupManifestFile, 0, len(files)),
		TotalBytes:    total,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	}
	var copiedBytes int64
	emitProgress(prog.observer, types.BoxStartupStatus{
		Phase:          types.StartupPhaseMigrating,
		Stage:          types.StartupStageBackingUp,
		FromVersion:    prog.fromVersion,
		ToVersion:      prog.toVersion,
		StepTotal:      prog.stepTotal,
		FilesCompleted: 0,
		FilesTotal:     len(files),
		BytesCompleted: 0,
		BytesTotal:     total,
		Percent:        5,
		Message:        fmt.Sprintf("正在备份迁移涉及的数据（0/%d 个文件）…", len(files)),
	})
	for idx, slashPath := range files {
		if err := ctx.Err(); err != nil {
			return backupManifest{}, migrationPrepareFailed("migration backup cancelled", err)
		}
		source := filepath.Join(dataDir, filepath.FromSlash(slashPath))
		target := filepath.Join(dataBackupDir, filepath.FromSlash(slashPath))
		digest, size, err := copyFileWithHash(source, target)
		if err != nil {
			return backupManifest{}, migrationPrepareFailed("failed to copy "+slashPath+" into backup", err)
		}
		manifest.Files = append(manifest.Files, backupManifestFile{Path: slashPath, SizeBytes: size, SHA256: digest})
		copiedBytes += size
		completed := idx + 1
		percent := 5 + (completed*40)/maxInt(len(files), 1)
		emitProgress(prog.observer, types.BoxStartupStatus{
			Phase:          types.StartupPhaseMigrating,
			Stage:          types.StartupStageBackingUp,
			FromVersion:    prog.fromVersion,
			ToVersion:      prog.toVersion,
			StepTotal:      prog.stepTotal,
			FilesCompleted: completed,
			FilesTotal:     len(files),
			BytesCompleted: copiedBytes,
			BytesTotal:     total,
			Percent:        percent,
			Message:        fmt.Sprintf("正在备份迁移涉及的数据（%d/%d 个文件）…", completed, len(files)),
		})
	}
	if err := writeBackupManifest(w.manifestFile(runID), manifest); err != nil {
		return backupManifest{}, migrationPrepareFailed("failed to write backup manifest", err)
	}
	loaded, err := readBackupManifest(w.manifestFile(runID))
	if err != nil {
		return backupManifest{}, migrationPrepareFailed("failed to re-read backup manifest", err)
	}
	for _, file := range loaded.Files {
		sourceDigest, err := fileSHA256(filepath.Join(dataDir, filepath.FromSlash(file.Path)))
		if err != nil {
			return backupManifest{}, migrationPrepareFailed("failed to verify source file "+file.Path, err)
		}
		backupDigest, err := fileSHA256(filepath.Join(dataBackupDir, filepath.FromSlash(file.Path)))
		if err != nil {
			return backupManifest{}, migrationPrepareFailed("failed to verify backup file "+file.Path, err)
		}
		if sourceDigest != file.SHA256 || backupDigest != file.SHA256 {
			return backupManifest{}, migrationPrepareFailed("backup verification mismatch for "+file.Path, nil)
		}
	}
	return loaded, nil
}

// restoreFromBackup 按固定顺序恢复数据目录到迁移开始前：
// 写回备份文件 → 删除范围内不在清单中的文件与空目录（从深到浅）→ 逐文件核对。
func restoreFromBackup(ctx context.Context, dataDir string, w workspace, runID string, scope []string) error {
	manifest, err := readBackupManifest(w.manifestFile(runID))
	if err != nil {
		return err
	}
	dataBackupDir := w.backupDataDir(runID)
	manifestPaths := manifestPathSet(manifest.Files)
	if err := restoreBackupFiles(ctx, dataDir, dataBackupDir, manifest.Files); err != nil {
		return err
	}
	extraFiles, extraDirs, err := collectRestoreExtras(ctx, dataDir, scope, manifestPaths)
	if err != nil {
		return err
	}
	if err := removeExtraFiles(dataDir, extraFiles); err != nil {
		return err
	}
	if err := removeEmptyExtraDirs(dataDir, extraDirs); err != nil {
		return err
	}
	return verifyRestoredFiles(dataDir, manifest.Files)
}

// manifestPathSet 把备份清单的文件路径整理成集合，供恢复时判定「清单之外」。
func manifestPathSet(files []backupManifestFile) map[string]bool {
	paths := make(map[string]bool, len(files))
	for _, file := range files {
		paths[file.Path] = true
	}
	return paths
}

// restoreBackupFiles 按清单把备份文件逐个原子复制回数据目录。
func restoreBackupFiles(ctx context.Context, dataDir string, dataBackupDir string, files []backupManifestFile) error {
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		source := filepath.Join(dataBackupDir, filepath.FromSlash(file.Path))
		target := filepath.Join(dataDir, filepath.FromSlash(file.Path))
		if err := copyFileAtomic(source, target); err != nil {
			return fmt.Errorf("failed to restore %s: %w", file.Path, err)
		}
	}
	return nil
}

// collectRestoreExtras 仅在 scope 覆盖的目录树内收集不在备份清单中的文件与候选空目录，
// 绝不全盘遍历无关数据目录。
func collectRestoreExtras(ctx context.Context, dataDir string, scope []string, manifestPaths map[string]bool) ([]string, []string, error) {
	extraFiles := make([]string, 0)
	extraDirs := make([]string, 0)
	err := walkScopedEntries(ctx, dataDir, scope, func(slashPath string, info os.FileInfo, _ string) error {
		if info.IsDir() {
			if scopeContainsDir(scope, slashPath) {
				extraDirs = append(extraDirs, slashPath)
			}
			return nil
		}
		if scopeMatches(scope, slashPath) && !manifestPaths[slashPath] {
			extraFiles = append(extraFiles, slashPath)
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to walk data directory for restore: %w", err)
	}
	return extraFiles, extraDirs, nil
}

func maxInt(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

// removeExtraFiles 删除清单之外的多余文件。
func removeExtraFiles(dataDir string, extraFiles []string) error {
	for _, slashPath := range extraFiles {
		if err := os.Remove(filepath.Join(dataDir, filepath.FromSlash(slashPath))); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove extra file %s: %w", slashPath, err)
		}
	}
	return nil
}

// removeEmptyExtraDirs 从深到浅删除范围内已清空的目录。
func removeEmptyExtraDirs(dataDir string, extraDirs []string) error {
	sort.Slice(extraDirs, func(i int, j int) bool {
		return strings.Count(extraDirs[i], "/") > strings.Count(extraDirs[j], "/")
	})
	for _, slashPath := range extraDirs {
		if slashPath == "." {
			continue
		}
		target := filepath.Join(dataDir, filepath.FromSlash(slashPath))
		entries, err := os.ReadDir(target)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("failed to read extra directory %s: %w", slashPath, err)
		}
		if len(entries) > 0 {
			continue
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove extra directory %s: %w", slashPath, err)
		}
	}
	return nil
}

// verifyRestoredFiles 逐文件核对恢复后的摘要与备份清单一致。
func verifyRestoredFiles(dataDir string, files []backupManifestFile) error {
	for _, file := range files {
		digest, err := fileSHA256(filepath.Join(dataDir, filepath.FromSlash(file.Path)))
		if err != nil {
			return fmt.Errorf("failed to verify restored file %s: %w", file.Path, err)
		}
		if digest != file.SHA256 {
			return fmt.Errorf("restored file %s does not match backup", file.Path)
		}
	}
	return nil
}

// removeBackupRun 清理本次运行的恢复资料；backup/ 因此为空时一并删除。
func removeBackupRun(w workspace, runID string) error {
	runDir := w.backupRunDir(runID)
	if err := os.RemoveAll(runDir); err != nil {
		return fmt.Errorf("failed to remove backup run %s: %w", runID, err)
	}
	if entries, err := os.ReadDir(w.backupRoot()); err == nil && len(entries) == 0 {
		if removeErr := os.Remove(w.backupRoot()); removeErr != nil && !os.IsNotExist(removeErr) {
			return fmt.Errorf("failed to remove empty backup directory: %w", removeErr)
		}
	}
	return nil
}

func writeBackupManifest(path string, manifest backupManifest) error {
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func readBackupManifest(path string) (backupManifest, error) {
	var manifest backupManifest
	payload, err := os.ReadFile(path)
	if err != nil {
		return manifest, fmt.Errorf("failed to read backup manifest: %w", err)
	}
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return manifest, fmt.Errorf("failed to decode backup manifest: %w", err)
	}
	if manifest.SchemaVersion != backupSchemaVersion {
		return manifest, fmt.Errorf("backup manifest schema version %d is not supported", manifest.SchemaVersion)
	}
	for _, file := range manifest.Files {
		clean, err := validateRelativePath(file.Path)
		if err != nil {
			return manifest, fmt.Errorf("backup manifest contains unsafe path: %w", err)
		}
		if clean != file.Path {
			return manifest, fmt.Errorf("backup manifest path is not normalized: %s", file.Path)
		}
		if len(file.SHA256) != 64 {
			return manifest, fmt.Errorf("backup manifest contains invalid sha256 for %s", file.Path)
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return manifest, fmt.Errorf("backup manifest contains invalid sha256 for %s: %w", file.Path, err)
		}
		if file.SizeBytes < 0 {
			return manifest, fmt.Errorf("backup manifest contains invalid size for %s", file.Path)
		}
	}
	return manifest, nil
}

// copyFileWithHash 复制文件并按字节流计算 SHA-256，返回十六进制摘要与字节数。
func copyFileWithHash(source string, target string) (string, int64, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", 0, err
	}
	input, err := os.Open(source)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = input.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tmp-*")
	if err != nil {
		return "", 0, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, digest), input)
	if err != nil {
		_ = tmp.Close()
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(digest.Sum(nil)), size, nil
}

// copyFileAtomic 以临时文件加原子替换的方式复制文件到目标位置。
func copyFileAtomic(source string, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := io.Copy(tmp, input); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

// fileSHA256 返回文件的 SHA-256 十六进制摘要。
func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
