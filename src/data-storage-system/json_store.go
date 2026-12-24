package datastorage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func ensureDirs(paths ...string) error {
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// prepareJSON 把一份文档完整编码并写入同目录的临时文件（含 fsync），
// 返回临时文件路径；落名动作留给 commitJSON。
// 这样调用方可以把编解码、目录创建、fsync 放在临界区之外，
// 临界区内只保留一次 rename。
func prepareJSON(ctx context.Context, target string, value any) (string, error) {
	return prepareJSONDocument(ctx, target, value, true)
}

// prepareJSONDerived 用于派生缓存（索引）：不 fsync。
// 索引的权威事实永远在 data.json，索引丢失或损坏只会被判为无效并重建，
// 因此没有必要为它支付落盘同步成本；dirty 位由权威写路径负责同步。
func prepareJSONDerived(ctx context.Context, target string, value any) (string, error) {
	return prepareJSONDocument(ctx, target, value, false)
}

func marshalJSONDocument(value any) ([]byte, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, storageWriteFailed("failed to marshal json", err)
	}
	return append(payload, '\n'), nil
}

func prepareJSONDocument(ctx context.Context, target string, value any, sync bool) (string, error) {
	payload, err := marshalJSONDocument(value)
	if err != nil {
		return "", err
	}
	return prepareJSONBytes(ctx, target, payload, sync)
}

func prepareJSONBytes(ctx context.Context, target string, payload []byte, sync bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", storageWriteFailed("failed to create parent directory", err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*.json")
	if err != nil {
		return "", storageWriteFailed("failed to create temporary file", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", storageWriteFailed("failed to write temporary file", err)
	}
	if sync {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return "", storageWriteFailed("failed to sync temporary file", err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", storageWriteFailed("failed to close temporary file", err)
	}
	return tmpName, nil
}

func commitJSON(temp string, target string) error {
	return commitJSONWithRetry(temp, target)
}

func writeJSON(ctx context.Context, target string, value any) error {
	temp, err := prepareJSON(ctx, target, value)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }()
	return commitJSON(temp, target)
}

// writeJSONDerived 以无 fsync 的原子替换写入派生缓存（索引），避免为可重建缓存支付落盘同步成本。
func writeJSONDerived(ctx context.Context, target string, value any) error {
	temp, err := prepareJSONDerived(ctx, target, value)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }()
	return commitJSON(temp, target)
}

// writeJSONDerivedIfChanged 在目标派生索引内容与待写字节完全一致时直接跳过写入。
func writeJSONDerivedIfChanged(ctx context.Context, target string, value any) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	payload, err := marshalJSONDocument(value)
	if err != nil {
		return false, err
	}
	if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, payload) {
		return false, nil
	}
	temp, err := prepareJSONBytes(ctx, target, payload, false)
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(temp) }()
	if err := commitJSON(temp, target); err != nil {
		return false, err
	}
	return true, nil
}

func readFileBytes(ctx context.Context, target string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, storageReadFailed("read cancelled", err)
	}
	payload, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storageReadFailed("json file does not exist", err)
		}
		return nil, storageReadFailed("failed to read json file", err)
	}
	return payload, nil
}

func decodeJSON[T any](payload []byte) (T, error) {
	var value T
	if err := json.Unmarshal(payload, &value); err != nil {
		return value, storageReadFailed("failed to decode json file", err)
	}
	return value, nil
}

func readJSON[T any](ctx context.Context, target string) (T, error) {
	payload, err := readFileBytes(ctx, target)
	if err != nil {
		var zero T
		return zero, err
	}
	return decodeJSON[T](payload)
}

func dataFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func directoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
