// Package engine 是 eucli-testdata 的核心引擎：
// 负责主题与预设注册、生成计划解析、目标目录安全守卫、批次清单、
// 确定性随机源与批次执行。
package engine

import (
	"context"
	"math/rand/v2"
	"time"

	accesssystem "eucli-box/src/access-system"
	datastorage "eucli-box/src/data-storage-system"
	placeholdersystem "eucli-box/src/placeholder-system"
)

// TopicCategory 是主题的业务分类，决定主题在清单与列表中的组织方式。
type TopicCategory string

const (
	// CategoryBase 是必备基底（每次常规生成自动运行）。
	CategoryBase TopicCategory = "base"
	// CategoryCurated 是高质量固化用例。
	CategoryCurated TopicCategory = "curated"
	// CategorySynthetic 是受控随机与压测数据。
	CategorySynthetic TopicCategory = "synthetic"
	// CategoryCustom 是参数化定向手调数据。
	CategoryCustom TopicCategory = "custom"
	// CategoryLegacy 是冻结历史版本与异常样本。
	CategoryLegacy TopicCategory = "legacy"
)

// WriteMode 是生成器管理目标目录的写入模式。
type WriteMode string

const (
	// WriteModeFresh 要求目标目录不存在或为空，直接新建。
	WriteModeFresh WriteMode = "fresh"
	// WriteModeReset 清空生成器产出的目录后重建。
	WriteModeReset WriteMode = "reset"
	// WriteModeAppend 在已有批次清单的目录上增量追加。
	WriteModeAppend WriteMode = "append"
)

// GenerateRequest 是一次生成请求的全部输入。
type GenerateRequest struct {
	OutDir     string
	RepoRoot   string
	Seed       int64
	Preset     string
	Topics     []string
	Mode       WriteMode
	Scale      int
	CustomFile string
	CustomJSON string
}

// SharedState 存放 base/catalog 等主题写入的权威实体标识，
// 供同一批次内后续主题消费；明文访问 Key 只保存在本次运行内存中。
//
// 列表字段收拢阶段二并行主题共享的扩展实体：catalog 负责写入，
// prompts-and-knowledge、rich-render、bulk-sessions 等主题按需消费。
type SharedState struct {
	DefaultProviderID   string
	DefaultModelID      string
	DefaultModelGroupID string
	DefaultRoleID       string
	DefaultAccessKeyID  string
	AccessKeySecret     string

	ProviderIDs   []string
	ModelGroupIDs []string
	RoleIDs       []string
	GroupIDs      []string
	WorkspaceIDs  []string
}

// BatchContext 是单个主题执行时可见的批次上下文。
type BatchContext struct {
	OutDir        string
	RepoRoot      string
	DataVersion   string
	Seed          int64
	BatchIndex    int
	BatchPrefix   string
	Scale         int
	CustomSpecRaw []byte
	RNG           *rand.Rand
	BaseTime      time.Time
	Storage       datastorage.System
	Access        accesssystem.System
	Placeholders  placeholdersystem.System
	State         *SharedState
}

// TopicReport 是单个主题的生成报告。
type TopicReport struct {
	Topic   string         `json:"topic"`
	Summary string         `json:"summary"`
	Counts  map[string]int `json:"counts"`
	Notes   []string       `json:"notes,omitempty"`
}

// Topic 是可插拔的测试数据主题。
type Topic interface {
	Name() string
	Category() TopicCategory
	Description() string
	// StandaloneRaw 为 true 时表示该主题直接写原始历史/异常磁盘结构，
	// 不走常规 base 基底初始化。
	StandaloneRaw() bool
	Generate(ctx context.Context, bc *BatchContext) (TopicReport, error)
}

// Preset 是一组主题的组合，供 CLI 以 --preset 一次性选择。
type Preset struct {
	Name        string
	Description string
	Topics      []string
}
