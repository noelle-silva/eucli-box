package legacymigration

import "fmt"

// 本文件是历史迁移样本的唯一字节事实源。
//
// 所有内容刻意冻结在 1.0.0 现场：版本号、时间戳、迁移运行 ID 全部使用确定常量，
// 严禁随当前 schema 或业务版本演进同步修改。真实迁移系统的契约对齐如下：
//   - 数据版本事实：<数据目录>/.meta/version.json；
//   - 旧式计数器：<数据目录>/.meta/counter.json；
//   - 迁移工作区：数据目录的兄弟目录 <数据目录名>.migration；
//   - 未完成迁移记录：<工作区>/process.json；
//   - 备份现场：<工作区>/backup/run-<runID>/manifest.json 与 data/ 下的备份文件。

const (
	frozenRoleID    = "td-legacy-role"
	frozenSessionID = "td-legacy-session"
	frozenRunID     = "20240101T000000.000000000Z"

	frozenVersionPath = ".meta/version.json"
	frozenCounterPath = ".meta/counter.json"

	frozenBackupRunDir     = "backup/run-" + frozenRunID
	frozenBackupDataDir    = frozenBackupRunDir + "/data"
	frozenBackupManifest   = frozenBackupRunDir + "/manifest.json"
	frozenDataMigrationDir = ".migration"
)

// sceneFile 是一份冻结快照中的单个文件：
// path 一律以 / 分隔并相对场景根，content 逐字节冻结。
type sceneFile struct {
	path    string
	content string
}

// variantScene 是一个隔离变体的完整冻结现场。
// dataFiles 相对数据目录；workspaceFiles 相对 <数据目录>.migration 工作区。
type variantScene struct {
	dataFiles      []sceneFile
	workspaceFiles []sceneFile
}

func buildScene(variant string) (variantScene, error) {
	switch variant {
	case variantV1Clean:
		return variantScene{dataFiles: cleanDataFiles()}, nil
	case variantCorruptVersion:
		return variantScene{dataFiles: corruptVersionDataFiles()}, nil
	case variantCorruptBackup:
		return corruptBackupScene(), nil
	case variantV130Clean:
		return variantScene{dataFiles: v130CleanDataFiles()}, nil
	default:
		return variantScene{}, fmt.Errorf("未知的 legacy-migration 样本变体 %q", variant)
	}
}

// v130CleanDataFiles 是冻结的 v1.3.0 待升级数据区：
// 模拟 0.1.41 遗留的缺失 connectionMode 供应商文件，可直接作为 1.3.0 → 1.4.0 真实升级输入。
func v130CleanDataFiles() []sceneFile {
	return []sceneFile{
		{path: frozenVersionPath, content: frozenV130VersionJSON},
		{path: "providers/td-legacy-openai/data.json", content: frozenV130OpenAIProviderJSON},
		{path: "providers/td-legacy-anthropic/data.json", content: frozenV130AnthropicProviderJSON},
		{path: "providers/order.json", content: frozenV130ProviderOrderJSON},
		{path: "roles/td-v130-role/data.json", content: frozenV130RoleJSON},
		{path: "sessions/roles/td-v130-role/td-v130-session/data.json", content: frozenV130SessionJSON},
	}
}

// cleanDataFiles 是默认干净样本：可被当前数据存储系统直接读出历史版本事实。
func cleanDataFiles() []sceneFile {
	return legacyDataFiles(frozenCleanVersionJSON, frozenCleanCounterJSON)
}

// corruptVersionDataFiles 保留最小历史数据布局，只把版本事实替换为刻意截断的坏 JSON。
func corruptVersionDataFiles() []sceneFile {
	return legacyDataFiles(frozenCorruptVersionJSON, frozenCleanCounterJSON)
}

// legacyDataFiles 组合最小历史数据区：版本事实、旧式计数器、角色与会话样本。
func legacyDataFiles(versionJSON string, counterJSON string) []sceneFile {
	return []sceneFile{
		{path: frozenVersionPath, content: versionJSON},
		{path: frozenCounterPath, content: counterJSON},
		{path: "roles/" + frozenRoleID + "/data.json", content: frozenRoleJSON},
		{path: "sessions/roles/" + frozenRoleID + "/" + frozenSessionID + "/data.json", content: frozenSessionJSON},
	}
}

// corruptBackupScene 模拟中断在 1.1.0 的迁移现场：
// 数据目录已推进一级，工作区残留未完成 process.json 与刻意破坏校验值的备份清单。
func corruptBackupScene() variantScene {
	return variantScene{
		dataFiles: legacyDataFiles(frozenPartialVersionJSON, frozenPartialCounterJSON),
		workspaceFiles: []sceneFile{
			{path: "process.json", content: frozenInterruptedProcessJSON},
			{path: frozenBackupManifest, content: frozenCorruptManifestJSON},
			{path: frozenBackupDataDir + "/" + frozenVersionPath, content: frozenCleanVersionJSON},
			{path: frozenBackupDataDir + "/" + frozenCounterPath, content: frozenCleanCounterJSON},
		},
	}
}

// frozenCleanVersionJSON 是冻结的干净 1.0.0 版本事实。
// 时间戳为确定常量，绝不使用动态时钟。
const frozenCleanVersionJSON = `{
  "version": "1.0.0",
  "createdAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:00:00Z"
}
`

// frozenCleanCounterJSON 是冻结的旧式计数器，迁移链第一步要求 count == 0。
const frozenCleanCounterJSON = `{
  "count": 0
}
`

// frozenCorruptVersionJSON 是刻意截断的坏 JSON：
// 用于验证启动期显式拦截，绝不静默覆盖损坏的版本事实。
const frozenCorruptVersionJSON = `{
  "version": "1.0.0",
  "createdAt": "2024-01-01T00:00:00Z"
`

// frozenPartialVersionJSON 是迁移中断在第一级之后的 1.1.0 版本事实。
const frozenPartialVersionJSON = `{
  "version": "1.1.0",
  "createdAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:10:00Z"
}
`

// frozenPartialCounterJSON 是迁移第一步完成后的计数器现场。
const frozenPartialCounterJSON = `{
  "count": 1
}
`

// frozenRoleJSON 是冻结的最小旧版角色样本。
const frozenRoleJSON = `{
  "id": "td-legacy-role",
  "name": "冻结旧版角色",
  "description": "legacy-migration 冻结 1.0.0 样本角色",
  "prompts": [
    {
      "id": "td-legacy-prompt",
      "role": "system",
      "content": "你是冻结在 1.0.0 的旧版角色样本。",
      "order": 0,
      "createdAt": "2024-01-01T00:00:00Z",
      "updatedAt": "2024-01-01T00:00:00Z"
    }
  ],
  "modelConfig": {
    "candidates": [],
    "defaultCandidateId": "",
    "temperature": 0
  },
  "createdAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:00:00Z"
}
`

// frozenSessionJSON 是冻结的最小旧版角色会话样本。
const frozenSessionJSON = `{
  "id": "td-legacy-session",
  "roleId": "td-legacy-role",
  "title": "冻结旧版会话",
  "status": "idle",
  "version": 1,
  "messages": [
    {
      "id": "td-legacy-message",
      "type": "user",
      "content": "这是一条冻结在 1.0.0 的旧版会话消息。",
      "createdAt": "2024-01-01T00:00:00Z",
      "updatedAt": "2024-01-01T00:00:00Z"
    }
  ],
  "createdAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:00:00Z",
  "lastActive": "2024-01-01T00:00:00Z"
}
`

// frozenInterruptedProcessJSON 是符合真实迁移系统 processRecord 契约的中断记录：
// 第一级已核对通过、第二级尚未开始，进程在写下一份记录前中断。
const frozenInterruptedProcessJSON = `{
  "schemaVersion": 1,
  "fromVersion": "1.0.0",
  "targetVersion": "1.2.0",
  "stepIDs": [
    "1.0.0-to-1.1.0",
    "1.1.0-to-1.2.0"
  ],
  "currentIndex": 1,
  "stepResults": [
    {
      "stepID": "1.0.0-to-1.1.0",
      "phase": "verified",
      "dataVersionWritten": "1.1.0",
      "checkedAt": "2024-01-01T00:10:00Z"
    }
  ],
  "backup": {
    "runID": "20240101T000000.000000000Z",
    "manifest": "backup/run-20240101T000000.000000000Z/manifest.json",
    "verified": true
  },
  "directive": "continue",
  "startedAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:10:00Z"
}
`

// frozenCorruptManifestJSON 是刻意破坏校验值的备份清单：
// 每条 sha256 都不是合法的 64 位十六进制摘要，恢复时必须显式报恢复失败。
const frozenCorruptManifestJSON = `{
  "schemaVersion": 1,
  "files": [
    {
      "path": ".meta/version.json",
      "sizeBytes": 104,
      "sha256": "deliberately-corrupted"
    },
    {
      "path": ".meta/counter.json",
      "sizeBytes": 17,
      "sha256": "deliberately-corrupted"
    }
  ],
  "totalBytes": 121,
  "createdAt": "2024-01-01T00:00:00Z"
}
`

// frozenV130VersionJSON 是冻结的 1.3.0 版本事实，供 1.3.0 → 1.4.0 迁移验收使用。
const frozenV130VersionJSON = `{
  "version": "1.3.0",
  "createdAt": "2026-01-01T00:00:00Z",
  "updatedAt": "2026-01-01T00:00:00Z"
}
`

// frozenV130OpenAIProviderJSON 是刻意缺少 connectionMode 的 1.3.0 遗留 OpenAI 供应商。
const frozenV130OpenAIProviderJSON = `{
  "id": "td-legacy-openai",
  "name": "遗留 v1.3.0 OpenAI 供应商",
  "baseUrl": "https://api.openai.example/v1",
  "protocol": "openai",
  "apiKeyStrategy": "sequential",
  "apiKeys": [
    {
      "id": "td-legacy-key-openai",
      "name": "遗留占位密钥",
      "key": "sk-testdata-v130-openai-placeholder",
      "enabled": true,
      "weight": 1,
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "registeredModels": [
    {
      "id": "td-legacy-gpt",
      "sourceModelId": "gpt-5.5",
      "protocol": "openai",
      "supportsReasoning": true,
      "defaultReasoningEffort": "medium",
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "createdAt": "2026-01-01T00:00:00Z",
  "updatedAt": "2026-01-01T00:00:00Z"
}
`

// frozenV130AnthropicProviderJSON 是刻意缺少 connectionMode 的 1.3.0 遗留 Anthropic 供应商。
const frozenV130AnthropicProviderJSON = `{
  "id": "td-legacy-anthropic",
  "name": "遗留 v1.3.0 Anthropic 供应商",
  "baseUrl": "https://api.anthropic.example/v1",
  "protocol": "anthropic_latest",
  "apiKeyStrategy": "sequential",
  "apiKeys": [
    {
      "id": "td-legacy-key-anthropic",
      "name": "遗留占位密钥",
      "key": "sk-ant-testdata-v130-placeholder",
      "enabled": true,
      "weight": 1,
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "registeredModels": [
    {
      "id": "td-legacy-claude",
      "sourceModelId": "claude-sonnet-5-5",
      "protocol": "anthropic_latest",
      "supportsReasoning": true,
      "defaultReasoningEffort": "high",
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "createdAt": "2026-01-01T00:00:00Z",
  "updatedAt": "2026-01-01T00:00:00Z"
}
`

const frozenV130ProviderOrderJSON = `{
  "ids": [
    "td-legacy-openai",
    "td-legacy-anthropic"
  ]
}
`

const frozenV130RoleJSON = `{
  "id": "td-v130-role",
  "name": "v1.3.0 迁移验收角色",
  "description": "legacy-v130 冻结角色样本",
  "prompts": [
    {
      "id": "td-v130-prompt",
      "role": "system",
      "content": "你是冻结在 1.3.0 的迁移验收角色。",
      "order": 0,
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "modelConfig": {
    "candidates": [],
    "defaultCandidateId": "",
    "temperature": 0.2
  },
  "createdAt": "2026-01-01T00:00:00Z",
  "updatedAt": "2026-01-01T00:00:00Z"
}
`

const frozenV130SessionJSON = `{
  "id": "td-v130-session",
  "roleId": "td-v130-role",
  "title": "v1.3.0 迁移前历史会话",
  "status": "idle",
  "version": 1,
  "messages": [
    {
      "id": "td-v130-msg-1",
      "type": "user",
      "content": "这是 1.3.0 升级前留存的历史消息。",
      "createdAt": "2026-01-01T00:00:00Z",
      "updatedAt": "2026-01-01T00:00:00Z"
    }
  ],
  "createdAt": "2026-01-01T00:00:00Z",
  "updatedAt": "2026-01-01T00:00:00Z",
  "lastActive": "2026-01-01T00:00:00Z"
}
`
