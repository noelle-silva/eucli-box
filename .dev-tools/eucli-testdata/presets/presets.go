// Package presets 集中声明并注册 eucli-testdata 的标准自由叠层预设，
// 供 eucli-testdata CLI 与 dev-preview 等工具共享单一权威定义。
package presets

import "devtools/eucli-testdata/engine"

// 标准预设名称，同时是 CLI --preset 的稳定契约。
const (
	Minimal              = "minimal"
	DevRich              = "dev-rich"
	Stress               = "stress"
	StudioShowcase       = "studio-showcase"
	ProviderPluginsReady = "provider-plugins-ready"
	MigrationHeavyV130   = "migration-heavy-v130"
)

// init 在包初始化阶段注册自由叠层封装。
// minimal 已由 engine.newDefaultRegistry 预注册，此处不得重复注册。
func init() {
	engine.RegisterPreset(engine.Preset{
		Name:        DevRich,
		Description: "日常开发全景：实体骨架、高质量渲染与提示词配置生态",
		Topics:      []string{"catalog", "rich-render", "prompts-and-knowledge"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        Stress,
		Description: "压测与吞吐：实体骨架与受控随机批量会话",
		Topics:      []string{"catalog", "bulk-sessions"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        StudioShowcase,
		Description: "演示橱窗：实体骨架、高质量渲染、批量会话与提示词生态",
		Topics:      []string{"catalog", "rich-render", "bulk-sessions", "prompts-and-knowledge"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        ProviderPluginsReady,
		Description: "双模供应商与插件就绪态：实体骨架、API 与插件双模供应商及插件状态登记项",
		Topics:      []string{"catalog", "provider-plugins"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        MigrationHeavyV130,
		Description: "重负载 v1.3.0 迁移压测现场：待升级 v1.3.0 数据区叠加海量无关文件与多 MB 大文件",
		Topics:      []string{"legacy-v130-heavy"},
	})
}
