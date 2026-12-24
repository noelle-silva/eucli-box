package toolcalling

import (
	"strings"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

const (
	capabilityPermissionAllowed    = "allowed"
	capabilityPermissionUndeclared = "undeclared"
	capabilityPermissionDenied     = "denied"
)

// capabilityPermissionDecision 是工具能力权限中间层的统一裁决结论。
type capabilityPermissionDecision struct {
	Allowed bool
	Status  string
	Message string
}

// evaluateToolCapabilityPermission 是工具能力的唯一权限中间层：
// 不区分该能力是「启动时宿主注入」还是「运行中工具主动索取」，
// 统一按「已声明 + 未被用户显式关闭」裁决放行或拒绝。
func evaluateToolCapabilityPermission(tool types.ToolDefinition, capability string, access string) capabilityPermissionDecision {
	capability = strings.TrimSpace(capability)
	access = strings.TrimSpace(access)
	if !types.ToolDeclaresCapability(tool, capability, access) {
		return capabilityPermissionDecision{
			Allowed: false,
			Status:  capabilityPermissionUndeclared,
			Message: "工具未声明此能力：" + capability + ":" + access,
		}
	}
	if !types.ToolCapabilityGranted(tool, capability, access) {
		return capabilityPermissionDecision{
			Allowed: false,
			Status:  capabilityPermissionDenied,
			Message: toolcontrol.CapabilityDeniedMessage,
		}
	}
	return capabilityPermissionDecision{
		Allowed: true,
		Status:  capabilityPermissionAllowed,
	}
}

// validateToolCapabilityGrants 校验用户提交的能力开关表：
// 所有工具自己声明过的标准能力（无论注入型还是索取型）均接受开关控制；
// 工具未声明的能力键一律拒绝。
func validateToolCapabilityGrants(tool types.ToolDefinition, grants map[string]bool) error {
	for key := range grants {
		normalized := strings.TrimSpace(key)
		if normalized == "" {
			continue
		}
		declared := false
		for _, capability := range tool.Capabilities {
			if types.ToolCapabilityGrantKey(capability.ID, capability.Access) == normalized {
				declared = true
				break
			}
		}
		if !declared {
			return toolInvalid("tool capability grant is not declared by the tool: "+normalized, nil)
		}
	}
	return nil
}
