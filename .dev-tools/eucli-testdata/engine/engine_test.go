package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
}

func (topic *rawWritingTopic) Generate(_ context.Context, bc *BatchContext) (TopicReport, error) {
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
