package agentruntime

import (
	"strings"

	"eucli-box/pkg/types"
)

// modelCallFacts 是一次模型调用需要落到消息上的用量与坐标真值。
// 空值表示上游没给这一项，落账时保持消息原值不动，绝不推算。
type modelCallFacts struct {
	cacheRate          *float64
	contextTokens      *int
	contextTotalTokens *int
	requestModel       *types.RequestModel
}

func modelCallFactsFromResponse(response types.ModelResponse) modelCallFacts {
	return modelCallFacts{
		cacheRate:          response.CacheRate,
		contextTokens:      response.ContextTokens,
		contextTotalTokens: response.ContextTotalTokens,
		requestModel:       response.RequestModel,
	}
}

// applyRunModelFacts 把一个模型响应的全部事实落到本轮消息上：
// 输入侧上下文归属起点用户消息；助手侧耗时、首字、缓存率、上下文与实际模型归属本轮活跃助手消息。
// 若本轮是纯工具调用回合（助手消息在挂载工具部件时才诞生），则整份事实暂存到本轮记录，
// 待助手消息诞生瞬间一次性完整落账，绝不回退覆写上一条历史助手消息。
func applyRunModelFacts(record *runRecord, response types.ModelResponse) {
	if record == nil {
		return
	}
	facts := modelCallFactsFromResponse(response)
	inputApplied := settleInputMessageContext(record, facts.contextTokens)
	message := runFactsTargetMessage(record)
	if message == nil {
		stashed := facts
		record.pendingModelFacts = &stashed
		if inputApplied {
			advanceRunSessionTimestamps(record)
		}
		return
	}
	record.pendingModelFacts = nil
	applied := applyAssistantModelFacts(message, record.modelTiming, facts)
	switch {
	case applied:
		advanceRunFactsMessage(record, message)
	case inputApplied:
		advanceRunSessionTimestamps(record)
	}
}

// applyRunPendingModelFacts 在纯工具回合的新助手消息诞生点承接本轮完整模型事实
// （耗时、首字、缓存率、上下文与实际模型坐标），落账后立即清空暂存，防止串台到下一轮。
func applyRunPendingModelFacts(record *runRecord) {
	if record == nil {
		return
	}
	message := runFactsTargetMessage(record)
	if message == nil {
		return
	}
	facts := modelCallFacts{}
	if record.pendingModelFacts != nil {
		facts = *record.pendingModelFacts
		record.pendingModelFacts = nil
	}
	if applyAssistantModelFacts(message, record.modelTiming, facts) {
		advanceRunFactsMessage(record, message)
	}
}

// resetRunTurnModelFacts 在一轮模型-工具循环收尾时清零本轮计时与暂存事实，
// 确保上一轮的任何模型事实都不可能泄漏到下一轮。
func resetRunTurnModelFacts(record *runRecord) {
	if record == nil {
		return
	}
	record.modelTiming = modelCallTiming{}
	record.pendingModelFacts = nil
}

// applyAssistantModelFacts 将单轮模型调用的耗时、首字与用量坐标统一写入目标助手消息。
func applyAssistantModelFacts(message *types.Message, timing modelCallTiming, facts modelCallFacts) bool {
	applied := applyModelDuration(message, timing)
	if facts.cacheRate != nil {
		rate := *facts.cacheRate
		message.CacheRate = &rate
		applied = true
	}
	if facts.contextTotalTokens != nil {
		tokens := *facts.contextTotalTokens
		message.ContextTokens = &tokens
		applied = true
	}
	if facts.requestModel != nil {
		requestModel := *facts.requestModel
		message.RequestModel = &requestModel
		applied = true
	}
	return applied
}

// settleInputMessageContext 把「发出去的这一刻模型读到的上下文」记在本轮起点用户消息上。
// 仅作用于用户消息且该消息尚无此真值时写入：绝不覆盖助手或工具消息，同一条用户消息后续工具回合不再改写。
func settleInputMessageContext(record *runRecord, tokens *int) bool {
	if tokens == nil {
		return false
	}
	message := runFactsInputMessage(record)
	if message == nil || message.Type != "user" || message.ContextTokens != nil {
		return false
	}
	value := *tokens
	message.ContextTokens = &value
	message.UpdatedAt = nowUTC()
	return true
}

// runFactsInputMessage 返回本轮请求的起点消息：用户消息的上下文规模记在它身上。
func runFactsInputMessage(record *runRecord) *types.Message {
	messageID := strings.TrimSpace(record.inputMessageID)
	if messageID == "" {
		return nil
	}
	index := sessionMessageIndex(record.session.Messages, messageID)
	if index < 0 {
		return nil
	}
	return &record.session.Messages[index]
}

// runFactsTargetMessage 返回本轮模型事实的唯一合法落点：当前活跃助手消息。
// 绝不回退到 record.messageParent（它可能是上一轮的历史助手消息，回退会导致跨轮污染）。
func runFactsTargetMessage(record *runRecord) *types.Message {
	messageID := strings.TrimSpace(record.activeAssistantID)
	if messageID == "" {
		return nil
	}
	index := sessionMessageIndex(record.session.Messages, messageID)
	if index < 0 || record.session.Messages[index].Type != "assistant" {
		return nil
	}
	return &record.session.Messages[index]
}

// applyModelDuration 写入调用总耗时、各输出阶段跨度与首字等待；
// 各事实独立落账：总耗时缺失不影响已经发生的首字，没有时间事实的项保持原值。
func applyModelDuration(message *types.Message, timing modelCallTiming) bool {
	applied := false
	if totalMs := timing.totalMs(); totalMs > 0 {
		message.ModelDurationMs = totalMs
		applyModelPartDurations(message, timing)
		applied = true
	}
	if firstTokenMs := timing.firstTokenMs(); firstTokenMs > 0 {
		message.FirstTokenMs = firstTokenMs
		applied = true
	}
	return applied
}

func applyModelPartDurations(message *types.Message, timing modelCallTiming) {
	reasoningMs := timing.reasoningMs()
	contentMs := timing.contentMs()
	for index := range message.Parts {
		part := &message.Parts[index]
		switch part.Type {
		case "reasoning":
			if reasoningMs > 0 {
				part.DurationMs = reasoningMs
			}
		case "text":
			if contentMs > 0 {
				part.DurationMs = contentMs
			}
		}
	}
}

// advanceRunFactsMessage 在事实写入后推进消息与记录指针，让后续保存与推送拿到这份新事实。
func advanceRunFactsMessage(record *runRecord, message *types.Message) {
	now := nowUTC()
	message.UpdatedAt = now
	record.messageParent = *message
	record.lastMessageID = message.ID
	record.session.UpdatedAt = now
	record.session.LastActive = now
}

// advanceRunSessionTimestamps 推进会话级时间戳，让这次事实写入被当成一次真实变更。
func advanceRunSessionTimestamps(record *runRecord) {
	now := nowUTC()
	record.session.UpdatedAt = now
	record.session.LastActive = now
}
