package types

const (
	StartupPhaseMigrating    = "migrating"
	StartupPhaseInitializing = "initializing"
	StartupPhaseReady        = "ready"
	StartupPhaseFailed       = "failed"

	StartupStagePreparing       = "preparing"
	StartupStageBackingUp       = "backing_up"
	StartupStageMigrating       = "migrating"
	StartupStageVerifying       = "verifying"
	StartupStageRecovering      = "recovering"
	StartupStageStartingSystems = "starting_systems"
)

// BoxStartupStatus 描述 eucli-box 启动及数据迁移期间的实时进度，
// 供连接端展示进度条，并在 Ready 为 false 时明确阻断业务读写。
type BoxStartupStatus struct {
	Phase          string `json:"phase"`
	Ready          bool   `json:"ready"`
	Stage          string `json:"stage,omitempty"`
	FromVersion    string `json:"fromVersion,omitempty"`
	ToVersion      string `json:"toVersion,omitempty"`
	CurrentStepID  string `json:"currentStepId,omitempty"`
	StepIndex      int    `json:"stepIndex,omitempty"`
	StepTotal      int    `json:"stepTotal,omitempty"`
	FilesCompleted int    `json:"filesCompleted,omitempty"`
	FilesTotal     int    `json:"filesTotal,omitempty"`
	BytesCompleted int64  `json:"bytesCompleted,omitempty"`
	BytesTotal     int64  `json:"bytesTotal,omitempty"`
	Percent        int    `json:"percent,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
}
