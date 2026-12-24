package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"devtools/eucli-testdata/engine"
)

// expectedPresets 是 list --json 必须完整列出的 6 套自由叠层封装。
var expectedPresets = map[string][]string{
	"minimal":     {},
	presetDevRich: {"catalog", "rich-render", "prompts-and-knowledge"},
	presetStress:  {"catalog", "bulk-sessions"},
	presetStudioShowcase: {
		"catalog", "rich-render", "bulk-sessions", "prompts-and-knowledge",
	},
	presetProviderPluginsReady: {"catalog", "provider-plugins"},
	presetMigrationHeavyV130:   {"legacy-v130-heavy"},
}

// expectedTopics 是 list --json 必须完整列出的 10 颗主题（基底 + 9 颗主题原子）。
var expectedTopics = []string{
	"base",
	"bulk-sessions",
	"catalog",
	"custom-inject",
	"legacy-migration",
	"legacy-v130-heavy",
	"prompts-and-knowledge",
	"provider-plugins",
	"rich-render",
	"unrelated-blobs",
}

func TestListCatalogCoversAllPresetsAndTopics(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := run([]string{"list", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list --json 退出码 = %d，stderr = %q", code, stderr.String())
	}
	var catalog catalogResult
	if err := json.Unmarshal(stdout.Bytes(), &catalog); err != nil {
		t.Fatalf("解析 list --json 失败：%v", err)
	}
	if !catalog.OK {
		t.Fatal("list --json 的 ok 不为 true")
	}

	presetNames := make([]string, 0, len(catalog.Presets))
	for _, preset := range catalog.Presets {
		presetNames = append(presetNames, preset.Name)
		if preset.Description == "" {
			t.Fatalf("预设 %q 缺少简介", preset.Name)
		}
		want, known := expectedPresets[preset.Name]
		if !known {
			t.Fatalf("出现未预期的预设 %q", preset.Name)
		}
		if !reflect.DeepEqual(preset.Topics, want) {
			t.Fatalf("预设 %q 的主题 = %v，期望 %v", preset.Name, preset.Topics, want)
		}
	}
	if len(presetNames) != len(expectedPresets) {
		t.Fatalf("预设数量 = %d，期望 %d：%v", len(presetNames), len(expectedPresets), presetNames)
	}

	topicNames := make([]string, 0, len(catalog.Topics))
	for _, topic := range catalog.Topics {
		topicNames = append(topicNames, topic.Name)
	}
	if !reflect.DeepEqual(topicNames, expectedTopics) {
		t.Fatalf("主题清单 = %v，期望 %v", topicNames, expectedTopics)
	}
}

func TestPresetPlansResolveTopics(t *testing.T) {
	cases := []struct {
		preset string
		want   []string
	}{
		{"minimal", []string{"base"}},
		{presetDevRich, []string{"base", "catalog", "rich-render", "prompts-and-knowledge"}},
		{presetStress, []string{"base", "catalog", "bulk-sessions"}},
		{presetStudioShowcase, []string{
			"base", "catalog", "rich-render", "bulk-sessions", "prompts-and-knowledge",
		}},
		{presetProviderPluginsReady, []string{"base", "catalog", "provider-plugins"}},
		{presetMigrationHeavyV130, []string{"legacy-v130-heavy"}},
	}
	for _, testCase := range cases {
		plan, err := engine.DefaultRegistry.ResolvePlan(engine.GenerateRequest{Preset: testCase.preset})
		if err != nil {
			t.Fatalf("预设 %q 解析失败：%v", testCase.preset, err)
		}
		if got := topicNamesOf(plan); !reflect.DeepEqual(got, testCase.want) {
			t.Fatalf("预设 %q 执行计划 = %v，期望 %v", testCase.preset, got, testCase.want)
		}
	}
}

func TestPresetAndExplicitTopicsUnionDeduplicates(t *testing.T) {
	plan, err := engine.DefaultRegistry.ResolvePlan(engine.GenerateRequest{
		Preset: presetDevRich,
		Topics: []string{"catalog", "custom-inject"},
	})
	if err != nil {
		t.Fatalf("叠加解析失败：%v", err)
	}
	want := []string{"base", "catalog", "rich-render", "prompts-and-knowledge", "custom-inject"}
	if got := topicNamesOf(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("叠加执行计划 = %v，期望 %v", got, want)
	}
}

// topicNamesOf 按执行顺序返回计划内的主题名。
func topicNamesOf(plan []engine.Topic) []string {
	names := make([]string, 0, len(plan))
	for _, topic := range plan {
		names = append(names, topic.Name())
	}
	return names
}
