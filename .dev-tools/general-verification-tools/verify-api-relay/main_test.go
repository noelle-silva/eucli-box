package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeRepoFixture 写入满足 instclient.FindRepoRoot 校验的最小仓库目录。
func writeRepoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "launch"), 0o755); err != nil {
		t.Fatalf("创建 launch 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "launch", "eucli-inst.toml"), []byte("version = 1\n"), 0o644); err != nil {
		t.Fatalf("写入清单失败：%v", err)
	}
	return root
}

// writeInstStub 写入一个 eucli-inst 可执行桩文件。
func writeInstStub(t *testing.T, dir string) string {
	t.Helper()
	name := "eucli-inst"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("stub"), 0o755); err != nil {
		t.Fatalf("写入桩文件 %s 失败：%v", path, err)
	}
	return path
}

func TestParseOptions(t *testing.T) {
	root := writeRepoFixture(t)
	instBin := writeInstStub(t, t.TempDir())

	opts, err := parseOptions([]string{"-root", root, "-inst-bin", instBin})
	if err != nil {
		t.Fatalf("parseOptions() 失败：%v", err)
	}
	if opts.root != root {
		t.Fatalf("root = %s，期望 %s", opts.root, root)
	}
	if opts.instBin != instBin {
		t.Fatalf("instBin = %s，期望 %s", opts.instBin, instBin)
	}

	if _, err := parseOptions([]string{"-root", root, "-inst-bin", instBin, "extra"}); err == nil {
		t.Fatal("期望位置参数返回错误")
	}
	if _, err := parseOptions([]string{"-root", root, "-inst-bin", instBin, "-unknown"}); err == nil {
		t.Fatal("期望未知参数返回错误")
	}
	incomplete := t.TempDir()
	if err := os.WriteFile(filepath.Join(incomplete, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if _, err := parseOptions([]string{"-root", incomplete, "-inst-bin", instBin}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
	if _, err := parseOptions([]string{"-root", root, "-inst-bin", filepath.Join(t.TempDir(), "missing.exe")}); err == nil {
		t.Fatal("期望 eucli-inst 不存在时返回错误")
	}
}

func TestRequireModelOrder(t *testing.T) {
	groupFirst := []string{
		"group/routing/assistant",
		"group/fallback/auto",
		"provider/mock-openai/mock-gpt",
		"provider/mock-anthropic/mock-claude",
		"provider/mock-fail/fail-primary",
	}
	if err := requireModelOrder(groupFirst); err != nil {
		t.Fatalf("合法顺序被判定为失败：%v", err)
	}
	providerFirst := []string{
		"provider/mock-openai/mock-gpt",
		"group/routing/assistant",
		"group/fallback/auto",
		"provider/mock-anthropic/mock-claude",
	}
	if err := requireModelOrder(providerFirst); err == nil {
		t.Fatal("期望单供应商模型排在模型组之前时返回错误")
	}
	if err := requireModelOrder([]string{"group/routing/assistant"}); err == nil {
		t.Fatal("期望缺少必需模型时返回错误")
	}
}

func TestSSEReader(t *testing.T) {
	payload := "event: message_start\ndata: {\"type\":\"message_start\"}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"data: [DONE]\n\n"
	reader := newSSEReader(strings.NewReader(payload))
	first, err := reader.next()
	if err != nil {
		t.Fatalf("读取首条事件失败：%v", err)
	}
	if first.Name != "message_start" || first.Data != `{"type":"message_start"}` {
		t.Fatalf("首条事件 = %#v", first)
	}
	second, err := reader.next()
	if err != nil {
		t.Fatalf("读取第二条事件失败：%v", err)
	}
	if second.Name != "content_block_delta" || !strings.Contains(second.Data, "text_delta") {
		t.Fatalf("第二条事件 = %#v", second)
	}
	third, err := reader.next()
	if err != nil {
		t.Fatalf("读取第三条事件失败：%v", err)
	}
	if third.Name != "" || third.Data != "[DONE]" {
		t.Fatalf("第三条事件 = %#v", third)
	}
	if _, err := reader.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("流结束后错误 = %v，期望 io.EOF", err)
	}
}

func TestExcerptText(t *testing.T) {
	if got := excerptText([]byte("  short  ")); got != "short" {
		t.Fatalf("excerptText(short) = %q", got)
	}
	long := strings.Repeat("x", 500)
	got := excerptText([]byte(long))
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 401 {
		t.Fatalf("excerptText(long) 长度 = %d", len([]rune(got)))
	}
}
