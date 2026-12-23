package acpsystem

import (
	"errors"
	"fmt"
	"strings"

	"eucli-box/pkg/types"
)

const defaultSessionBranchID = "main"

var toolLocationArgKeys = []string{"path", "file_path", "filePath", "directory"}

// MapPromptBlocksToRunInput 把 ACP prompt 内容块转换为盒子运行的文本消息与图片附件。
func MapPromptBlocksToRunInput(blocks []ContentBlock) (string, []types.RunAttachment, error) {
	var textParts []string
	var attachments []types.RunAttachment

	for _, block := range blocks {
		textPart, attachment, err := mapSinglePromptBlock(block, len(attachments)+1)
		if err != nil {
			return "", nil, err
		}
		if textPart != "" {
			textParts = append(textParts, textPart)
		}
		if attachment != nil {
			attachments = append(attachments, *attachment)
		}
	}

	text := strings.Join(textParts, "\n\n")
	if strings.TrimSpace(text) == "" && len(attachments) == 0 {
		return "", nil, errors.New("acp prompt: prompt must contain non-empty text or at least one image attachment")
	}
	return text, attachments, nil
}

func mapSinglePromptBlock(block ContentBlock, imageIdx int) (string, *types.RunAttachment, error) {
	switch strings.TrimSpace(block.Type) {
	case "text":
		if strings.TrimSpace(block.Text) == "" {
			return "", nil, nil
		}
		return block.Text, nil, nil
	case "image":
		att, err := mapImageContentBlock(block, imageIdx)
		if err != nil {
			return "", nil, err
		}
		return "", &att, nil
	case "resource":
		return mapResourceContentBlock(block, imageIdx)
	case "resource_link":
		return formatResourceLinkBlock(block), nil, nil
	default:
		return "", nil, fmt.Errorf("acp prompt: unsupported content block type %q", block.Type)
	}
}

func mapImageContentBlock(block ContentBlock, imageIdx int) (types.RunAttachment, error) {
	mime, ext, ok := normalizeSupportedImageMIME(block.MimeType)
	if !ok {
		return types.RunAttachment{}, fmt.Errorf("acp prompt: unsupported image MIME type %q", block.MimeType)
	}
	data := strings.TrimSpace(block.Data)
	if data == "" {
		return types.RunAttachment{}, errors.New("acp prompt: image data must not be empty")
	}
	name := strings.TrimSpace(block.Name)
	if name == "" {
		name = fmt.Sprintf("image-%d.%s", imageIdx, ext)
	}
	return types.RunAttachment{
		Kind:    "image",
		Name:    name,
		Mime:    mime,
		DataURL: "data:" + mime + ";base64," + data,
	}, nil
}

func normalizeSupportedImageMIME(raw string) (string, string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "image/png":
		return "image/png", "png", true
	case "image/jpeg":
		return "image/jpeg", "jpg", true
	case "image/webp":
		return "image/webp", "webp", true
	case "image/gif":
		return "image/gif", "gif", true
	default:
		return "", "", false
	}
}

func mapResourceContentBlock(block ContentBlock, imageIdx int) (string, *types.RunAttachment, error) {
	if block.Resource == nil {
		return "", nil, errors.New("acp prompt: resource block missing resource payload")
	}
	res := block.Resource
	if strings.TrimSpace(res.Text) != "" {
		return formatEmbeddedTextResource(res), nil, nil
	}
	if blob := strings.TrimSpace(res.Blob); blob != "" {
		if mime, ext, ok := normalizeSupportedImageMIME(res.MimeType); ok {
			att := types.RunAttachment{
				Kind:    "image",
				Name:    fmt.Sprintf("resource-%d.%s", imageIdx, ext),
				Mime:    mime,
				DataURL: "data:" + mime + ";base64," + blob,
			}
			return "", &att, nil
		}
	}
	if uri := strings.TrimSpace(res.URI); uri != "" {
		return fmt.Sprintf("[Resource: %s]", uri), nil, nil
	}
	return "", nil, nil
}

func formatEmbeddedTextResource(res *EmbeddedResource) string {
	uri := strings.TrimSpace(res.URI)
	mime := strings.TrimSpace(res.MimeType)

	header := "[Resource]"
	switch {
	case uri != "" && mime != "":
		header = fmt.Sprintf("[Resource: %s (%s)]", uri, mime)
	case uri != "":
		header = fmt.Sprintf("[Resource: %s]", uri)
	}
	return header + "\n" + res.Text
}

func formatResourceLinkBlock(block ContentBlock) string {
	label := strings.TrimSpace(block.Name)
	if label == "" {
		label = strings.TrimSpace(block.Title)
	}
	uri := strings.TrimSpace(block.URI)
	desc := strings.TrimSpace(block.Description)

	if label == "" && uri == "" && desc == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("[Resource Link: ")
	switch {
	case label != "" && uri != "":
		sb.WriteString(label)
		sb.WriteString(" (")
		sb.WriteString(uri)
		sb.WriteString(")")
	case label != "":
		sb.WriteString(label)
	default:
		sb.WriteString(uri)
	}
	sb.WriteString("]")
	if desc != "" {
		sb.WriteString(" - ")
		sb.WriteString(desc)
	}
	return sb.String()
}

// MapToolKind 把盒子工具名映射为标准 ACP ToolKind。
func MapToolKind(toolName string) ToolKind {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "file_reader", "image_reader", "hypercortex_reader":
		return ToolKindRead
	case "file_editor", "hypercortex_writer":
		return ToolKindEdit
	case "shell_command":
		return ToolKindExecute
	case "web_search", "everything", "zhihu_search", "context7":
		return ToolKindSearch
	case "web_fetch":
		return ToolKindFetch
	default:
		return ToolKindOther
	}
}

// ExtractToolLocations 从工具参数与工作区围栏信息中提取文件路径列表。
func ExtractToolLocations(toolName string, args map[string]any, fence *types.ToolWorkspaceFence) []ToolCallLocation {
	_ = toolName
	seen := make(map[string]struct{})
	var locations []ToolCallLocation

	addPath := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if _, exists := seen[p]; exists {
			return
		}
		seen[p] = struct{}{}
		locations = append(locations, ToolCallLocation{Path: p})
	}

	for _, key := range toolLocationArgKeys {
		val, ok := args[key].(string)
		if ok {
			addPath(val)
		}
	}
	if fence != nil {
		for _, fp := range fence.Paths {
			addPath(fp.AbsolutePath)
		}
	}
	return locations
}

// MapToolPartState 把盒子消息工具部件状态映射为标准 ACP ToolCallStatus。
func MapToolPartState(state string) ToolCallStatus {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "requested", "needs_confirmation", "approved":
		return ToolCallStatusPending
	case "running", "async_pending":
		return ToolCallStatusInProgress
	case "completed":
		return ToolCallStatusCompleted
	case "rejected", "denied", "cancelled", "error":
		return ToolCallStatusFailed
	default:
		return ToolCallStatusPending
	}
}

// BuildPermissionOptions 为一次待确认工具计划构造标准 ACP 权限选项列表。
func BuildPermissionOptions(plan types.ToolRunPlan) []PermissionOption {
	_ = plan
	return []PermissionOption{
		{
			OptionID: "allow_once",
			Name:     "Allow once",
			Kind:     PermissionOptionAllowOnce,
		},
		{
			OptionID: "allow_session",
			Name:     "Allow for this session",
			Kind:     PermissionOptionAllowAlways,
		},
		{
			OptionID: "reject_once",
			Name:     "Reject",
			Kind:     PermissionOptionRejectOnce,
		},
	}
}

// MapPermissionOutcome 严格校对客户端权限裁决，返回 (approved, rememberForSession, cancelled)。
func MapPermissionOutcome(outcome RequestPermissionOutcome, offered []PermissionOption) (bool, bool, bool) {
	if outcome.Outcome == "cancelled" {
		return false, false, true
	}
	if outcome.Outcome != "selected" || outcome.OptionID == "" {
		return false, false, false
	}

	opt, found := findOfferedPermissionOption(offered, outcome.OptionID)
	if !found {
		return false, false, false
	}
	switch opt.Kind {
	case PermissionOptionAllowOnce:
		return true, false, false
	case PermissionOptionAllowAlways:
		return true, true, false
	default:
		return false, false, false
	}
}

func findOfferedPermissionOption(offered []PermissionOption, optionID string) (PermissionOption, bool) {
	for _, opt := range offered {
		if opt.OptionID == optionID {
			return opt, true
		}
	}
	return PermissionOption{}, false
}

// ReplaySessionMessages 把持久化会话活动分支的历史消息转换为按序排列的 ACP session/update 列表。
func ReplaySessionMessages(session types.Session) []map[string]any {
	branchMsgs := resolveActiveBranchMessages(session)
	if len(branchMsgs) == 0 {
		return nil
	}

	var updates []map[string]any
	for _, msg := range branchMsgs {
		updates = append(updates, replaySingleMessage(msg)...)
	}
	return updates
}

func resolveActiveBranchMessages(session types.Session) []types.Message {
	if len(session.Messages) == 0 {
		return nil
	}
	branchID := resolveActiveBranchID(session.Metadata)
	if !hasAnyParentMessageLink(session.Messages) {
		return filterMessagesByBranch(session.Messages, branchID)
	}

	tail, ok := findActiveBranchTail(session.Messages, branchID)
	if !ok {
		return nil
	}
	return buildMessageAncestorChain(session.Messages, tail)
}

func resolveActiveBranchID(meta map[string]string) string {
	if meta == nil {
		return defaultSessionBranchID
	}
	if id := strings.TrimSpace(meta["activeBranchId"]); id != "" {
		return id
	}
	return defaultSessionBranchID
}

func normalizeMessageBranchID(branchID string) string {
	if id := strings.TrimSpace(branchID); id != "" {
		return id
	}
	return defaultSessionBranchID
}

func hasAnyParentMessageLink(messages []types.Message) bool {
	for _, msg := range messages {
		if strings.TrimSpace(msg.ParentMessageID) != "" {
			return true
		}
	}
	return false
}

func filterMessagesByBranch(messages []types.Message, branchID string) []types.Message {
	var out []types.Message
	for _, msg := range messages {
		if normalizeMessageBranchID(msg.BranchID) == branchID {
			out = append(out, msg)
		}
	}
	return out
}

func findActiveBranchTail(messages []types.Message, branchID string) (types.Message, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		if normalizeMessageBranchID(messages[i].BranchID) == branchID {
			return messages[i], true
		}
	}
	if len(messages) == 0 {
		return types.Message{}, false
	}
	return messages[len(messages)-1], true
}

func buildMessageAncestorChain(messages []types.Message, tail types.Message) []types.Message {
	byID := make(map[string]types.Message, len(messages))
	for _, msg := range messages {
		if id := strings.TrimSpace(msg.ID); id != "" {
			byID[id] = msg
		}
	}

	chain := make([]types.Message, 0, len(messages))
	seen := make(map[string]struct{}, len(messages))
	current := tail
	for {
		id := strings.TrimSpace(current.ID)
		if id != "" {
			if _, dup := seen[id]; dup {
				break
			}
			seen[id] = struct{}{}
		}
		chain = append(chain, current)

		parentID := strings.TrimSpace(current.ParentMessageID)
		if parentID == "" {
			break
		}
		parent, ok := byID[parentID]
		if !ok {
			break
		}
		current = parent
	}

	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

func replaySingleMessage(msg types.Message) []map[string]any {
	switch msg.Type {
	case "user":
		if msg.Content == "" {
			return nil
		}
		return []map[string]any{buildTextChunkUpdate("user_message_chunk", msg.Content, msg.ID)}
	case "assistant":
		return replayAssistantMessage(msg)
	case types.MessageTypeSystemControl:
		return replaySystemControlMessage(msg)
	default:
		return nil
	}
}

func replayAssistantMessage(msg types.Message) []map[string]any {
	var updates []map[string]any
	emittedText := false

	for _, part := range msg.Parts {
		switch part.Type {
		case "reasoning":
			if part.Text != "" {
				updates = append(updates, buildTextChunkUpdate("agent_thought_chunk", part.Text, msg.ID))
			}
		case "text":
			if part.Text != "" {
				emittedText = true
				updates = append(updates, buildTextChunkUpdate("agent_message_chunk", part.Text, msg.ID))
			}
		case "tool":
			updates = append(updates, replayToolMessagePart(part)...)
		}
	}

	if !emittedText && msg.Content != "" {
		updates = append(updates, buildTextChunkUpdate("agent_message_chunk", msg.Content, msg.ID))
	}
	return updates
}

func replayToolMessagePart(part types.MessagePart) []map[string]any {
	callID := toolCallIDForPart(part)
	status := MapToolPartState(part.State)
	hasFollowupUpdate := part.Result != nil || status != ToolCallStatusPending

	initialStatus := status
	if hasFollowupUpdate {
		initialStatus = ToolCallStatusPending
	}

	updates := []map[string]any{
		buildToolCallStartUpdate(callID, part.ToolName, part.Input, nil, initialStatus),
	}
	if !hasFollowupUpdate {
		return updates
	}
	updates = append(updates, buildToolCallPartUpdate(callID, part, status))
	return updates
}

func buildTextChunkUpdate(sessionUpdate string, text string, messageID string) map[string]any {
	update := map[string]any{
		"sessionUpdate": sessionUpdate,
		"content": ContentBlock{
			Type: "text",
			Text: text,
		},
	}
	if id := strings.TrimSpace(messageID); id != "" {
		update["messageId"] = id
	}
	return update
}

func buildToolCallStartUpdate(toolCallID string, toolName string, input map[string]any, fence *types.ToolWorkspaceFence, status ToolCallStatus) map[string]any {
	title := strings.TrimSpace(toolName)
	if title == "" {
		title = "tool"
	}
	update := map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    toolCallID,
		"title":         title,
		"name":          toolName,
		"kind":          string(MapToolKind(toolName)),
		"status":        string(status),
	}
	if locs := ExtractToolLocations(toolName, input, fence); len(locs) > 0 {
		update["locations"] = locs
	}
	if len(input) > 0 {
		update["rawInput"] = input
	}
	return update
}

func buildToolCallPartUpdate(toolCallID string, part types.MessagePart, status ToolCallStatus) map[string]any {
	update := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    toolCallID,
		"status":        string(status),
	}
	if strings.TrimSpace(part.ToolName) != "" {
		update["title"] = part.ToolName
		update["name"] = part.ToolName
		update["kind"] = string(MapToolKind(part.ToolName))
	}
	if len(part.Input) > 0 {
		update["rawInput"] = part.Input
	}
	if locs := ExtractToolLocations(part.ToolName, part.Input, nil); len(locs) > 0 {
		update["locations"] = locs
	}
	if part.Result == nil {
		return update
	}
	if text := toolPartResultText(part.Result); !part.IsToolResultHidden() && text != "" {
		update["content"] = []ToolCallContent{
			{
				Type:    "content",
				Content: &ContentBlock{Type: "text", Text: text},
			},
		}
	}
	update["rawOutput"] = toolPartRawOutput(part.Result)
	return update
}

func toolCallIDForPart(part types.MessagePart) string {
	if id := strings.TrimSpace(part.CallID); id != "" {
		return id
	}
	return strings.TrimSpace(part.ID)
}

func toolPartResultText(res *types.ToolPartResult) string {
	if res.Content != "" {
		return res.Content
	}
	return res.Error
}

func toolPartRawOutput(res *types.ToolPartResult) map[string]any {
	out := map[string]any{
		"status": string(res.Status),
	}
	if res.Content != "" {
		out["content"] = res.Content
	}
	if res.Error != "" {
		out["error"] = res.Error
	}
	if len(res.Metadata) > 0 {
		out["metadata"] = res.Metadata
	}
	return out
}

func buildCompactionCompletedUpdate(msg types.Message) map[string]any {
	update := map[string]any{
		"sessionUpdate": "compaction_update",
		"status":        "completed",
		"summary":       msg.Content,
	}
	if id := strings.TrimSpace(msg.ID); id != "" {
		update["compactionId"] = id
	}
	if msg.Control == nil {
		return update
	}
	if msg.Control.CompressedUntilMessageID != "" {
		update["compressedUntilMessageId"] = msg.Control.CompressedUntilMessageID
	}
	if msg.Control.SummaryVersion > 0 {
		update["summaryVersion"] = msg.Control.SummaryVersion
	}
	return update
}

func replaySystemControlMessage(msg types.Message) []map[string]any {
	if msg.Control == nil || msg.Control.Kind != types.MessageControlKindCompressionSummary {
		return nil
	}
	return []map[string]any{buildCompactionCompletedUpdate(msg)}
}
