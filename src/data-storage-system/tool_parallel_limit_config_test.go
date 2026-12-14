package datastorage

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"eucli-box/pkg/datapaths"
	"eucli-box/pkg/types"
)

// TestToolParallelLimitConfigDefaultsAndPersistence 钉住默认值与落盘往返：
// 文件不存在时返回默认 14；保存 1 / 14 / 25 / 超大正整数均原样落盘并跨实例读回。
func TestToolParallelLimitConfigDefaultsAndPersistence(t *testing.T) {
	root := t.TempDir()
	system := newTestSystemAtRoot(t, root)

	config, err := system.LoadToolParallelLimitConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolParallelLimitConfig(default) error = %v", err)
	}
	if config.MaxParallelTools != types.ToolParallelLimitDefault {
		t.Fatalf("default config = %#v, want MaxParallelTools=%d", config, types.ToolParallelLimitDefault)
	}

	for _, limit := range []int{1, 14, 25, 100000} {
		saved, err := system.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: limit})
		if err != nil {
			t.Fatalf("SaveToolParallelLimitConfig(%d) error = %v", limit, err)
		}
		if saved.MaxParallelTools != limit || saved.UpdatedAt.IsZero() {
			t.Fatalf("saved(%d) = %#v", limit, saved)
		}

		// 新起一份存储实例读同一根目录，验证真实落盘而不是内存缓存。
		reopened := newTestSystemAtRoot(t, root)
		loaded, err := reopened.LoadToolParallelLimitConfig(context.Background())
		if err != nil {
			t.Fatalf("reopened LoadToolParallelLimitConfig(%d) error = %v", limit, err)
		}
		if loaded.MaxParallelTools != limit || loaded.UpdatedAt.IsZero() {
			t.Fatalf("reopened loaded(%d) = %#v", limit, loaded)
		}
	}
}

// TestToolParallelLimitConfigDoesNotMaskCorruptionOrInvalidDiskValue 钉住快速失败：
// 磁盘 JSON 损坏必须报错；磁盘手工改坏为 0 或负数时存储层原样暴露，不悄悄改成默认值。
func TestToolParallelLimitConfigDoesNotMaskCorruptionOrInvalidDiskValue(t *testing.T) {
	root := t.TempDir()
	system := newTestSystemAtRoot(t, root)
	target := datapaths.ToolParallelLimitFile(root)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	if err := os.WriteFile(target, []byte("{corrupted json"), 0o600); err != nil {
		t.Fatalf("WriteFile(corrupted) error = %v", err)
	}
	if _, err := system.LoadToolParallelLimitConfig(context.Background()); err == nil {
		t.Fatal("LoadToolParallelLimitConfig(corrupted) error = nil, want error")
	}

	for _, tc := range []struct {
		raw  string
		want int
	}{
		{raw: `{"maxParallelTools":0}`, want: 0},
		{raw: `{"maxParallelTools":-5}`, want: -5},
	} {
		if err := os.WriteFile(target, []byte(tc.raw), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", tc.raw, err)
		}
		loaded, err := system.LoadToolParallelLimitConfig(context.Background())
		if err != nil {
			t.Fatalf("LoadToolParallelLimitConfig(%s) error = %v", tc.raw, err)
		}
		if loaded.MaxParallelTools != tc.want {
			t.Fatalf("LoadToolParallelLimitConfig(%s) = %d, want raw %d", tc.raw, loaded.MaxParallelTools, tc.want)
		}
	}
}

// TestToolParallelLimitConfigConcurrentReadWrite 钉住并发读写安全：
// 多协程并发读写同一配置文件时不得出现半写 JSON 或 Windows 替换冲突。
func TestToolParallelLimitConfigConcurrentReadWrite(t *testing.T) {
	system := newTestSystem(t)
	if _, err := system.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: 14}); err != nil {
		t.Fatalf("seed SaveToolParallelLimitConfig() error = %v", err)
	}

	const workers = 8
	const iterations = 12
	errCh := make(chan error, workers*iterations*2)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for step := range iterations {
				want := 10 + id + step
				if _, err := system.SaveToolParallelLimitConfig(context.Background(), types.ToolParallelLimitConfig{MaxParallelTools: want}); err != nil {
					errCh <- err
					return
				}
				loaded, err := system.LoadToolParallelLimitConfig(context.Background())
				if err != nil {
					errCh <- err
					return
				}
				if loaded.MaxParallelTools < 1 {
					errCh <- os.ErrInvalid
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent read/write failed: %v", err)
	}
}

func newTestSystemAtRoot(t *testing.T, root string) System {
	t.Helper()
	now := time.Now().UTC()
	if err := WriteStorageVersion(context.Background(), root, StorageVersion{Version: "1.0.0", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("WriteStorageVersion() error = %v", err)
	}
	system, err := NewSystem(Config{RootDir: root})
	if err != nil {
		t.Fatalf("NewSystem() error = %v", err)
	}
	if err := system.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	return system
}
