package releasecredentials

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"eucli-box/pkg/types"
	"eucli-box/pkg/workspace"
)

const (
	relativePath = workspace.RelativeCredentialsPath

	// AuthModeGH 默认使用本机已登录的 GitHub CLI（gh auth token）提供发布凭据。
	AuthModeGH = "gh"
	// AuthModeEnvFile 保留的备选方式：从本地 .dev-workspace/.release/config/github.env 读取分仓双令牌。
	AuthModeEnvFile = "env-file"

	// EnvAuthMode 允许通过环境变量在 gh 与 env-file 之间显式切换默认认证方式。
	EnvAuthMode = "EUCLI_RELEASE_AUTH_MODE"
	// EnvGHBin 允许显式指定 gh 可执行文件路径，缺省从 PATH 查找。
	EnvGHBin = "EUCLI_GH_BIN"
)

var keyByKind = map[string]string{
	types.ReleaseArtifactKindTool:   "EUCLI_TOOLS_GITHUB_TOKEN",
	types.ReleaseArtifactKindPlugin: "EUCLI_PLUGINS_GITHUB_TOKEN",
}

// Options 描述一次发布凭据读取的参数：AuthMode 缺省按环境变量与默认 gh 解析。
type Options struct {
	RepositoryRoot string
	AuthMode       string
	GHBin          string
}

type loadDeps struct {
	getenv     func(string) string
	runGHToken func(ctx context.Context, ghBin string) (string, error)
}

type Credentials struct {
	values      map[string]string
	sharedToken string
}

// ResolveMode 按「显式参数 > EUCLI_RELEASE_AUTH_MODE > 默认 gh」解析并校验认证方式。
func ResolveMode(explicit string, getenv func(string) string) (string, error) {
	raw := strings.TrimSpace(explicit)
	if raw == "" && getenv != nil {
		raw = strings.TrimSpace(getenv(EnvAuthMode))
	}
	if raw == "" {
		return AuthModeGH, nil
	}
	normalized := strings.ToLower(raw)
	switch normalized {
	case AuthModeGH, AuthModeEnvFile:
		return normalized, nil
	default:
		return "", fmt.Errorf("不支持的发布认证方式 %q（可选值：%s、%s）", raw, AuthModeGH, AuthModeEnvFile)
	}
}

// LoadWithOptions 按解析后的认证方式加载凭据；选定方式失败时如实报错，绝不静默切换。
func LoadWithOptions(ctx context.Context, options Options) (Credentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return loadWithDeps(ctx, options, loadDeps{
		getenv:     os.Getenv,
		runGHToken: runGHAuthToken,
	})
}

func loadWithDeps(ctx context.Context, options Options, deps loadDeps) (Credentials, error) {
	mode, err := ResolveMode(options.AuthMode, deps.getenv)
	if err != nil {
		return Credentials{}, err
	}
	switch mode {
	case AuthModeEnvFile:
		return Load(options.RepositoryRoot)
	case AuthModeGH:
		return loadFromGH(ctx, options.GHBin, deps)
	default:
		return Credentials{}, fmt.Errorf("不支持的发布认证方式 %q", mode)
	}
}

func loadFromGH(ctx context.Context, ghBin string, deps loadDeps) (Credentials, error) {
	resolvedBin := strings.TrimSpace(ghBin)
	if resolvedBin == "" && deps.getenv != nil {
		resolvedBin = strings.TrimSpace(deps.getenv(EnvGHBin))
	}
	raw, err := deps.runGHToken(ctx, resolvedBin)
	if err != nil {
		return Credentials{}, fmt.Errorf(
			"通过 GitHub CLI（%s）读取登录凭据失败：%w；请先执行 gh auth login，或显式切换到 -auth-mode=%s",
			AuthModeGH, err, AuthModeEnvFile,
		)
	}
	token := strings.TrimSpace(raw)
	if token == "" {
		return Credentials{}, fmt.Errorf(
			"GitHub CLI（%s）返回了空凭据；请先执行 gh auth login，或显式切换到 -auth-mode=%s",
			AuthModeGH, AuthModeEnvFile,
		)
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return Credentials{}, fmt.Errorf("GitHub CLI（%s）返回的凭据格式无效（包含空白字符）", AuthModeGH)
	}
	return Credentials{sharedToken: token}, nil
}

func runGHAuthToken(ctx context.Context, ghBin string) (string, error) {
	binary := strings.TrimSpace(ghBin)
	if binary == "" {
		lookedUp, err := exec.LookPath("gh")
		if err != nil {
			return "", errors.New("未在 PATH 中找到 gh 可执行文件")
		}
		binary = lookedUp
	}
	cmd := exec.CommandContext(ctx, binary, "auth", "token")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("gh auth token 失败：%s", detail)
		}
		return "", fmt.Errorf("gh auth token 执行失败：%w", err)
	}
	return stdout.String(), nil
}

// Load 按备选 env-file 方式从本地 .dev-workspace/.release/config/github.env 读取双令牌凭据。
func Load(repositoryRoot string) (Credentials, error) {
	root, err := filepath.Abs(strings.TrimSpace(repositoryRoot))
	if err != nil || strings.TrimSpace(repositoryRoot) == "" {
		return Credentials{}, fmt.Errorf("GitHub 凭据所在的项目根目录无效")
	}
	path := filepath.Join(root, filepath.FromSlash(relativePath))
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Credentials{}, fmt.Errorf("缺少本地发布凭据文件 %s", relativePath)
		}
		return Credentials{}, fmt.Errorf("读取 GitHub 凭据文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return Credentials{}, fmt.Errorf("GitHub 凭据文件必须是普通文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return Credentials{}, fmt.Errorf("打开 GitHub 凭据文件失败：%w", err)
	}
	defer func() { _ = file.Close() }()

	values, err := parseEnvFile(file)
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{values: values}, nil
}

func parseEnvFile(file *os.File) (map[string]string, error) {
	allowed := make(map[string]struct{}, len(keyByKind))
	for _, key := range keyByKind {
		allowed[key] = struct{}{}
	}
	values := make(map[string]string, len(allowed))
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !ok || key == "" {
			return nil, fmt.Errorf("%s 第 %d 行格式无效，必须使用 NAME=value", relativePath, lineNumber)
		}
		if _, ok := allowed[key]; !ok {
			return nil, fmt.Errorf("%s 第 %d 行包含未知字段 %s", relativePath, lineNumber, key)
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("%s 包含重复字段 %s", relativePath, key)
		}
		if strings.ContainsAny(value, "\"' \t") {
			return nil, fmt.Errorf("%s 中的 %s 必须直接填写凭据，不使用引号或空格", relativePath, key)
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取 GitHub 凭据文件失败：%w", err)
	}
	for _, key := range keyByKind {
		if _, exists := values[key]; !exists {
			return nil, fmt.Errorf("%s 缺少字段 %s", relativePath, key)
		}
	}
	return values, nil
}

func (c Credentials) TokenFor(kind string) (string, error) {
	key, ok := keyByKind[strings.TrimSpace(kind)]
	if !ok {
		return "", fmt.Errorf("未知的正式发行类别 %q", kind)
	}
	if c.sharedToken != "" {
		return c.sharedToken, nil
	}
	token := strings.TrimSpace(c.values[key])
	if token == "" {
		return "", fmt.Errorf("%s 中的 %s 尚未填写", relativePath, key)
	}
	return token, nil
}
