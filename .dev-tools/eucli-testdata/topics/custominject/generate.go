package custominject

import (
	"context"
	"fmt"
	"strings"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

const (
	mainBranchID      = "main"
	injectedErrorCode = "custom_injected_error"
)

type injectionSummary struct {
	sessions int
	messages int
	branches int
	errors   int
}

func injectSessions(ctx context.Context, bc *engine.BatchContext, roleID string, sessions []sessionSpec) (injectionSummary, error) {
	summary := injectionSummary{}
	for sessionIndex, sessionSpec := range sessions {
		start := bc.BaseTime.Add(time.Duration(sessionIndex) * time.Hour)
		session, err := bc.Storage.CreateSession(ctx, roleID, sessionSpec.Title)
		if err != nil {
			return injectionSummary{}, fmt.Errorf("创建定制会话 %q 失败：%w", sessionSpec.Title, err)
		}
		prefix := fmt.Sprintf("td-%s-custom-%02d", bc.BatchPrefix, sessionIndex+1)
		messages, branches, errorCount := buildInjectedMessages(prefix, start, sessionSpec.Messages)
		session.Messages = messages
		session.Status = string(types.RunStatusCompleted)
		session.CreatedAt = start
		session.UpdatedAt = messageEnd(start, len(messages))
		session.LastActive = session.UpdatedAt
		if err := bc.Storage.SaveSession(ctx, session); err != nil {
			return injectionSummary{}, fmt.Errorf("保存定制会话 %q 失败：%w", sessionSpec.Title, err)
		}
		summary.sessions++
		summary.messages += len(messages)
		summary.branches += branches
		summary.errors += errorCount
	}
	return summary, nil
}

func buildInjectedMessages(prefix string, start time.Time, specs []messageSpec) ([]types.Message, int, int) {
	messages := make([]types.Message, 0, len(specs))
	branches := 0
	errorCount := 0
	for index, messageSpec := range specs {
		at := start.Add(time.Duration(index) * time.Minute)
		id := fmt.Sprintf("%s-m%03d", prefix, index+1)
		branchID := resolveBranchID(messageSpec, messages)
		message := types.Message{
			ID:        id,
			Type:      strings.TrimSpace(messageSpec.Type),
			Content:   messageSpec.Content,
			BranchID:  branchID,
			CreatedAt: at,
			UpdatedAt: at,
		}
		if branchID != mainBranchID {
			branches++
		}
		if messageSpec.ParentIndex != nil {
			message.ParentMessageID = messages[*messageSpec.ParentIndex].ID
		}
		if reasoning := strings.TrimSpace(messageSpec.Reasoning); reasoning != "" {
			message.Parts = []types.MessagePart{{
				ID:        id + "-part-reasoning",
				Type:      "reasoning",
				Text:      reasoning,
				Source:    "provider",
				CreatedAt: at,
				UpdatedAt: at,
			}}
		}
		if errorMessage := strings.TrimSpace(messageSpec.ErrorMessage); errorMessage != "" {
			message.Error = &types.ErrorPayload{
				Code:    injectedErrorCode,
				Message: errorMessage,
				System:  "custom-inject",
			}
			errorCount++
		}
		messages = append(messages, message)
	}
	return messages, branches, errorCount
}

// resolveBranchID 优先使用显式 branchId；缺省时继承父消息所在分支，无父消息则落在主分支。
func resolveBranchID(message messageSpec, messages []types.Message) string {
	if branchID := strings.TrimSpace(message.BranchID); branchID != "" {
		return branchID
	}
	if message.ParentIndex != nil {
		return messages[*message.ParentIndex].BranchID
	}
	return mainBranchID
}

func messageEnd(start time.Time, count int) time.Time {
	return start.Add(time.Duration(count+1) * time.Minute)
}
