package engine

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

const (
	defaultPresetName = "minimal"
	baseTopicName     = "base"
)

// Registry 是主题与预设的可插拔注册表。
// 注册动作只应发生在包初始化阶段：名称冲突、分类非法等编程错误会直接 panic，
// 便于在启动时立即暴露，而不是带病运行。
type Registry struct {
	mu      sync.RWMutex
	topics  map[string]Topic
	presets map[string]Preset
}

// NewRegistry 创建一份空注册表。
func NewRegistry() *Registry {
	return &Registry{
		topics:  make(map[string]Topic),
		presets: make(map[string]Preset),
	}
}

// RegisterTopic 注册一个主题；名称重复或分类非法时 panic。
func (r *Registry) RegisterTopic(topic Topic) {
	if topic == nil {
		panic("eucli-testdata: 不能注册 nil 主题")
	}
	name := strings.TrimSpace(topic.Name())
	if name == "" {
		panic("eucli-testdata: 主题名称不能为空")
	}
	if !validCategory(topic.Category()) {
		panic(fmt.Sprintf("eucli-testdata: 主题 %q 的分类 %q 非法", name, topic.Category()))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.topics[name]; exists {
		panic(fmt.Sprintf("eucli-testdata: 主题 %q 重复注册", name))
	}
	r.topics[name] = topic
}

// RegisterPreset 注册一个预设；名称重复或主题名为空时 panic。
func (r *Registry) RegisterPreset(preset Preset) {
	name := strings.TrimSpace(preset.Name)
	if name == "" {
		panic("eucli-testdata: 预设名称不能为空")
	}
	preset.Name = name
	preset.Topics = normalizeNames(preset.Topics)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.presets[name]; exists {
		panic(fmt.Sprintf("eucli-testdata: 预设 %q 重复注册", name))
	}
	r.presets[name] = preset
}

// ListTopics 按名称排序返回全部已注册主题。
func (r *Registry) ListTopics() []Topic {
	r.mu.RLock()
	defer r.mu.RUnlock()
	topics := make([]Topic, 0, len(r.topics))
	for _, topic := range r.topics {
		topics = append(topics, topic)
	}
	sort.Slice(topics, func(left int, right int) bool {
		return topics[left].Name() < topics[right].Name()
	})
	return topics
}

// ListPresets 按名称排序返回全部已注册预设。
func (r *Registry) ListPresets() []Preset {
	r.mu.RLock()
	defer r.mu.RUnlock()
	presets := make([]Preset, 0, len(r.presets))
	for _, preset := range r.presets {
		presets = append(presets, preset)
	}
	sort.Slice(presets, func(left int, right int) bool {
		return presets[left].Name < presets[right].Name
	})
	return presets
}

// ResolvePlan 把请求解析为确定性的执行计划：
//   - 预设与显式主题按“先预设、后显式”的顺序去重合并；
//   - 常规主题自动在最前面插入 base 基底；
//   - 原始落盘主题不允许与常规当前态主题混跑，且不插入 base。
func (r *Registry) ResolvePlan(request GenerateRequest) ([]Topic, error) {
	names, err := r.requestedTopicNames(request)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	standalone := make([]Topic, 0, len(names))
	regularNames := make([]string, 0, len(names))
	for _, name := range names {
		topic, ok := r.topics[name]
		if !ok {
			return nil, fmt.Errorf("未知主题 %q；请使用 list 查看可用主题", name)
		}
		if topic.StandaloneRaw() {
			standalone = append(standalone, topic)
			continue
		}
		regularNames = append(regularNames, name)
	}
	if len(standalone) > 0 {
		if len(regularNames) > 0 {
			return nil, fmt.Errorf(
				"原始落盘主题（%s）不可与常规当前态主题（%s）混跑：前者直接写出历史/异常磁盘结构，后者依赖常规数据布局",
				strings.Join(topicNames(standalone), "、"), strings.Join(regularNames, "、"),
			)
		}
		return standalone, nil
	}
	base, ok := r.topics[baseTopicName]
	if !ok {
		return nil, errors.New("必备基底主题 base 未注册")
	}
	plan := make([]Topic, 0, len(regularNames)+1)
	plan = append(plan, base)
	for _, name := range regularNames {
		if name == baseTopicName {
			continue
		}
		plan = append(plan, r.topics[name])
	}
	return plan, nil
}

func (r *Registry) requestedTopicNames(request GenerateRequest) ([]string, error) {
	presetName := strings.TrimSpace(request.Preset)
	explicit := normalizeNames(request.Topics)
	if presetName == "" && len(explicit) == 0 {
		presetName = defaultPresetName
	}
	names := make([]string, 0, len(explicit))
	seen := make(map[string]struct{}, len(explicit))
	if presetName != "" {
		r.mu.RLock()
		preset, ok := r.presets[presetName]
		r.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("未知预设 %q；请使用 list 查看可用预设", presetName)
		}
		names = appendUniqueNames(names, seen, preset.Topics)
	}
	return appendUniqueNames(names, seen, explicit), nil
}

func appendUniqueNames(dst []string, seen map[string]struct{}, names []string) []string {
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		dst = append(dst, name)
	}
	return dst
}

func normalizeNames(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

func validCategory(category TopicCategory) bool {
	switch category {
	case CategoryBase, CategoryCurated, CategorySynthetic, CategoryCustom, CategoryLegacy:
		return true
	default:
		return false
	}
}

func topicNames(topics []Topic) []string {
	names := make([]string, 0, len(topics))
	for _, topic := range topics {
		names = append(names, topic.Name())
	}
	return names
}

// DefaultRegistry 是全局默认注册表。
// 各主题子包在 init 中通过 RegisterTopic 注册自身，main.go 以 blank import 引入。
var DefaultRegistry = newDefaultRegistry()

// RegisterTopic 向全局默认注册表注册主题。
func RegisterTopic(topic Topic) {
	DefaultRegistry.RegisterTopic(topic)
}

// RegisterPreset 向全局默认注册表注册预设。
func RegisterPreset(preset Preset) {
	DefaultRegistry.RegisterPreset(preset)
}

func newDefaultRegistry() *Registry {
	registry := NewRegistry()
	registry.RegisterPreset(Preset{
		Name:        defaultPresetName,
		Description: "仅铺必备基底，保证最小可启动态",
		Topics:      nil,
	})
	return registry
}
