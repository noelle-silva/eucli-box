package types

import "strings"

// SessionPermissionMode 是会话级权限档位词表：
//   - strict：本会话内所有白名单工具调用一律先确认；
//   - standard：默认档位，沿用工作区路径围栏、角色直通/询问策略与单工具会话放行；
//   - auto：本会话内跳过路径围栏与角色询问直接放行，仍守角色工具白名单。
type SessionPermissionMode string

const (
	// SessionMetadataPermissionMode 是在会话 metadata 中记录权限档位的键；
	// 缺省（无键）即标准档，恢复标准档时删除该键，不留下冗余占位。
	SessionMetadataPermissionMode = "permissionMode"

	SessionPermissionModeStrict   SessionPermissionMode = "strict"
	SessionPermissionModeStandard SessionPermissionMode = "standard"
	SessionPermissionModeAuto     SessionPermissionMode = "auto"

	DefaultSessionPermissionMode SessionPermissionMode = SessionPermissionModeStandard
)

var sessionPermissionModeOptions = []CapabilityOption{
	{
		Value:       string(SessionPermissionModeStrict),
		Label:       "严格",
		Description: "本会话内所有白名单工具调用一律先确认",
	},
	{
		Value:       string(SessionPermissionModeStandard),
		Label:       "标准",
		Description: "默认档位，按工作区路径围栏与角色策略判断",
	},
	{
		Value:       string(SessionPermissionModeAuto),
		Label:       "全自动",
		Description: "本会话内跳过路径围栏与角色询问直接放行（仅守角色白名单）",
	},
}

// TrimSessionPermissionMode 去除权限档位首尾空白。
func TrimSessionPermissionMode(value SessionPermissionMode) SessionPermissionMode {
	return SessionPermissionMode(strings.TrimSpace(string(value)))
}

// CanonicalSessionPermissionMode 把输入归一为规范权限档位；空串与非法值一律返回空串。
func CanonicalSessionPermissionMode(value SessionPermissionMode) SessionPermissionMode {
	switch TrimSessionPermissionMode(value) {
	case SessionPermissionModeStrict:
		return SessionPermissionModeStrict
	case SessionPermissionModeStandard:
		return SessionPermissionModeStandard
	case SessionPermissionModeAuto:
		return SessionPermissionModeAuto
	default:
		return ""
	}
}

// IsSessionPermissionMode 判定输入是否为词表认可的规范权限档位。
func IsSessionPermissionMode(value SessionPermissionMode) bool {
	return CanonicalSessionPermissionMode(value) != ""
}

// SessionPermissionModeFromSessionMetadata 读取会话生效的权限档位；缺省回标准档。
func SessionPermissionModeFromSessionMetadata(metadata map[string]string) SessionPermissionMode {
	if len(metadata) == 0 {
		return DefaultSessionPermissionMode
	}
	if canonical := CanonicalSessionPermissionMode(SessionPermissionMode(metadata[SessionMetadataPermissionMode])); canonical != "" {
		return canonical
	}
	return DefaultSessionPermissionMode
}

// PutSessionPermissionMode 在会话 metadata 上写入或清除权限档位；
// 空值或标准档一律删除该键，避免落盘冗余默认标记。
func PutSessionPermissionMode(metadata map[string]string, mode SessionPermissionMode) map[string]string {
	canonical := CanonicalSessionPermissionMode(mode)
	if canonical == "" || canonical == DefaultSessionPermissionMode {
		if len(metadata) == 0 {
			return nil
		}
		out := copySessionMetadata(metadata)
		delete(out, SessionMetadataPermissionMode)
		if len(out) == 0 {
			return nil
		}
		return out
	}
	out := copySessionMetadata(metadata)
	out[SessionMetadataPermissionMode] = string(canonical)
	return out
}

// SessionPermissionModeOptions 返回服务端声明的权限档位选项副本，顺序即展示顺序。
func SessionPermissionModeOptions() []CapabilityOption {
	options := make([]CapabilityOption, len(sessionPermissionModeOptions))
	copy(options, sessionPermissionModeOptions)
	return options
}
