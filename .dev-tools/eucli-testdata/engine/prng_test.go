package engine

import "testing"

func TestNewTopicRNGIsDeterministic(t *testing.T) {
	first := NewTopicRNG(20261211, 2, "base")
	second := NewTopicRNG(20261211, 2, "base")
	for index := 0; index < 16; index++ {
		if first.Int64() != second.Int64() {
			t.Fatalf("第 %d 个随机值不一致", index)
		}
	}
}

func TestNewTopicRNGVariesByTopic(t *testing.T) {
	first := NewTopicRNG(20261211, 1, "alpha")
	second := NewTopicRNG(20261211, 1, "beta")
	for index := 0; index < 16; index++ {
		if first.Int64() != second.Int64() {
			return
		}
	}
	t.Fatal("不同主题不应产生完全相同的随机序列")
}

func TestNewTopicRNGVariesByBatch(t *testing.T) {
	first := NewTopicRNG(20261211, 1, "base")
	second := NewTopicRNG(20261211, 2, "base")
	for index := 0; index < 16; index++ {
		if first.Int64() != second.Int64() {
			return
		}
	}
	t.Fatal("不同批次不应产生完全相同的随机序列")
}
