package agentruntime

import (
	"strings"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

func activeRunAssistant(record *runRecord) (types.Message, bool) {
	messageID := strings.TrimSpace(record.activeAssistantID)
	if messageID == "" {
		return types.Message{}, false
	}
	message, ok := messageByID(record.session.Messages, messageID)
	if !ok || message.Type != "assistant" {
		return types.Message{}, false
	}
	return message, true
}

func setMessageTextPart(message *types.Message, content string, now time.Time) {
	parts := make([]types.MessagePart, 0, len(message.Parts)+1)
	textAdded := false
	if content != "" {
		for _, part := range message.Parts {
			if part.Type != "text" {
				continue
			}
			part.Text = content
			if strings.TrimSpace(part.ID) == "" {
				part.ID = utils.NewID("part")
			}
			if part.CreatedAt.IsZero() {
				part.CreatedAt = now
			}
			part.UpdatedAt = now
			parts = append(parts, part)
			textAdded = true
			break
		}
		if !textAdded {
			parts = append(parts, types.MessagePart{ID: utils.NewID("part"), Type: "text", Text: content, CreatedAt: now, UpdatedAt: now})
		}
	}
	for _, part := range message.Parts {
		if part.Type == "text" {
			continue
		}
		parts = append(parts, part)
	}
	message.Parts = parts
}

func setMessageReasoningPart(message *types.Message, reasoning string, source string, signature string, data string, now time.Time) {
	parts := make([]types.MessagePart, 0, len(message.Parts)+1)
	reasoningAdded := false
	trimmedReasoning := strings.TrimSpace(reasoning)
	trimmedSource := strings.TrimSpace(source)
	trimmedSignature := strings.TrimSpace(signature)
	trimmedData := strings.TrimSpace(data)
	if trimmedReasoning != "" || trimmedSignature != "" || trimmedData != "" {
		for _, part := range message.Parts {
			if part.Type != "reasoning" {
				continue
			}
			part.Text = reasoning
			part.Source = trimmedSource
			part.Signature = trimmedSignature
			part.Data = trimmedData
			if strings.TrimSpace(part.ID) == "" {
				part.ID = utils.NewID("part")
			}
			if part.CreatedAt.IsZero() {
				part.CreatedAt = now
			}
			part.UpdatedAt = now
			parts = append(parts, part)
			reasoningAdded = true
			break
		}
		if !reasoningAdded {
			parts = append(parts, types.MessagePart{ID: utils.NewID("part"), Type: "reasoning", Text: reasoning, Source: trimmedSource, Signature: trimmedSignature, Data: trimmedData, CreatedAt: now, UpdatedAt: now})
		}
	}
	for _, part := range message.Parts {
		if part.Type == "reasoning" {
			continue
		}
		parts = append(parts, part)
	}
	message.Parts = parts
}

func hasToolParts(message types.Message) bool {
	for _, part := range message.Parts {
		if part.Type == "tool" {
			return true
		}
	}
	return false
}

func hasReasoningParts(message types.Message) bool {
	for _, part := range message.Parts {
		if part.Type == "reasoning" && (strings.TrimSpace(part.Text) != "" || strings.TrimSpace(part.Signature) != "" || strings.TrimSpace(part.Data) != "") {
			return true
		}
	}
	return false
}

// settleRunUnfinishedToolParts 把本轮助手消息上尚未落定的工具部件统一收口。
// 运行结束时不允许把工具留在未决状态：未完成的工具一律落定为取消或失败。
func settleRunUnfinishedToolParts(record *runRecord, state string, status types.ToolStatus, reason string) bool {
	messageID := strings.TrimSpace(record.activeAssistantID)
	if messageID == "" && record.messageParent.Type == "assistant" {
		messageID = strings.TrimSpace(record.messageParent.ID)
	}
	if messageID == "" {
		return false
	}
	now := time.Now().UTC()
	changed := false
	for index := range record.session.Messages {
		if record.session.Messages[index].ID != messageID || record.session.Messages[index].Type != "assistant" {
			continue
		}
		for partIndex := range record.session.Messages[index].Parts {
			part := &record.session.Messages[index].Parts[partIndex]
			if part.Type != "tool" || isTerminalToolPartState(part.State) {
				continue
			}
			part.State = state
			part.UpdatedAt = now
			if part.Result == nil {
				trimmedReason := strings.TrimSpace(reason)
				part.Result = &types.ToolPartResult{ID: utils.NewID("tool-result"), ActionID: strings.TrimSpace(part.CallID), ToolName: part.ToolName, Status: status, Content: settledToolContent(status, trimmedReason), Error: trimmedReason, CreatedAt: now}
			}
			changed = true
		}
		if !changed {
			return false
		}
		record.session.Messages[index].UpdatedAt = now
		record.messageParent = record.session.Messages[index]
		record.lastMessageID = record.messageParent.ID
		record.session.UpdatedAt = now
		record.session.LastActive = now
		return true
	}
	return false
}

func cancelRunToolParts(record *runRecord, reason string) bool {
	return settleRunUnfinishedToolParts(record, "cancelled", types.ToolStatusCancelled, reason)
}

func failRunToolParts(record *runRecord, reason string) bool {
	return settleRunUnfinishedToolParts(record, "error", types.ToolStatusFailed, reason)
}

// settledToolContent 是整轮收口时「工具还没有结果」的部件正文。
// 收口不编造产出，但必须留下一段说明整轮结局的标记：
// 正文空着，前端就会退回内部原因，用户看到的会是一句英文报错。
func settledToolContent(status types.ToolStatus, reason string) string {
	switch status {
	case types.ToolStatusCancelled:
		return types.ToolExecutionMarker(string(types.ToolStatusCancelled), types.ToolExecutionNoticeRunCancelled)
	case types.ToolStatusFailed:
		notice := types.ToolExecutionNoticeRunFailed
		if trimmed := strings.TrimSpace(reason); trimmed != "" {
			notice += " Reason: " + trimmed
		}
		return types.ToolExecutionMarker(string(types.ToolStatusFailed), notice)
	default:
		return ""
	}
}

func isTerminalToolPartState(state string) bool {
	switch strings.TrimSpace(state) {
	// async_pending：这次调用已移交后台，结果由异步回灌送达，本轮收口不再改写它。
	case "completed", "denied", "cancelled", "canceled", "error", "failed", toolPartStateAsyncPending:
		return true
	default:
		return false
	}
}

func upsertRunToolPart(record *runRecord, action types.ToolAction, state string, decision *types.PermissionDecision, result *types.ToolResult) {
	ensureRunAssistantMessage(record)
	callRef := toolCallRef(action)
	if callRef == "" {
		callRef = utils.NewID("tool-call")
	}
	callID := strings.TrimSpace(action.ID)
	if callID == "" {
		callID = callRef
	}
	now := time.Now().UTC()
	messageID := strings.TrimSpace(record.activeAssistantID)
	for index := range record.session.Messages {
		if record.session.Messages[index].ID != messageID {
			continue
		}
		upsertMessageToolPart(&record.session.Messages[index], action, callRef, callID, state, decision, result, now)
		appendRunMessageAttachments(&record.session.Messages[index], result)
		record.session.Messages[index].UpdatedAt = now
		record.messageParent = record.session.Messages[index]
		record.lastMessageID = record.messageParent.ID
		record.session.UpdatedAt = now
		record.session.LastActive = now
		return
	}
}

// appendRunMessageAttachments 把工具运行期由宿主代写完成的产出附件
// 挂到当前回复消息上；附件标识去重，重复回执不产生重复附件；
// 附件记录产出它的工具调用标识，供发请求时与工具结果配对。
func appendRunMessageAttachments(message *types.Message, result *types.ToolResult) {
	if message == nil || result == nil || len(result.ProducedAttachments) == 0 {
		return
	}
	seen := map[string]struct{}{}
	for _, attachment := range message.Attachments {
		if id := strings.TrimSpace(attachment.ID); id != "" {
			seen[id] = struct{}{}
		}
	}
	for _, attachment := range result.ProducedAttachments {
		id := strings.TrimSpace(attachment.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		attachment.CallID = strings.TrimSpace(result.ActionID)
		message.Attachments = append(message.Attachments, attachment)
	}
}

// upsertMessageToolPart 以调用内部唯一标识（CallRef）定位工具部件：
// 同一响应内的每个调用各占一个部件，模型给的调用编号重复也不互相覆盖。
func upsertMessageToolPart(message *types.Message, action types.ToolAction, callRef string, callID string, state string, decision *types.PermissionDecision, result *types.ToolResult, now time.Time) {
	for index := range message.Parts {
		part := &message.Parts[index]
		if part.Type != "tool" || strings.TrimSpace(part.ID) != callRef {
			continue
		}
		applyToolPart(part, action, callID, state, decision, result, now)
		return
	}
	part := types.MessagePart{ID: callRef, Type: "tool", CreatedAt: now}
	applyToolPart(&part, action, callID, state, decision, result, now)
	message.Parts = append(message.Parts, part)
}

func applyToolPart(part *types.MessagePart, action types.ToolAction, callID string, state string, decision *types.PermissionDecision, result *types.ToolResult, now time.Time) {
	part.Type = "tool"
	part.Raw = action.Raw
	part.CallID = callID
	part.ToolName = action.ToolName
	part.Input = cloneToolArguments(action.Arguments)
	part.State = state
	part.Decision = toolDecisionPart(decision)
	part.Result = toolResultPart(result)
	part.UpdatedAt = now
	if part.CreatedAt.IsZero() {
		part.CreatedAt = now
	}
}

func cloneToolArguments(arguments map[string]any) map[string]any {
	result := map[string]any{}
	for key, value := range arguments {
		result[key] = value
	}
	return result
}

func toolDecisionPart(decision *types.PermissionDecision) *types.ToolDecision {
	if decision == nil {
		return nil
	}
	return &types.ToolDecision{ID: decision.ID, ActionID: decision.ActionID, ToolName: decision.ToolName, Status: decision.Status, Reason: decision.Reason, CreatedAt: decision.CreatedAt}
}

func toolResultPart(result *types.ToolResult) *types.ToolPartResult {
	if result == nil {
		return nil
	}
	metadata := map[string]any{}
	for key, value := range result.Metadata {
		metadata[key] = value
	}
	return &types.ToolPartResult{ID: result.ID, ActionID: result.ActionID, ToolName: result.ToolName, Status: result.Status, Content: result.Content, Metadata: metadata, Error: result.Error, DurationMs: result.DurationMs, CreatedAt: result.CreatedAt}
}
