package bulksessions

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

const (
	roleSessionsPerScale     = 6
	scopeSessionsPerScale    = 2
	minMessagesPerSession    = 8
	messagesPerScale         = 20
	maxMessagesPerSession    = 120
	maxBranchNodesPerSession = 3
)

var bulkThemes = []string{
	"上下文压缩回归",
	"工具调用链路",
	"分支切换观察",
	"长对话吞吐",
	"多角色轮询",
	"工作区目录检索",
}

var bulkUserTemplates = []string{
	"第 %d 轮：请把会话 %02d 的当前结论压缩成三条要点，并标注依赖的消息。",
	"第 %d 轮：请复述会话 %02d 里出现过的工具调用与分支结构。",
	"第 %d 轮：请给出会话 %02d 的下一步复现步骤与观察指标。",
	"第 %d 轮：请检查会话 %02d 中最近一次失败前后的上下文差异。",
}

var bulkAssistantTemplates = []string{
	"第 %d 轮回复：会话 %02d 的关键结论已整理，工具结果保留在结构化部件中。",
	"第 %d 轮回复：会话 %02d 当前位于主分支，兄弟分支可按分支标识切换查看。",
	"第 %d 轮回复：会话 %02d 的指标已记录，包含缓存率与上下文规模。",
	"第 %d 轮回复：会话 %02d 的依赖链完整，未发现悬空父消息。",
}

type generationSummary struct {
	sessions          int
	messages          int
	branches          int
	roleSessions      int
	groupSessions     int
	workspaceSessions int
}

func generateAll(ctx context.Context, bc *engine.BatchContext, targets targets, scale int) (generationSummary, error) {
	summary := generationSummary{}
	sessionIndex := 0
	for index := 0; index < roleSessionsPerScale*scale; index++ {
		roleID := targets.roleIDs[index%len(targets.roleIDs)]
		title := bulkSessionTitle(bc, sessionIndex, "角色会话")
		session, err := bc.Storage.CreateSession(ctx, roleID, title)
		if err != nil {
			return generationSummary{}, fmt.Errorf("创建压测角色会话失败：%w", err)
		}
		messageCount, branchCount, err := populateSession(ctx, bc, session, sessionIndex, scale, nil)
		if err != nil {
			return generationSummary{}, err
		}
		summary.roleSessions++
		summary.addSession(messageCount, branchCount)
		sessionIndex++
	}
	groupSummary, groupIndex, err := generateGroupSessions(ctx, bc, targets, scale, sessionIndex)
	if err != nil {
		return generationSummary{}, err
	}
	summary.add(groupSummary)
	sessionIndex = groupIndex
	workspaceSummary, _, err := generateWorkspaceSessions(ctx, bc, targets, scale, sessionIndex)
	if err != nil {
		return generationSummary{}, err
	}
	summary.add(workspaceSummary)
	return summary, nil
}

func generateGroupSessions(ctx context.Context, bc *engine.BatchContext, targets targets, scale int, sessionIndex int) (generationSummary, int, error) {
	summary := generationSummary{}
	for index := 0; index < scopeSessionsPerScale*scale && len(targets.groupIDs) > 0; index++ {
		groupID := targets.groupIDs[index%len(targets.groupIDs)]
		group, err := bc.Storage.LoadChatGroup(ctx, groupID)
		if err != nil {
			return generationSummary{}, sessionIndex, fmt.Errorf("读取群组 %s 失败：%w", groupID, err)
		}
		title := bulkSessionTitle(bc, sessionIndex, "群组会话")
		session, err := bc.Storage.CreateGroupSession(ctx, groupID, title)
		if err != nil {
			return generationSummary{}, sessionIndex, fmt.Errorf("创建压测群组会话失败：%w", err)
		}
		messageCount, branchCount, err := populateSession(ctx, bc, session, sessionIndex, scale, group.MemberRoleIDs)
		if err != nil {
			return generationSummary{}, sessionIndex, err
		}
		summary.groupSessions++
		summary.addSession(messageCount, branchCount)
		sessionIndex++
	}
	return summary, sessionIndex, nil
}

func generateWorkspaceSessions(ctx context.Context, bc *engine.BatchContext, targets targets, scale int, sessionIndex int) (generationSummary, int, error) {
	summary := generationSummary{}
	for index := 0; index < scopeSessionsPerScale*scale && len(targets.workspaceIDs) > 0; index++ {
		workspaceID := targets.workspaceIDs[index%len(targets.workspaceIDs)]
		workspace, err := bc.Storage.LoadWorkspace(ctx, workspaceID)
		if err != nil {
			return generationSummary{}, sessionIndex, fmt.Errorf("读取工作区 %s 失败：%w", workspaceID, err)
		}
		roleID := workspaceRoleID(workspace, targets.roleIDs)
		title := bulkSessionTitle(bc, sessionIndex, "工作区会话")
		session, err := bc.Storage.CreateWorkspaceSession(ctx, workspaceID, roleID, title)
		if err != nil {
			return generationSummary{}, sessionIndex, fmt.Errorf("创建压测工作区会话失败：%w", err)
		}
		messageCount, branchCount, err := populateSession(ctx, bc, session, sessionIndex, scale, nil)
		if err != nil {
			return generationSummary{}, sessionIndex, err
		}
		summary.workspaceSessions++
		summary.addSession(messageCount, branchCount)
		sessionIndex++
	}
	return summary, sessionIndex, nil
}

func (summary *generationSummary) addSession(messageCount int, branchCount int) {
	summary.sessions++
	summary.messages += messageCount
	summary.branches += branchCount
}

func (summary *generationSummary) add(other generationSummary) {
	summary.sessions += other.sessions
	summary.messages += other.messages
	summary.branches += other.branches
	summary.roleSessions += other.roleSessions
	summary.groupSessions += other.groupSessions
	summary.workspaceSessions += other.workspaceSessions
}

func populateSession(ctx context.Context, bc *engine.BatchContext, session types.Session, sessionIndex int, scale int, speakerRoleIDs []string) (int, int, error) {
	start := bc.BaseTime.Add(time.Duration(sessionIndex) * 4 * time.Hour)
	messages, branches := buildSessionMessages(bc, sessionIndex, scale, start, speakerRoleIDs)
	session.Messages = messages
	session.Status = string(types.RunStatusCompleted)
	session.CreatedAt = start
	session.UpdatedAt = messageEnd(start, len(messages))
	session.LastActive = session.UpdatedAt
	if err := bc.Storage.SaveSession(ctx, session); err != nil {
		return 0, 0, fmt.Errorf("保存压测会话失败：%w", err)
	}
	return len(messages), branches, nil
}

func bulkSessionTitle(bc *engine.BatchContext, sessionIndex int, kind string) string {
	theme := bulkThemes[sessionIndex%len(bulkThemes)]
	return fmt.Sprintf("%s 压测%s %02d · %s", bc.BatchPrefix, kind, sessionIndex+1, theme)
}

func buildSessionMessages(bc *engine.BatchContext, sessionIndex int, scale int, start time.Time, speakerRoleIDs []string) ([]types.Message, int) {
	rng := bc.RNG
	maxMessages := maxMessagesForScale(scale)
	total := minMessagesPerSession + rng.IntN(maxMessages-minMessagesPerSession+1)
	branchCount := 1 + rng.IntN(maxBranchNodesPerSession)
	mainCount := total - branchCount
	messages := make([]types.Message, 0, total)
	for index := 0; index < mainCount; index++ {
		content := mainMessageContent(rng, sessionIndex, index)
		message := newBulkMessage(bulkMessageID(bc, sessionIndex, index+1), messageTypeAt(index), content, start, index)
		if index > 0 {
			message.ParentMessageID = messages[index-1].ID
		}
		if message.Type == "assistant" && len(speakerRoleIDs) > 0 {
			message.SpeakerRoleID = speakerRoleIDs[index%len(speakerRoleIDs)]
		}
		messages = append(messages, message)
	}
	parentIndices := userMessageIndices(messages)
	branches := 0
	for branch := 0; branch < branchCount; branch++ {
		ordinal := len(messages) + 1
		id := bulkMessageID(bc, sessionIndex, ordinal)
		message := newBulkMessage(id, branchMessageType(branch), branchMessageContent(branch, sessionIndex), start, ordinal-1)
		switch branch {
		case 0:
			message.ParentMessageID = messages[parentIndices[0]].ID
			message.BranchID = "branch-" + id
		case 1:
			// 第二条分支消息挂在上一条分支消息下，形成深度为二的链路。
			parent := messages[len(messages)-1]
			message.ParentMessageID = parent.ID
			message.BranchID = parent.BranchID
		default:
			// 第三条分支消息与第一条共享同一主链父消息，形成并列的兄弟分支。
			message.ParentMessageID = messages[parentIndices[0]].ID
			message.BranchID = "branch-" + id
		}
		if len(speakerRoleIDs) > 0 {
			message.SpeakerRoleID = speakerRoleIDs[branch%len(speakerRoleIDs)]
		}
		messages = append(messages, message)
		branches++
	}
	return messages, branches
}

func branchMessageType(branch int) string {
	if branch == 1 {
		return "user"
	}
	return "assistant"
}

func branchMessageContent(branch int, sessionIndex int) string {
	switch branch {
	case 1:
		return fmt.Sprintf("分支继续追问：请沿会话 %02d 的该条备选路径补充一条深度为二的观察。", sessionIndex+1)
	case 2:
		return fmt.Sprintf("第二条兄弟分支：会话 %02d 在同一父消息下挂出的另一个分支节点。", sessionIndex+1)
	default:
		return fmt.Sprintf("备选分支回复：会话 %02d 的另一条推理路径，用于验证分支切换与对比渲染。", sessionIndex+1)
	}
}

func mainMessageContent(rng *rand.Rand, sessionIndex int, messageIndex int) string {
	turn := messageIndex/2 + 1
	if messageTypeAt(messageIndex) == "user" {
		template := bulkUserTemplates[rng.IntN(len(bulkUserTemplates))]
		return fmt.Sprintf(template, turn, sessionIndex+1)
	}
	template := bulkAssistantTemplates[rng.IntN(len(bulkAssistantTemplates))]
	return fmt.Sprintf(template, turn, sessionIndex+1)
}

func messageTypeAt(index int) string {
	if index%2 == 1 {
		return "assistant"
	}
	return "user"
}

func userMessageIndices(messages []types.Message) []int {
	indices := make([]int, 0, len(messages)/2+1)
	for index, message := range messages {
		if message.Type == "user" {
			indices = append(indices, index)
		}
	}
	return indices
}

func newBulkMessage(id string, messageType string, content string, start time.Time, offset int) types.Message {
	at := start.Add(time.Duration(offset) * time.Minute)
	return types.Message{
		ID:        id,
		Type:      messageType,
		Content:   content,
		BranchID:  "main",
		Parts:     []types.MessagePart{{ID: id + "-part-text", Type: "text", Text: content, CreatedAt: at, UpdatedAt: at}},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

func bulkMessageID(bc *engine.BatchContext, sessionIndex int, ordinal int) string {
	return fmt.Sprintf("td-%s-bulk-%02d-m%03d", bc.BatchPrefix, sessionIndex+1, ordinal)
}

func messageEnd(start time.Time, count int) time.Time {
	return start.Add(time.Duration(count+1) * time.Minute)
}

func maxMessagesForScale(scale int) int {
	maxMessages := messagesPerScale * scale
	if maxMessages > maxMessagesPerSession {
		return maxMessagesPerSession
	}
	return maxMessages
}

func workspaceRoleID(workspace types.Workspace, roleIDs []string) string {
	available := make(map[string]struct{}, len(roleIDs))
	for _, roleID := range roleIDs {
		available[roleID] = struct{}{}
	}
	for _, registered := range workspace.RegisteredRoleIDs {
		if _, ok := available[registered]; ok {
			return registered
		}
	}
	return roleIDs[0]
}
