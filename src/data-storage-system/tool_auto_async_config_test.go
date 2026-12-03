package datastorage

import (
	"context"
	"testing"

	"eucli-box/pkg/types"
)

// TestToolAutoAsyncConfigDefaultsAndPersistence 钉住配置默认值与往返：
// 缺省读回来是「开 + 15 秒」，写入的值原样读回。
func TestToolAutoAsyncConfigDefaultsAndPersistence(t *testing.T) {
	system := newTestSystem(t)
	config, err := system.LoadToolAutoAsyncConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolAutoAsyncConfig(default) error = %v", err)
	}
	if !config.Enabled || config.TimeoutMs != types.ToolAutoAsyncTimeoutMsDefault {
		t.Fatalf("default config = %#v", config)
	}

	saved, err := system.SaveToolAutoAsyncConfig(context.Background(), types.ToolAutoAsyncConfig{Enabled: false, TimeoutMs: 42 * 1000})
	if err != nil {
		t.Fatalf("SaveToolAutoAsyncConfig() error = %v", err)
	}
	if saved.Enabled || saved.TimeoutMs != 42*1000 || saved.UpdatedAt.IsZero() {
		t.Fatalf("saved config = %#v", saved)
	}
	loaded, err := system.LoadToolAutoAsyncConfig(context.Background())
	if err != nil {
		t.Fatalf("LoadToolAutoAsyncConfig(saved) error = %v", err)
	}
	if loaded.Enabled || loaded.TimeoutMs != 42*1000 {
		t.Fatalf("loaded config = %#v", loaded)
	}
}
