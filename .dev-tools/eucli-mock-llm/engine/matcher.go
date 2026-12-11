package engine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrNoScenarioMatched 表示请求没有命中任何场景。
var ErrNoScenarioMatched = errors.New("没有匹配的场景")

// Engine 是协议无关的仿真模型上游核心引擎，可安全并发调用 Resolve。
type Engine struct {
	models    []ModelSpec
	scenarios []compiledScenario
}

type compiledScenario struct {
	scenario Scenario
	regex    *regexp.Regexp
}

// New 校验全部模型与场景（包括编译正则），并按有效优先级构建引擎实例。
func New(models []ModelSpec, scenarios []Scenario) (*Engine, error) {
	if err := validateModels(models); err != nil {
		return nil, fmt.Errorf("模型配置校验失败：%w", err)
	}
	compiled := make([]compiledScenario, 0, len(scenarios))
	seen := make(map[string]struct{}, len(scenarios))
	for index := range scenarios {
		scenario := scenarios[index]
		if err := validateScenario(scenario); err != nil {
			return nil, fmt.Errorf("场景配置校验失败（索引 %d）：%w", index, err)
		}
		if _, duplicated := seen[scenario.ID]; duplicated {
			return nil, fmt.Errorf("场景 ID %q 重复", scenario.ID)
		}
		seen[scenario.ID] = struct{}{}
		compiledRegex, err := compileOptionalRegex(scenario.Match.Regex)
		if err != nil {
			return nil, fmt.Errorf("场景 %q 正则编译失败：%w", scenario.ID, err)
		}
		compiled = append(compiled, compiledScenario{scenario: scenario, regex: compiledRegex})
	}
	slices.SortStableFunc(compiled, func(left, right compiledScenario) int {
		return cmp.Compare(right.scenario.Priority, left.scenario.Priority)
	})
	return &Engine{models: cloneModelSpecs(models), scenarios: compiled}, nil
}

// Models 返回支持指定协议的模型列表；protocol 为空时返回全部模型。
func (engine *Engine) Models(protocol string) []ModelSpec {
	if protocol == "" {
		return cloneModelSpecs(engine.models)
	}
	models := make([]ModelSpec, 0, len(engine.models))
	for _, model := range engine.models {
		if matchesProtocolList(model.Protocols, protocol) {
			models = append(models, cloneModelSpec(model))
		}
	}
	return models
}

// Scenarios 返回按有效优先级排序的场景元数据列表。
func (engine *Engine) Scenarios() []ScenarioSummary {
	summaries := make([]ScenarioSummary, 0, len(engine.scenarios))
	for _, compiled := range engine.scenarios {
		scenario := compiled.scenario
		summaries = append(summaries, ScenarioSummary{
			ID:          scenario.ID,
			Name:        scenario.Name,
			Description: scenario.Description,
			Priority:    scenario.Priority,
			Triggers:    append([]string(nil), scenario.Match.Triggers...),
			Regex:       scenario.Match.Regex,
			Models:      append([]string(nil), scenario.Match.Models...),
			Protocols:   append([]string(nil), scenario.Match.Protocols...),
			StepCount:   scenarioStepCount(scenario),
			Fallback:    scenario.Match.Fallback,
		})
	}
	return summaries
}

// Resolve 按请求上下文匹配场景并展开当前轮次的响应计划。
func (engine *Engine) Resolve(req Request) (ResolvedTurn, error) {
	conversation := analyzeConversation(req.Messages)
	matched, found := engine.matchScenario(req, conversation)
	if !found {
		return ResolvedTurn{}, fmt.Errorf("%w：协议 %q，模型 %q", ErrNoScenarioMatched, req.Protocol, req.Model)
	}
	plan := selectTurnPlan(matched.scenario, conversation.toolRound)
	return buildResolvedTurn(matched.scenario, plan, req, conversation)
}

type conversationContext struct {
	prompt      string
	anyUserText string
	toolRound   int
	toolResults []IncomingToolResult
	imageCount  int
}

func analyzeConversation(messages []Message) conversationContext {
	anchor := findTriggerAnchor(messages)
	toolRound, toolResults := collectToolProgress(messages, anchor)
	return conversationContext{
		prompt:      findPrompt(messages),
		anyUserText: joinUserText(messages),
		toolRound:   toolRound,
		toolResults: toolResults,
		imageCount:  countImages(messages),
	}
}

func findPrompt(messages []Message) string {
	for index := len(messages) - 1; index >= 0; index-- {
		if isRealUserMessage(messages[index]) {
			return messages[index].Text
		}
	}
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == roleUser && messages[index].Text != "" {
			return messages[index].Text
		}
	}
	return ""
}

func findTriggerAnchor(messages []Message) int {
	for index := len(messages) - 1; index >= 0; index-- {
		if isRealUserMessage(messages[index]) {
			return index
		}
	}
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == roleUser && messages[index].Text != "" {
			return index
		}
	}
	return -1
}

func isRealUserMessage(message Message) bool {
	return message.Role == roleUser && len(message.ToolResults) == 0
}

// collectToolProgress 统计触发用户消息之后的工具回合数，并按时间顺序收集工具结果。
func collectToolProgress(messages []Message, anchor int) (int, []IncomingToolResult) {
	toolRound := 0
	inToolRun := false
	var results []IncomingToolResult
	for index := anchor + 1; index < len(messages); index++ {
		message := messages[index]
		if message.Role == roleTool {
			if !inToolRun {
				toolRound++
				inToolRun = true
			}
		} else {
			inToolRun = false
		}
		if message.Role == roleUser && len(message.ToolResults) > 0 {
			toolRound++
		}
		results = append(results, message.ToolResults...)
	}
	return toolRound, results
}

func joinUserText(messages []Message) string {
	texts := make([]string, 0, len(messages))
	for _, message := range messages {
		if isRealUserMessage(message) {
			texts = append(texts, message.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func countImages(messages []Message) int {
	total := 0
	for _, message := range messages {
		total += message.ImageCount
	}
	return total
}

func (engine *Engine) matchScenario(req Request, conversation conversationContext) (*compiledScenario, bool) {
	for index := range engine.scenarios {
		candidate := &engine.scenarios[index]
		if scenarioMatchesRequest(candidate, req, conversation) {
			return candidate, true
		}
	}
	return nil, false
}

func scenarioMatchesRequest(candidate *compiledScenario, req Request, conversation conversationContext) bool {
	rule := candidate.scenario.Match
	if !matchesProtocolList(rule.Protocols, req.Protocol) {
		return false
	}
	if !matchesModelList(rule.Models, req.Model) {
		return false
	}
	if rule.HasTools != nil && (len(req.Tools) > 0) != *rule.HasTools {
		return false
	}
	if rule.Fallback {
		return true
	}
	text := conversation.prompt
	if rule.Scope == MatchScopeAnyUser {
		text = conversation.anyUserText
	}
	return candidate.matchesText(text)
}

func (candidate *compiledScenario) matchesText(text string) bool {
	rule := candidate.scenario.Match
	if len(rule.Triggers) == 0 && candidate.regex == nil {
		return true
	}
	lowerText := strings.ToLower(text)
	for _, trigger := range rule.Triggers {
		if strings.Contains(lowerText, strings.ToLower(trigger)) {
			return true
		}
	}
	return candidate.regex != nil && candidate.regex.MatchString(text)
}

func matchesProtocolList(protocols []string, protocol string) bool {
	return len(protocols) == 0 || slices.Contains(protocols, protocol)
}

func matchesModelList(patterns []string, model string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if strings.HasSuffix(pattern, "*") {
			if strings.HasPrefix(model, strings.TrimSuffix(pattern, "*")) {
				return true
			}
			continue
		}
		if pattern == model {
			return true
		}
	}
	return false
}

func scenarioStepCount(scenario Scenario) int {
	if scenario.Reply != nil {
		return 1
	}
	return len(scenario.Steps)
}

func selectTurnPlan(scenario Scenario, toolRound int) TurnPlan {
	if scenario.Reply != nil {
		return *scenario.Reply
	}
	if toolRound < len(scenario.Steps) {
		return scenario.Steps[toolRound]
	}
	return scenario.Steps[len(scenario.Steps)-1]
}

func buildResolvedTurn(scenario Scenario, plan TurnPlan, req Request, conversation conversationContext) (ResolvedTurn, error) {
	replacer := newTemplateReplacer(req, conversation)
	content := replacer.Replace(plan.Content)
	if plan.RepeatCount > 0 && plan.RepeatText != "" {
		content += strings.Repeat(plan.RepeatText, plan.RepeatCount)
	}
	reasoning := replacer.Replace(plan.Reasoning)
	toolCalls, err := resolveToolCalls(plan.ToolCalls, req, conversation.toolRound)
	if err != nil {
		return ResolvedTurn{}, fmt.Errorf("场景 %q 工具调用解析失败：%w", scenario.ID, err)
	}
	return ResolvedTurn{
		ScenarioID:         scenario.ID,
		ScenarioName:       scenario.Name,
		ToolRound:          conversation.toolRound,
		Reasoning:          reasoning,
		ReasoningSignature: plan.ReasoningSignature,
		RedactedThinking:   plan.RedactedThinking,
		Content:            content,
		ToolCalls:          toolCalls,
		FinishReason:       resolveFinishReason(plan.FinishReason, toolCalls),
		Usage:              resolveUsage(plan.Usage, req, reasoning, content, toolCalls),
		Stream:             plan.Stream,
		Fault:              cloneFaultPlan(plan.Fault),
	}, nil
}

func newTemplateReplacer(req Request, conversation conversationContext) *strings.Replacer {
	lastToolResult := ""
	if len(conversation.toolResults) > 0 {
		lastToolResult = conversation.toolResults[len(conversation.toolResults)-1].Content
	}
	return strings.NewReplacer(
		"{{prompt}}", conversation.prompt,
		"{{model}}", req.Model,
		"{{protocol}}", req.Protocol,
		"{{image_count}}", strconv.Itoa(conversation.imageCount),
		"{{tool_result_count}}", strconv.Itoa(len(conversation.toolResults)),
		"{{last_tool_result}}", lastToolResult,
		"{{tool_results}}", formatToolResults(conversation.toolResults),
	)
}

func formatToolResults(results []IncomingToolResult) string {
	if len(results) == 0 {
		return ""
	}
	parts := make([]string, len(results))
	for index, result := range results {
		parts[index] = "[" + result.ToolCallID + "] " + result.Content
	}
	return strings.Join(parts, "; ")
}

func resolveToolCalls(plans []ToolCallPlan, req Request, toolRound int) ([]ResolvedToolCall, error) {
	var calls []ResolvedToolCall
	for index, plan := range plans {
		name, err := resolveToolName(plan, req.Tools)
		if err != nil {
			return nil, err
		}
		arguments, err := compactArguments(plan.Arguments)
		if err != nil {
			return nil, err
		}
		calls = append(calls, ResolvedToolCall{
			ID:        resolveToolCallID(plan.ID, req.Protocol, toolRound, index),
			Name:      name,
			Arguments: arguments,
		})
	}
	return calls, nil
}

func resolveToolName(plan ToolCallPlan, tools []ToolDef) (string, error) {
	name := plan.Name
	if name == "$first_tool" {
		name = "$tool:0"
	}
	if !strings.HasPrefix(name, "$tool:") {
		return name, nil
	}
	index, ok := parseToolIndex(strings.TrimPrefix(name, "$tool:"))
	if !ok {
		return "", fmt.Errorf("非法动态工具名 %q", plan.Name)
	}
	if index < len(tools) {
		return tools[index].Name, nil
	}
	if plan.Fallback != "" {
		return plan.Fallback, nil
	}
	return "", fmt.Errorf("请求未提供第 %d 个工具（共 %d 个）且未配置 fallback 工具名", index, len(tools))
}

func parseToolIndex(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	for _, character := range raw {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	index, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return index, true
}

func resolveToolCallID(explicit, protocol string, toolRound, index int) string {
	if explicit != "" {
		return explicit
	}
	if protocol == ProtocolAnthropic {
		return fmt.Sprintf("toolu_mock_%d_%d", toolRound, index+1)
	}
	return fmt.Sprintf("call_mock_%d_%d", toolRound, index+1)
}

func compactArguments(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "{}", nil
	}
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		return "", fmt.Errorf("arguments 不是合法 JSON：%w", err)
	}
	return buffer.String(), nil
}

func resolveFinishReason(explicit string, toolCalls []ResolvedToolCall) string {
	if explicit != "" {
		return explicit
	}
	if len(toolCalls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func resolveUsage(explicit *UsagePlan, req Request, reasoning, content string, toolCalls []ResolvedToolCall) UsagePlan {
	if explicit != nil {
		return *explicit
	}
	return UsagePlan{
		InputTokens:  estimateInputTokens(req),
		OutputTokens: estimateOutputTokens(reasoning, content, toolCalls),
	}
}

func estimateInputTokens(req Request) int {
	var builder strings.Builder
	builder.WriteString(req.System)
	for _, message := range req.Messages {
		builder.WriteString(message.Text)
		for _, result := range message.ToolResults {
			builder.WriteString(result.Content)
		}
	}
	tokens := estimateTokenCount(builder.String())
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

func estimateOutputTokens(reasoning, content string, toolCalls []ResolvedToolCall) int {
	var builder strings.Builder
	builder.WriteString(reasoning)
	builder.WriteString(content)
	for _, call := range toolCalls {
		builder.WriteString(call.Name)
		builder.WriteString(call.Arguments)
	}
	tokens := estimateTokenCount(builder.String())
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

func estimateTokenCount(text string) int {
	runes := utf8.RuneCountInString(text)
	if runes == 0 {
		return 0
	}
	return (runes + 3) / 4
}

func cloneModelSpecs(models []ModelSpec) []ModelSpec {
	clones := make([]ModelSpec, len(models))
	for index, model := range models {
		clones[index] = cloneModelSpec(model)
	}
	return clones
}

func cloneModelSpec(model ModelSpec) ModelSpec {
	if model.Protocols != nil {
		model.Protocols = append([]string(nil), model.Protocols...)
	}
	return model
}

func cloneFaultPlan(plan *FaultPlan) *FaultPlan {
	if plan == nil {
		return nil
	}
	clone := *plan
	return &clone
}

func compileOptionalRegex(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile(pattern)
}
