package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"eucli-box/pkg/launchconfig"
)

func TestParseCLIOptions(t *testing.T) {
	t.Parallel()

	opts, help, err := parseCLIOptions([]string{
		"-data-dir", "/tmp/box-a",
		"-instance", "dev-a",
		"-port", "0",
		"-secret-key-path", "/tmp/box-a/custom.key",
	}, &bytes.Buffer{})
	if err != nil || help {
		t.Fatalf("parseCLIOptions() = %+v, help=%t, err=%v", opts, help, err)
	}
	if opts.dataDir != "/tmp/box-a" || opts.instance != "dev-a" || opts.port != "0" || opts.secretKeyPath != "/tmp/box-a/custom.key" {
		t.Fatalf("unexpected opts = %+v", opts)
	}

	_, help, err = parseCLIOptions([]string{"-help"}, &bytes.Buffer{})
	if err != nil || !help {
		t.Fatalf("expected help=true err=nil, got help=%t err=%v", help, err)
	}

	if _, _, err := parseCLIOptions([]string{"extra-pos-arg"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected error for positional arg")
	}
}

func TestResolveRuntimeOverridesPrecedence(t *testing.T) {
	t.Parallel()

	flagDir := filepath.Join(t.TempDir(), "flag-data")
	envDir := filepath.Join(t.TempDir(), "env-data")
	launchDir := filepath.Join(t.TempDir(), "launch-root")
	launchPort := 18765
	baseLaunch := launchconfig.Config{Instance: "launch-inst", DataDir: launchDir, Port: &launchPort}

	env := map[string]string{
		envDataDir:  envDir,
		envInstance: "env-inst",
		envPort:     "19876",
	}
	getenv := func(k string) string { return env[k] }

	t.Run("命令行参数优先于环境变量和 launch.local.json", func(t *testing.T) {
		got, err := resolveRuntimeOverrides(cliOptions{
			dataDir:  flagDir,
			instance: "flag-inst",
			port:     "0",
		}, baseLaunch, getenv)
		if err != nil {
			t.Fatalf("resolveRuntimeOverrides() error = %v", err)
		}
		if got.dataDir != flagDir || got.instance != "flag-inst" || !got.ephemeralPort || got.port != nil {
			t.Fatalf("got = %+v", got)
		}
		if got.secretKeyPath != filepath.Join(flagDir, "secret.key") {
			t.Fatalf("隔离数据目录应自动收口本地主密钥路径，got %q", got.secretKeyPath)
		}
	})

	t.Run("环境变量优先于 launch.local.json", func(t *testing.T) {
		got, err := resolveRuntimeOverrides(cliOptions{}, baseLaunch, getenv)
		if err != nil {
			t.Fatalf("resolveRuntimeOverrides() error = %v", err)
		}
		if got.dataDir != envDir || got.instance != "env-inst" || got.port == nil || *got.port != 19876 {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("非法参数被拒绝", func(t *testing.T) {
		if _, err := resolveRuntimeOverrides(cliOptions{dataDir: "relative/path"}, launchconfig.Config{}, func(string) string { return "" }); err == nil {
			t.Fatal("相对路径 -data-dir 应被拒绝")
		}
		if _, err := resolveRuntimeOverrides(cliOptions{instance: "../bad"}, launchconfig.Config{}, func(string) string { return "" }); err == nil {
			t.Fatal("非法 -instance 应被拒绝")
		}
		if _, err := resolveRuntimeOverrides(cliOptions{port: "70000"}, launchconfig.Config{}, func(string) string { return "" }); err == nil {
			t.Fatal("越界 -port 应被拒绝")
		}
	})
}
