package modelprovider

import (
	"strings"

	"eucli-box/pkg/types"
)

// modelToolDescriptionForRequest 按调用方声明选择工具描述的落成方式：
// raw 为 true 时原样保真，不附加任何本系统约定的调用模式说明。
func modelToolDescriptionForRequest(tool types.ToolDefinition, raw bool) string {
	if raw {
		return tool.Description
	}
	return modelToolDescription(tool)
}

func modelToolDescription(tool types.ToolDefinition) string {
	description := types.ToolPromptDescription(tool)
	mode := types.CleanToolInvocationMode(tool.DefaultInvocationMode)
	if mode != types.ToolInvocationModeAsync {
		return description
	}
	description = strings.TrimSpace(description)
	if description == "" {
		return "Default invocation mode: async."
	}
	return description + "\nDefault invocation mode: async."
}
