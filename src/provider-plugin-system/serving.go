package providerplugin

import (
	"strings"

	"eucli-box/pkg/types"
)

// acquireServing 是供应商插件全部能力调用的统一服役闸门：
// 停用、不可用或更新中一律拒绝，通过后调用方必须配对调用 releaseServing。
func (s *system) acquireServing(record pluginRecord) (disabled bool, blocked string) {
	if !record.enabled {
		return true, ""
	}
	if record.status != types.ProviderPluginStatusActive {
		return false, nonEmpty(record.statusMessage, "provider plugin is unavailable")
	}
	return false, s.activityFor(record.manifest.ID).acquire()
}

func (s *system) releaseServing(pluginID string) {
	s.activityFor(pluginID).release()
}

func nonEmpty(value string, fallback string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	return fallback
}
