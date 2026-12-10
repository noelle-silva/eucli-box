package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type fakeTopic struct {
	name       string
	category   TopicCategory
	standalone bool
}

func (fake *fakeTopic) Name() string {
	return fake.name
}

func (fake *fakeTopic) Category() TopicCategory {
	return fake.category
}

func (fake *fakeTopic) Description() string {
	return "fake topic"
}

func (fake *fakeTopic) StandaloneRaw() bool {
	return fake.standalone
}

func (fake *fakeTopic) Generate(context.Context, *BatchContext) (TopicReport, error) {
	return TopicReport{}, nil
}

func newFakeRegistry(topics ...*fakeTopic) *Registry {
	registry := NewRegistry()
	for _, topic := range topics {
		registry.RegisterTopic(topic)
	}
	return registry
}

func planNames(plan []Topic) []string {
	names := make([]string, 0, len(plan))
	for _, topic := range plan {
		names = append(names, topic.Name())
	}
	return names
}

func TestResolvePlanPrependsBase(t *testing.T) {
	registry := newFakeRegistry(
		&fakeTopic{name: "base", category: CategoryBase},
		&fakeTopic{name: "demo", category: CategorySynthetic},
	)
	plan, err := registry.ResolvePlan(GenerateRequest{Topics: []string{"demo"}})
	if err != nil {
		t.Fatalf("ResolvePlan() error = %v", err)
	}
	if got, want := planNames(plan), []string{"base", "demo"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}
}

func TestResolvePlanUsesPresetAndDeduplicates(t *testing.T) {
	registry := newFakeRegistry(
		&fakeTopic{name: "base", category: CategoryBase},
		&fakeTopic{name: "demo", category: CategoryCurated},
		&fakeTopic{name: "extra", category: CategoryCustom},
	)
	registry.RegisterPreset(Preset{Name: "demo", Topics: []string{"demo", "base"}})
	plan, err := registry.ResolvePlan(GenerateRequest{Preset: "demo", Topics: []string{"extra", "demo"}})
	if err != nil {
		t.Fatalf("ResolvePlan() error = %v", err)
	}
	if got, want := planNames(plan), []string{"base", "demo", "extra"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}
}

func TestResolvePlanMinimalPresetFallsBackToBase(t *testing.T) {
	registry := newFakeRegistry(&fakeTopic{name: "base", category: CategoryBase})
	registry.RegisterPreset(Preset{Name: "minimal", Description: "minimal", Topics: nil})
	plan, err := registry.ResolvePlan(GenerateRequest{Preset: "minimal"})
	if err != nil {
		t.Fatalf("ResolvePlan() error = %v", err)
	}
	if got, want := planNames(plan), []string{"base"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}
}

func TestResolvePlanStandaloneSkipsBase(t *testing.T) {
	registry := newFakeRegistry(
		&fakeTopic{name: "base", category: CategoryBase},
		&fakeTopic{name: "legacy-raw", category: CategoryLegacy, standalone: true},
	)
	plan, err := registry.ResolvePlan(GenerateRequest{Topics: []string{"legacy-raw"}})
	if err != nil {
		t.Fatalf("ResolvePlan() error = %v", err)
	}
	if got, want := planNames(plan), []string{"legacy-raw"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}
}

func TestResolvePlanRejectsMixedStandalone(t *testing.T) {
	registry := newFakeRegistry(
		&fakeTopic{name: "base", category: CategoryBase},
		&fakeTopic{name: "demo", category: CategorySynthetic},
		&fakeTopic{name: "legacy-raw", category: CategoryLegacy, standalone: true},
	)
	_, err := registry.ResolvePlan(GenerateRequest{Topics: []string{"demo", "legacy-raw"}})
	if err == nil {
		t.Fatal("ResolvePlan() 期望错误，实际为 nil")
	}
	if !strings.Contains(err.Error(), "混跑") {
		t.Fatalf("error = %v, want 混跑", err)
	}
}

func TestResolvePlanRejectsUnknownTopicAndPreset(t *testing.T) {
	registry := newFakeRegistry(&fakeTopic{name: "base", category: CategoryBase})
	registry.RegisterPreset(Preset{Name: "minimal"})
	if _, err := registry.ResolvePlan(GenerateRequest{Topics: []string{"missing"}}); err == nil {
		t.Fatal("未知主题期望错误")
	}
	if _, err := registry.ResolvePlan(GenerateRequest{Preset: "missing"}); err == nil {
		t.Fatal("未知预设期望错误")
	}
}

func TestRegisterTopicRejectsDuplicate(t *testing.T) {
	registry := newFakeRegistry(&fakeTopic{name: "base", category: CategoryBase})
	defer func() {
		if recover() == nil {
			t.Fatal("重复注册主题期望 panic")
		}
	}()
	registry.RegisterTopic(&fakeTopic{name: "base", category: CategoryBase})
}

func TestDefaultRegistryContainsMinimalPreset(t *testing.T) {
	presets := DefaultRegistry.ListPresets()
	for _, preset := range presets {
		if preset.Name == "minimal" {
			if preset.Description == "" {
				t.Fatal("minimal 预设缺少简介")
			}
			return
		}
	}
	t.Fatal("默认注册表缺少 minimal 预设")
}
