package engine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ValidateScenarioFile 校验场景配置文件（Schema v1）的全部结构与约束。
func ValidateScenarioFile(file ScenarioFile) error {
	if file.SchemaVersion != SchemaVersion {
		return fmt.Errorf("不支持的场景配置版本 %d：当前仅支持版本 %d", file.SchemaVersion, SchemaVersion)
	}
	if err := validateModels(file.Models); err != nil {
		return err
	}
	return validateScenarios(file.Scenarios)
}

// LoadFileBytes 使用严格模式解码并校验场景配置：未知字段、多余内容与非法结构一律拒绝。
func LoadFileBytes(data []byte) (ScenarioFile, error) {
	var file ScenarioFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return ScenarioFile{}, fmt.Errorf("解析场景配置失败：%w", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return ScenarioFile{}, fmt.Errorf("场景配置存在多余内容：%w", err)
		}
		return ScenarioFile{}, errors.New("场景配置存在多余内容")
	}
	if err := ValidateScenarioFile(file); err != nil {
		return ScenarioFile{}, err
	}
	return file, nil
}

// LoadFile 读取单个场景 JSON 文件并解码校验。
func LoadFile(path string) (ScenarioFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ScenarioFile{}, fmt.Errorf("读取场景配置 %s 失败：%w", path, err)
	}
	file, err := LoadFileBytes(data)
	if err != nil {
		return ScenarioFile{}, fmt.Errorf("场景配置 %s 校验失败：%w", path, err)
	}
	return file, nil
}

// LoadDir 按文件名词典序加载目录下所有 .json 文件，忽略子目录与非 .json 文件。
func LoadDir(dir string) ([]ScenarioFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取场景目录 %s 失败：%w", dir, err)
	}
	files := make([]ScenarioFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		file, err := LoadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, nil
}

// Merge 合并内置模型/场景与外部挂载的场景文件。
// 模型与场景均按 ID 后者覆盖前者；同优先级场景保持外挂规则排在内置规则之前。
func Merge(baseModels []ModelSpec, baseScenarios []Scenario, extras []ScenarioFile) ([]ModelSpec, []Scenario, error) {
	if err := validateExtras(extras); err != nil {
		return nil, nil, err
	}
	return mergeModelSpecs(baseModels, extras), mergeScenarios(baseScenarios, extras), nil
}

// SplitRunes 按 UTF-8 rune 安全切分文本，避免把中文或 Emoji 劈成乱码。
func SplitRunes(text string, chunkSize int) []string {
	if text == "" {
		return nil
	}
	if chunkSize <= 0 {
		chunkSize = 12
	}
	runes := []rune(text)
	chunks := make([]string, 0, (len(runes)+chunkSize-1)/chunkSize)
	for start := 0; start < len(runes); start += chunkSize {
		end := start + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		chunks = append(chunks, string(runes[start:end]))
	}
	return chunks
}

func validateExtras(extras []ScenarioFile) error {
	for index, extra := range extras {
		if err := validateModels(extra.Models); err != nil {
			return fmt.Errorf("外部场景文件 %d 模型配置非法：%w", index, err)
		}
		for scenarioIndex, scenario := range extra.Scenarios {
			if err := validateScenario(scenario); err != nil {
				return fmt.Errorf("外部场景文件 %d 场景 %d 非法：%w", index, scenarioIndex, err)
			}
		}
	}
	return nil
}

func validateModels(models []ModelSpec) error {
	for index, model := range models {
		if model.ID == "" {
			return fmt.Errorf("models[%d] 缺少 id", index)
		}
		for _, protocol := range model.Protocols {
			if !isValidProtocol(protocol) {
				return fmt.Errorf("模型 %q 声明了非法协议 %q", model.ID, protocol)
			}
		}
	}
	return nil
}

func validateScenarios(scenarios []Scenario) error {
	seen := make(map[string]struct{}, len(scenarios))
	for index, scenario := range scenarios {
		if err := validateScenario(scenario); err != nil {
			return fmt.Errorf("scenarios[%d]: %w", index, err)
		}
		if _, duplicated := seen[scenario.ID]; duplicated {
			return fmt.Errorf("场景 ID %q 重复", scenario.ID)
		}
		seen[scenario.ID] = struct{}{}
	}
	return nil
}

func validateScenario(scenario Scenario) error {
	if scenario.ID == "" {
		return errors.New("缺少 id")
	}
	hasReply := scenario.Reply != nil
	hasSteps := len(scenario.Steps) > 0
	if hasReply == hasSteps {
		return errors.New("reply 与 steps 必须且只能配置一个")
	}
	if err := validateMatchRule(scenario.Match); err != nil {
		return err
	}
	if scenario.Reply != nil {
		if err := validateTurnPlan(*scenario.Reply); err != nil {
			return fmt.Errorf("reply: %w", err)
		}
	}
	for index := range scenario.Steps {
		if err := validateTurnPlan(scenario.Steps[index]); err != nil {
			return fmt.Errorf("steps[%d]: %w", index, err)
		}
	}
	return nil
}

func validateMatchRule(rule MatchRule) error {
	if rule.Scope != "" && rule.Scope != MatchScopeLastUser && rule.Scope != MatchScopeAnyUser {
		return fmt.Errorf("非法 scope %q", rule.Scope)
	}
	if rule.Regex != "" {
		if _, err := regexp.Compile(rule.Regex); err != nil {
			return fmt.Errorf("非法 regex %q：%w", rule.Regex, err)
		}
	}
	for _, protocol := range rule.Protocols {
		if !isValidProtocol(protocol) {
			return fmt.Errorf("match 声明了非法协议 %q", protocol)
		}
	}
	if !rule.Fallback && !rule.hasFilter() {
		return errors.New("非 fallback 场景必须至少声明一个过滤条件")
	}
	return nil
}

func (rule MatchRule) hasFilter() bool {
	return len(rule.Triggers) > 0 || rule.Regex != "" || len(rule.Models) > 0 ||
		len(rule.Protocols) > 0 || rule.HasTools != nil
}

func validateTurnPlan(plan TurnPlan) error {
	if plan.RepeatCount < 0 {
		return errors.New("repeatCount 不能为负数")
	}
	stream := plan.Stream
	if stream.InitialDelayMs < 0 || stream.ChunkSize < 0 || stream.ChunkDelayMs < 0 ||
		stream.ToolArgChunkSize < 0 || stream.HangAfterChunks < 0 {
		return errors.New("stream 中的延迟与分片参数不能为负数")
	}
	if plan.Usage != nil {
		if plan.Usage.InputTokens < 0 || plan.Usage.OutputTokens < 0 || plan.Usage.CachedTokens < 0 {
			return errors.New("usage 中的 token 数量不能为负数")
		}
	}
	for index, call := range plan.ToolCalls {
		if err := validateToolCallPlan(call); err != nil {
			return fmt.Errorf("toolCalls[%d]: %w", index, err)
		}
	}
	if plan.Fault != nil && !isValidFaultMode(plan.Fault.Mode) {
		return fmt.Errorf("非法 fault.mode %q", plan.Fault.Mode)
	}
	return nil
}

func validateToolCallPlan(plan ToolCallPlan) error {
	if plan.Name == "" {
		return errors.New("name 不能为空")
	}
	if strings.HasPrefix(plan.Name, "$") {
		if err := validateDynamicToolName(plan.Name); err != nil {
			return err
		}
	}
	if len(plan.Arguments) == 0 {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(plan.Arguments, &object); err != nil {
		return fmt.Errorf("arguments 必须是合法 JSON 对象：%w", err)
	}
	if object == nil {
		return errors.New("arguments 必须是 JSON 对象")
	}
	return nil
}

func validateDynamicToolName(name string) error {
	if name == "$first_tool" {
		return nil
	}
	if !strings.HasPrefix(name, "$tool:") {
		return fmt.Errorf("非法动态工具名 %q：仅支持 $first_tool 或 $tool:<N>", name)
	}
	if _, ok := parseToolIndex(strings.TrimPrefix(name, "$tool:")); !ok {
		return fmt.Errorf("非法动态工具名 %q：$tool:<N> 中的 N 必须是非负整数", name)
	}
	return nil
}

func isValidProtocol(protocol string) bool {
	return protocol == ProtocolOpenAI || protocol == ProtocolAnthropic
}

func isValidFaultMode(mode string) bool {
	switch mode {
	case FaultNone, FaultHTTPError, FaultMidStreamError, FaultMidStreamDrop, FaultHangBeforeHeaders:
		return true
	default:
		return false
	}
}

func mergeModelSpecs(base []ModelSpec, extras []ScenarioFile) []ModelSpec {
	models := make([]ModelSpec, 0, len(base))
	positions := make(map[string]int, len(base))
	add := func(spec ModelSpec) {
		if position, exists := positions[spec.ID]; exists {
			models[position] = spec
			return
		}
		positions[spec.ID] = len(models)
		models = append(models, spec)
	}
	for _, spec := range base {
		add(spec)
	}
	for _, extra := range extras {
		for _, spec := range extra.Models {
			add(spec)
		}
	}
	return models
}

type mergedScenario struct {
	scenario Scenario
	external bool
}

func mergeScenarios(base []Scenario, extras []ScenarioFile) []Scenario {
	items := make([]mergedScenario, 0, len(base))
	positions := make(map[string]int, len(base))
	add := func(scenario Scenario, external bool) {
		if position, exists := positions[scenario.ID]; exists {
			items[position] = mergedScenario{scenario: scenario, external: external}
			return
		}
		positions[scenario.ID] = len(items)
		items = append(items, mergedScenario{scenario: scenario, external: external})
	}
	for _, scenario := range base {
		add(scenario, false)
	}
	for _, extra := range extras {
		for _, scenario := range extra.Scenarios {
			add(scenario, true)
		}
	}
	slices.SortStableFunc(items, func(left, right mergedScenario) int {
		if left.scenario.Priority != right.scenario.Priority {
			return cmp.Compare(right.scenario.Priority, left.scenario.Priority)
		}
		if left.external != right.external {
			if left.external {
				return -1
			}
			return 1
		}
		return 0
	})
	scenarios := make([]Scenario, len(items))
	for index, item := range items {
		scenarios[index] = item.scenario
	}
	return scenarios
}
