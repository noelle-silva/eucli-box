package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/launchconfig"
	"eucli-box/pkg/serviceprofile"
	acpsystem "eucli-box/src/acp-system"
)

const (
	envACPURL        = "EUCLI_BOX_ACP_URL"
	envACPKey        = "EUCLI_BOX_ACP_KEY"
	acpWebSocketPath = "/ws/acp"
)

type acpRelayTarget struct {
	WSURL string
	Key   string
}

func resolveACPRelayTarget(opts cliOptions, launchCfg launchconfig.Config, instanceRoot string, getenv func(string) string) (acpRelayTarget, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	explicitURL := firstNonEmpty(opts.acpURL, getenv(envACPURL))
	explicitKey := firstNonEmpty(opts.acpKey, getenv(envACPKey))

	if explicitURL != "" {
		return resolveExplicitACPTarget(explicitURL, explicitKey, opts, launchCfg, instanceRoot, getenv)
	}

	dataDir, err := resolveACPDataDir(opts, launchCfg, instanceRoot, getenv)
	if err != nil {
		return acpRelayTarget{}, fmt.Errorf("解析 ACP 主服务数据目录失败：%w", err)
	}
	profile, err := serviceprofile.Load(dataDir)
	if err != nil {
		return acpRelayTarget{}, fmt.Errorf("读取主服务启动配置画像（service-profile.json）失败，请先启动 eucli-box 主服务或通过 -acp-url 指定地址：%w", err)
	}
	return acpRelayTarget{
		WSURL: fmt.Sprintf("ws://%s%s", profile.ListenAddr(), acpWebSocketPath),
		Key:   firstNonEmpty(explicitKey, profile.Key),
	}, nil
}

func resolveExplicitACPTarget(explicitURL string, explicitKey string, opts cliOptions, launchCfg launchconfig.Config, instanceRoot string, getenv func(string) string) (acpRelayTarget, error) {
	wsURL, err := normalizeACPWebSocketURL(explicitURL)
	if err != nil {
		return acpRelayTarget{}, err
	}
	key := explicitKey
	if key == "" {
		key = loadOptionalACPKey(opts, launchCfg, instanceRoot, getenv)
	}
	return acpRelayTarget{
		WSURL: wsURL,
		Key:   key,
	}, nil
}

func runACPRelay(ctx context.Context, opts cliOptions, stdin io.Reader, stdout io.Writer, getenv func(string) string) error {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var instanceRoot string
	if executablePath, err := os.Executable(); err == nil {
		instanceRoot = filepath.Dir(filepath.Clean(executablePath))
	}
	var launchCfg launchconfig.Config
	if loaded, err := launchconfig.LoadFromDir(instanceRoot); err == nil {
		launchCfg = loaded
	}
	target, err := resolveACPRelayTarget(opts, launchCfg, instanceRoot, getenv)
	if err != nil {
		return err
	}
	return acpsystem.RelayStdioToWebSocket(ctx, stdin, stdout, target.WSURL, target.Key)
}

func normalizeACPWebSocketURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("ACP 目标地址不能为空")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析 ACP 目标地址 %q 失败：%w", rawURL, err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	case "ws":
		parsed.Scheme = "ws"
	case "wss":
		parsed.Scheme = "wss"
	default:
		return "", fmt.Errorf("ACP 目标地址 %q 协议无效（仅支持 http/https/ws/wss）", rawURL)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("ACP 目标地址 %q 缺少有效主机地址", rawURL)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = acpWebSocketPath
		parsed.RawPath = ""
	}
	return parsed.String(), nil
}

func resolveACPDataDir(opts cliOptions, launchCfg launchconfig.Config, instanceRoot string, getenv func(string) string) (string, error) {
	if strings.TrimSpace(opts.dataDir) != "" {
		return launchconfig.ValidateDataDir(opts.dataDir)
	}
	if envDir := strings.TrimSpace(getenv(envDataDir)); envDir != "" {
		return filepath.Clean(envDir), nil
	}
	if launchDir := strings.TrimSpace(launchCfg.DataDir); launchDir != "" {
		return filepath.Join(launchDir, "data"), nil
	}
	if root := strings.TrimSpace(instanceRoot); root != "" {
		return filepath.Join(root, "data"), nil
	}
	return "", errors.New("未找到可用的数据目录")
}

func loadOptionalACPKey(opts cliOptions, launchCfg launchconfig.Config, instanceRoot string, getenv func(string) string) string {
	dataDir, err := resolveACPDataDir(opts, launchCfg, instanceRoot, getenv)
	if err != nil {
		return ""
	}
	profile, err := serviceprofile.Load(dataDir)
	if err != nil {
		return ""
	}
	return profile.Key
}
