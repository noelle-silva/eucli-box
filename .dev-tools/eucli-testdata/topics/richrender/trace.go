package richrender

import (
	"fmt"
	"strings"
	"time"

	"eucli-box/pkg/types"
)

func buildTraceSession(request buildRequest) (curatedSession, error) {
	attachment, err := request.batch.Storage.SaveSessionMessageAttachment(request.ctx, request.roleID, request.sessionID, types.RunAttachment{
		Kind:    "image",
		Name:    "渲染验收截图.png",
		Mime:    "image/png",
		DataURL: samplePNGDataURL,
	})
	if err != nil {
		return curatedSession{}, fmt.Errorf("写入会话图片附件失败：%w", err)
	}
	start := request.startedAt
	toolCallID := request.prefix + "-call-001"
	reasoningPart := types.MessagePart{
		ID:        request.prefix + "-part-reasoning",
		Type:      "reasoning",
		Text:      "先对齐日志中的错误码与截图里的报错位置，再把工具读取结果折叠为结构化部件，避免污染最终正文。",
		Source:    "provider",
		CreatedAt: start.Add(time.Minute),
		UpdatedAt: start.Add(time.Minute),
	}
	toolPart := types.MessagePart{
		ID:       request.prefix + "-part-tool",
		Type:     "tool",
		CallID:   toolCallID,
		ToolName: "log_reader",
		Input: map[string]any{
			"path":      "logs/render-debug.log",
			"tailLines": 120,
		},
		State: "completed",
		Result: &types.ToolPartResult{
			ID:         request.prefix + "-tool-result-001",
			ActionID:   toolCallID,
			ToolName:   "log_reader",
			Status:     types.ToolStatusSuccess,
			Content:    "已读取 120 行日志：发现 3 条 502 Bad Gateway 与 1 条渲染超时。",
			Metadata:   map[string]any{"lines": 120, "matched": 4},
			DurationMs: 428,
			CreatedAt:  start.Add(time.Minute),
		},
		Display:    map[string]any{types.MessagePartDisplayHideResult: true},
		DurationMs: 428,
		CreatedAt:  start.Add(time.Minute),
		UpdatedAt:  start.Add(time.Minute),
	}
	toolMessage := newAssistantMessage(
		request.prefix+"-m002",
		"我先调取最近的运行日志，并把工具读取结果折叠在结构化工具部件里；正文只保留结论与下一步动作。",
		start.Add(time.Minute),
	)
	toolMessage.Parts = []types.MessagePart{reasoningPart, toolPart}

	asyncMessage := newTextMessage(
		request.prefix+"-m005",
		types.MessageTypeAsyncToolResult,
		"异步任务 async-render-001 已完成：图表导出 12 张，总耗时 6.4 秒。",
		start.Add(4*time.Minute),
	)
	asyncMessage.ToolID = "render-export"
	asyncMessage.ToolName = "render_export"
	asyncMessage.AsyncToolTaskID = "async-render-001"

	boundaryMessage := newTextMessage(
		request.prefix+"-m006",
		types.MessageTypeSystemControl,
		"已执行 /compact，上下文已压缩。",
		start.Add(5*time.Minute),
	)
	boundaryMessage.Control = &types.MessageControl{
		Kind:                     types.MessageControlKindCompressionBoundary,
		CommandName:              "compact",
		Source:                   "manual",
		SourceText:               "/compact",
		RetainRecentMessages:     6,
		CompressedUntilMessageID: request.prefix + "-m002",
		SummaryVersion:           1,
	}
	summaryMessage := newTextMessage(
		request.prefix+"-m007",
		types.MessageTypeSystemControl,
		"## 上下文压缩摘要\n\n- 会话展示了推理部件、原生工具调用与隐藏工具结果。\n- 已确认图片附件与统计指标均可读回。",
		start.Add(6*time.Minute),
	)
	summaryMessage.Control = &types.MessageControl{
		Kind:                     types.MessageControlKindCompressionSummary,
		CommandName:              "compact",
		Source:                   "manual",
		SourceText:               "/compact",
		RetainRecentMessages:     6,
		CompressedUntilMessageID: request.prefix + "-m002",
		SummaryVersion:           1,
	}

	failureMessage := newTextMessage(
		request.prefix+"-m008",
		"failure",
		"模型请求失败：上游返回 502 Bad Gateway，请稍后重试。",
		start.Add(7*time.Minute),
	)
	failureMessage.Error = &types.ErrorPayload{
		Code:    "upstream_bad_gateway",
		Message: "上游网关返回 502 Bad Gateway",
		System:  "provider",
		Details: map[string]any{"status": 502},
	}

	attachmentMessage := newUserMessage(
		request.prefix+"-m003",
		"截图如上，这是失败瞬间的界面状态；请结合日志给出复现步骤。",
		start.Add(2*time.Minute),
	)
	attachmentMessage.Attachments = []types.MessageAttachment{attachment}

	metricsMessage, err := buildMetricsMessage(request, start.Add(3*time.Minute))
	if err != nil {
		return curatedSession{}, err
	}
	messages := []types.Message{
		newUserMessage(
			request.prefix+"-m001",
			"请分析这段日志并读取附件中的截图，最后给出结论。",
			start,
		),
		toolMessage,
		attachmentMessage,
		metricsMessage,
		asyncMessage,
		boundaryMessage,
		summaryMessage,
		failureMessage,
	}
	return curatedSession{messages: messages, attachments: 1}, nil
}

func buildMetricsMessage(request buildRequest, at time.Time) (types.Message, error) {
	message := newAssistantMessage(
		request.prefix+"-m004",
		"已定位到两处可疑点：日志中的 502 集中在上游网关重试窗口，截图里的错误条与之一致。建议先复现重试窗口，再核对工具结果折叠状态。",
		at,
	)
	cacheRate := 0.618
	contextTokens := 8192
	message.CacheRate = &cacheRate
	message.ContextTokens = &contextTokens
	message.FirstTokenMs = 320
	message.ModelDurationMs = 5400
	requestModel := &types.RequestModel{
		ProviderID: strings.TrimSpace(request.batch.State.DefaultProviderID),
		ModelID:    strings.TrimSpace(request.batch.State.DefaultModelID),
	}
	if requestModel.ProviderID != "" {
		provider, err := request.batch.Storage.LoadProvider(request.ctx, requestModel.ProviderID)
		if err != nil {
			return types.Message{}, fmt.Errorf("读取统计指标对应的供应商失败：%w", err)
		}
		requestModel.ProviderName = provider.Name
	}
	message.RequestModel = requestModel
	return message, nil
}

// samplePNGDataURL 是一张合法的 1x1 PNG，用于沉淀真实落盘的图片附件。
const samplePNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
