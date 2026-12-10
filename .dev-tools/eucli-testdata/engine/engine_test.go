package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type recordingBaseTopic struct {
	fakeTopic
	called bool
}

func (topic *recordingBaseTopic) Generate(context.Context, *BatchContext) (TopicReport, error) {
	topic.called = true
	return TopicReport{Summary: "base"}, nil
}

type rawWritingTopic struct {
	fakeTopic
	fileName string
	received *BatchContext
}

func (topic *rawWritingTopic) Generate(_ context.Context, bc *BatchContext) (TopicReport, error) {
	topic.received = bc
	if err := os.WriteFile(filepath.Join(bc.OutDir, topic.fileName), []byte("{}"), 0o644); err != nil {
		return TopicReport{}, err
	}
	return TopicReport{Summary: "raw", Counts: map[string]int{"files": 1}}, nil
}

func TestGenerateStandaloneSkipsBaseAndInitialization(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	registry := NewRegistry()
	baseTopic := &recordingBaseTopic{fakeTopic: fakeTopic{name: "base", category: CategoryBase}}
	rawTopic := &rawWritingTopic{
		fakeTopic: fakeTopic{name: "legacy", category: CategoryLegacy, standalone: true},
		fileName:  "legacy.json",
	}
	registry.RegisterTopic(baseTopic)
	registry.RegisterTopic(rawTopic)
	outDir := filepath.Join(t.TempDir(), "data")

	result, err := GenerateWithRegistry(context.Background(), registry, GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Topics:   []string{"legacy"},
		Mode:     WriteModeFresh,
	})
	if err != nil {
		t.Fatalf("GenerateWithRegistry() error = %v", err)
	}
	if baseTopic.called {
		t.Fatal("原始落盘主题不应触发 base 基底")
	}
	if got, want := result.Topics, []string{"legacy"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topics = %v, want %v", got, want)
	}
	if result.AccessKey != "" {
		t.Fatal("原始落盘主题不应创建访问 Key")
	}
	if rawTopic.received == nil {
		t.Fatal("原始落盘主题未被调用")
	}
	if rawTopic.received.Storage != nil || rawTopic.received.Access != nil || rawTopic.received.Placeholders != nil {
		t.Fatal("原始落盘主题不应收到当前版本运行时系统")
	}
	if _, err := os.Stat(filepath.Join(outDir, "legacy.json")); err != nil {
		t.Fatalf("原始落盘文件不存在：%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".meta")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("原始落盘主题不应初始化常规数据布局，stat err = %v", err)
	}
	manifest, found, err := ReadManifest(outDir)
	if err != nil {
		t.Fatalf("ReadManifest() error = %v", err)
	}
	if !found {
		t.Fatal("原始落盘批次缺少批次清单")
	}
	if len(manifest.Batches) != 1 {
		t.Fatalf("len(manifest.Batches) = %d", len(manifest.Batches))
	}
	if got, want := manifest.Batches[0].Topics, []string{"legacy"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batch.Topics = %v, want %v", got, want)
	}
}

func TestGenerateStandaloneRejectsAppend(t *testing.T) {
	repoRoot, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot() error = %v", err)
	}
	registry := NewRegistry()
	registry.RegisterTopic(&fakeTopic{name: "base", category: CategoryBase})
	rawTopic := &rawWritingTopic{
		fakeTopic: fakeTopic{name: "legacy", category: CategoryLegacy, standalone: true},
		fileName:  "legacy.json",
	}
	registry.RegisterTopic(rawTopic)
	outDir := filepath.Join(t.TempDir(), "data")

	if _, err := GenerateWithRegistry(context.Background(), registry, GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Topics:   []string{"base"},
		Mode:     WriteModeFresh,
	}); err != nil {
		t.Fatalf("准备既有批次失败：%v", err)
	}

	_, err = GenerateWithRegistry(context.Background(), registry, GenerateRequest{
		OutDir:   outDir,
		RepoRoot: repoRoot,
		Topics:   []string{"legacy"},
		Mode:     WriteModeAppend,
	})
	if err == nil {
		t.Fatal("原始落盘主题在 --append 模式下期望错误，实际为 nil")
	}
	if !strings.Contains(err.Error(), "原始落盘主题") {
		t.Fatalf("error = %v, want 原始落盘主题", err)
	}
	if rawTopic.received != nil {
		t.Fatal("原始落盘主题在 --append 模式下不应被执行")
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "legacy.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("原始落盘文件不应被写出，stat err = %v", statErr)
	}
}
