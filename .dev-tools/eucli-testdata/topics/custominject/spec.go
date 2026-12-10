package custominject

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// spec 是 --custom-file / --custom-json 的完整 JSON 规格。
type spec struct {
	RoleID   string        `json:"roleId"`
	Sessions []sessionSpec `json:"sessions"`
}

type sessionSpec struct {
	Title    string        `json:"title"`
	Messages []messageSpec `json:"messages"`
}

type messageSpec struct {
	Type         string `json:"type"`
	Content      string `json:"content"`
	Reasoning    string `json:"reasoning"`
	BranchID     string `json:"branchId"`
	ParentIndex  *int   `json:"parentIndex"`
	ErrorMessage string `json:"errorMessage"`
}

var supportedMessageTypes = map[string]struct{}{
	"user":      {},
	"assistant": {},
}

const specExample = `{
  "roleId": "",
  "sessions": [
    {
      "title": "排障复现会话",
      "messages": [
        { "type": "user", "content": "复现输入" },
        { "type": "assistant", "content": "复现回复", "reasoning": "可选思考内容" }
      ]
    }
  ]
}`

func parseSpec(raw []byte) (spec, error) {
	payload := bytes.TrimSpace(raw)
	if len(payload) == 0 {
		return spec{}, fmt.Errorf("custom-inject 需要规格输入：请通过 --custom-file 或 --custom-json 传入 JSON，例如：\n%s", specExample)
	}
	var parsed spec
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return spec{}, fmt.Errorf("custom-inject 规格不是合法 JSON：%w", err)
	}
	if len(parsed.Sessions) == 0 {
		return spec{}, errors.New("custom-inject 规格至少需要 1 个会话（sessions 不能为空）")
	}
	for sessionIndex, session := range parsed.Sessions {
		if err := validateSession(sessionIndex, session); err != nil {
			return spec{}, err
		}
	}
	return parsed, nil
}

func validateSession(sessionIndex int, session sessionSpec) error {
	for messageIndex, message := range session.Messages {
		if err := validateMessage(sessionIndex, messageIndex, len(session.Messages), message); err != nil {
			return err
		}
	}
	return nil
}

func validateMessage(sessionIndex int, messageIndex int, messageCount int, message messageSpec) error {
	messageType := strings.TrimSpace(message.Type)
	if messageType == "" {
		return fmt.Errorf("第 %d 个会话的第 %d 条消息缺少 type", sessionIndex+1, messageIndex+1)
	}
	if _, ok := supportedMessageTypes[messageType]; !ok {
		return fmt.Errorf("第 %d 个会话的第 %d 条消息类型 %q 不受支持；仅支持 user 与 assistant", sessionIndex+1, messageIndex+1, messageType)
	}
	if message.ParentIndex == nil {
		return nil
	}
	parentIndex := *message.ParentIndex
	if parentIndex < 0 || parentIndex >= messageCount {
		return fmt.Errorf("第 %d 个会话的第 %d 条消息 parentIndex=%d 越界（消息总数 %d）", sessionIndex+1, messageIndex+1, parentIndex, messageCount)
	}
	if parentIndex >= messageIndex {
		return fmt.Errorf("第 %d 个会话的第 %d 条消息 parentIndex=%d 必须指向更早的消息", sessionIndex+1, messageIndex+1, parentIndex)
	}
	return nil
}
