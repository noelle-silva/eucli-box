package prompts

import (
	"context"
	"fmt"
	"time"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
)

// buildRequestRecords 构造两条带用量与时延指标的模型请求记录样本。
func buildRequestRecords(prefix string, base time.Time) []types.RequestRecord {
	return []types.RequestRecord{
		{
			ID:        prefix + "-request-plan",
			CreatedAt: base.Add(50 * time.Minute),
			Method:    "POST",
			URL:       "https://api.anthropic.example/v1/messages",
			Headers: map[string]string{
				"content-type":      "application/json",
				"anthropic-version": "2023-06-01",
			},
			Body:           `{"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":"请给出两阶段测试数据生成计划"}]}`,
			ResponseStatus: 200,
			ResponseHeaders: map[string][]string{
				"content-type": []string{"application/json"},
			},
			ResponseBody: `{"id":"msg_testdata_plan","usage":{"input_tokens":1280,"output_tokens":356},"content":[{"type":"text","text":"先铺设实体骨架，再生成提示词与任务数据。"}]}`,
			DurationMs:   1820,
		},
		{
			ID:        prefix + "-request-review",
			CreatedAt: base.Add(55 * time.Minute),
			Method:    "POST",
			URL:       "https://api.openai.example/v1/chat/completions",
			Headers: map[string]string{
				"content-type": "application/json",
			},
			Body:           `{"model":"gpt-5.5","messages":[{"role":"user","content":"请审校这份数据集的命名一致性"}]}`,
			ResponseStatus: 200,
			ResponseHeaders: map[string][]string{
				"content-type": []string{"application/json"},
			},
			ResponseBody: `{"id":"chatcmpl_testdata_review","usage":{"prompt_tokens":864,"completion_tokens":192,"total_tokens":1056},"choices":[{"message":{"role":"assistant","content":"命名一致，批次前缀清晰可辨。"}}]}`,
			DurationMs:   960,
		},
	}
}

// saveRequestRecords 逐条追加记录；同一条记录重复写入时索引按 ID 去重。
func saveRequestRecords(ctx context.Context, bc *engine.BatchContext, records []types.RequestRecord) (int, error) {
	for _, record := range records {
		if _, err := bc.Storage.AppendRequestRecord(ctx, record); err != nil {
			return 0, fmt.Errorf("写入请求记录 %s 失败：%w", record.ID, err)
		}
	}
	return len(records), nil
}
