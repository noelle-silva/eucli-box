package main

import "devtools/eucli-testdata/engine"

// 预设名称是 CLI --preset 的稳定契约。
const (
	presetDevRich        = "dev-rich"
	presetStress         = "stress"
	presetStudioShowcase = "studio-showcase"
)

// init 在包初始化阶段注册自由叠层封装。
// minimal 已由 engine.newDefaultRegistry 预注册，此处不得重复注册。
func init() {
	engine.RegisterPreset(engine.Preset{
		Name:        presetDevRich,
		Description: "日常开发全景：实体骨架、高质量渲染与提示词配置生态",
		Topics:      []string{"catalog", "rich-render", "prompts-and-knowledge"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        presetStress,
		Description: "压测与吞吐：实体骨架与受控随机批量会话",
		Topics:      []string{"catalog", "bulk-sessions"},
	})
	engine.RegisterPreset(engine.Preset{
		Name:        presetStudioShowcase,
		Description: "演示橱窗：实体骨架、高质量渲染、批量会话与提示词生态",
		Topics:      []string{"catalog", "rich-render", "bulk-sessions", "prompts-and-knowledge"},
	})
}
