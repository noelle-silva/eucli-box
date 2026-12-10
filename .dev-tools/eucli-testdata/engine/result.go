package engine

// GenerateResult 是一次成功生成的稳定结构化结果。
type GenerateResult struct {
	OK           bool          `json:"ok"`
	OutDir       string        `json:"outDir"`
	DataVersion  string        `json:"dataVersion"`
	BatchIndex   int           `json:"batchIndex"`
	BatchPrefix  string        `json:"batchPrefix"`
	Seed         int64         `json:"seed"`
	Preset       string        `json:"preset"`
	Topics       []string      `json:"topics"`
	AccessKey    string        `json:"accessKey"`
	BaseEntities BaseEntities  `json:"baseEntities"`
	Reports      []TopicReport `json:"reports"`
}

// CleanRequest 是一次安全清理的输入。
type CleanRequest struct {
	OutDir   string
	RepoRoot string
}

// CleanResult 是一次成功清理的稳定结构化结果。
type CleanResult struct {
	OK      bool   `json:"ok"`
	OutDir  string `json:"outDir"`
	Removed bool   `json:"removed"`
}
