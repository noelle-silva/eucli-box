package main

import "devtools/eucli-testdata/presets"

// 预设名称是 CLI --preset 的稳定契约；实际注册由 devtools/eucli-testdata/presets 统一承担。
const (
	presetDevRich              = presets.DevRich
	presetStress               = presets.Stress
	presetStudioShowcase       = presets.StudioShowcase
	presetProviderPluginsReady = presets.ProviderPluginsReady
	presetMigrationHeavyV130   = presets.MigrationHeavyV130
)
