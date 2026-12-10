package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"devtools/common/instclient"
	"eucli-box/pkg/datapaths"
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
	incomplete := t.TempDir()
	if err := os.WriteFile(filepath.Join(incomplete, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatalf("写入 go.mod 失败：%v", err)
	}
	if _, err := parseOptions([]string{"-root", incomplete, "-inst-bin", instBin}); err == nil {
		t.Fatal("期望缺少仓库标记时返回错误")
	}
}

func TestCustomInjectSpecContract(t *testing.T) {
	var spec struct {
		Sessions []struct {
			Title    string `json:"title"`
			Messages []struct {
				Type         string `json:"type"`
				Content      string `json:"content"`
				Reasoning    string `json:"reasoning"`
				BranchID     string `json:"branchId"`
				ParentIndex  *int   `json:"parentIndex"`
				ErrorMessage string `json:"errorMessage"`
			} `json:"messages"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(customInjectSpec), &spec); err != nil {
		t.Fatalf("解析定向注入规格失败：%v", err)
	}
	if len(spec.Sessions) != 1 {
		t.Fatalf("会话数 = %d，期望 1", len(spec.Sessions))
	}
	session := spec.Sessions[0]
	if session.Title != customSessionTitle {
		t.Fatalf("会话标题 = %q，期望 %q", session.Title, customSessionTitle)
	}
	if len(session.Messages) != 4 {
		t.Fatalf("消息数 = %d，期望 4", len(session.Messages))
	}
	if session.Messages[2].BranchID != customBranchID {
		t.Fatalf("分支标识 = %q，期望 %q", session.Messages[2].BranchID, customBranchID)
	}
	if session.Messages[1].ParentIndex == nil || *session.Messages[1].ParentIndex != 0 {
		t.Fatalf("第二条消息父索引 = %v，期望 0", session.Messages[1].ParentIndex)
	}
	if session.Messages[1].Reasoning == "" {
		t.Fatal("第二条消息缺少思考内容")
	}
	if session.Messages[3].ErrorMessage == "" {
		t.Fatal("第四条消息缺少错误样本")
	}
}

func TestEqualStrings(t *testing.T) {
	if !equalStrings([]string{"a", "b"}, []string{"a", "b"}) {
		t.Fatal("相同的字符串切片被判定为不同")
	}
	if equalStrings([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("长度不同的切片被判定为相同")
	}
	if equalStrings([]string{"a"}, []string{"b"}) {
		t.Fatal("内容不同的切片被判定为相同")
	}
}

func TestExcerpt(t *testing.T) {
	if got := excerpt([]byte("  short  ")); got != "short" {
		t.Fatalf("excerpt(short) = %q", got)
	}
	long := strings.Repeat("x", 500)
	got := excerpt([]byte(long))
	if !strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) != 401 {
		t.Fatalf("excerpt(long) 长度 = %d", utf8.RuneCountInString(got))
	}
}

func TestClearRenderedProfile(t *testing.T) {
	dataDir := t.TempDir()
	profilePath := datapaths.ServiceProfileFile(dataDir)
	if err := os.WriteFile(profilePath, []byte("{\"key\":\"demo\"}\n"), 0o644); err != nil {
		t.Fatalf("写入画像失败：%v", err)
	}
	if err := clearRenderedProfile(dataDir); err != nil {
		t.Fatalf("clearRenderedProfile() 失败：%v", err)
	}
	if _, err := os.Stat(profilePath); !os.IsNotExist(err) {
		t.Fatal("期望渲染画像已被移除")
	}

	unexpected := filepath.Join(dataDir, "keep.txt")
	if err := os.WriteFile(unexpected, []byte("keep\n"), 0o644); err != nil {
		t.Fatalf("写入非预期文件失败：%v", err)
	}
	if err := clearRenderedProfile(dataDir); err == nil {
		t.Fatal("期望存在非预期内容时返回错误")
	}
	if _, err := os.Stat(unexpected); err != nil {
		t.Fatalf("非预期文件不应被自动清理：%v", err)
	}
}

func TestNewAPIClientValidatesPort(t *testing.T) {
	client, err := newAPIClient(instclient.LeaseRecord{Ports: map[string]int{"api": 45678}}, "demo-key")
	if err != nil {
		t.Fatalf("newAPIClient() 失败：%v", err)
	}
	if client.baseURL != "http://127.0.0.1:45678" {
		t.Fatalf("baseURL = %q", client.baseURL)
	}
	if client.key != "demo-key" {
		t.Fatalf("key = %q", client.key)
	}
	if _, err := newAPIClient(instclient.LeaseRecord{Ports: map[string]int{"api": 0}}, "demo-key"); err == nil {
		t.Fatal("期望非法端口返回错误")
	}
	if _, err := newAPIClient(instclient.LeaseRecord{}, "demo-key"); err == nil {
		t.Fatal("期望缺少 api 端口返回错误")
	}
}
