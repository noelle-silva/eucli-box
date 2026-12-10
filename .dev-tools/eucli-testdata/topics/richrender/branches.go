package richrender

import (
	"time"

	"eucli-box/pkg/types"
)

// activeBranchMetadataKey 是运行时候选分支的真实元数据键：
// Session 没有独立的 Branching 字段，活动分支记录在 Metadata 中。
const activeBranchMetadataKey = "activeBranchId"

func buildBranchSession(request buildRequest) (curatedSession, error) {
	start := request.startedAt
	rootID := request.prefix + "-m001"
	mainReplyID := request.prefix + "-m002"
	alternativeReplyID := request.prefix + "-m003"
	followUpID := request.prefix + "-m004"
	mainSecondReplyID := request.prefix + "-m005"
	secondAlternativeID := request.prefix + "-m006"
	branchFollowUpID := request.prefix + "-m007"
	branchReplyID := request.prefix + "-m008"
	branchReforkID := request.prefix + "-m009"
	alternativeBranch := "branch-" + alternativeReplyID
	secondBranch := "branch-" + secondAlternativeID
	reforkBranch := "branch-" + branchReforkID

	messages := []types.Message{
		newUserMessage(rootID, "主分支起点：请说明这个会话要验证的分支结构。", start),
		newAssistantMessage(mainReplyID, "主分支回答一：这里展示同一父消息下的兄弟分支。", start.Add(time.Minute)),
		newAssistantMessage(alternativeReplyID, "兄弟分支回答一：与上一条回答共享父消息，但位于独立分支。", start.Add(2*time.Minute)),
		newUserMessage(followUpID, "主分支继续追问：二级分叉挂在哪个父消息下？", start.Add(3*time.Minute)),
		newAssistantMessage(mainSecondReplyID, "主分支回答二：二级分叉同样以同一父消息挂出兄弟回答。", start.Add(4*time.Minute)),
		newAssistantMessage(secondAlternativeID, "兄弟分支回答二：这是主链路上的第二处兄弟分支。", start.Add(5*time.Minute)),
		newUserMessage(branchFollowUpID, "在第一条兄弟分支上继续追问，验证分支可以独立延伸。", start.Add(6*time.Minute)),
		newAssistantMessage(branchReplyID, "兄弟分支延伸回答：当前消息继承第一条兄弟分支的分支标识。", start.Add(7*time.Minute)),
		newAssistantMessage(branchReforkID, "兄弟分支再分叉：在同一父消息下产生第三个分支节点。", start.Add(8*time.Minute)),
	}
	messages[1].ParentMessageID = rootID
	messages[2].ParentMessageID = rootID
	messages[2].BranchID = alternativeBranch
	messages[3].ParentMessageID = mainReplyID
	messages[4].ParentMessageID = followUpID
	messages[5].ParentMessageID = followUpID
	messages[5].BranchID = secondBranch
	messages[6].ParentMessageID = alternativeReplyID
	messages[6].BranchID = alternativeBranch
	messages[7].ParentMessageID = branchFollowUpID
	messages[7].BranchID = alternativeBranch
	messages[8].ParentMessageID = branchFollowUpID
	messages[8].BranchID = reforkBranch
	metadata := map[string]string{activeBranchMetadataKey: mainBranchID}
	return curatedSession{messages: messages, metadata: metadata, branches: countBranchMessages(messages)}, nil
}

func countBranchMessages(messages []types.Message) int {
	count := 0
	for _, message := range messages {
		if message.BranchID != "" && message.BranchID != mainBranchID {
			count++
		}
	}
	return count
}
