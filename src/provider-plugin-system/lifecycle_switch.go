package providerplugin

import (
	"context"

	"eucli-box/pkg/types"
)

func (s *system) EnablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error) {
	record, err := s.findRecord(ctx, pluginID)
	if err != nil {
		return types.ProviderPluginView{}, err
	}
	if record.status != types.ProviderPluginStatusActive {
		return types.ProviderPluginView{}, pluginInvalid(nonEmpty(record.statusMessage, "provider plugin is unavailable"), nil)
	}
	activity := s.activityFor(record.manifest.ID)
	if !activity.tryBeginLifecycle() {
		return types.ProviderPluginView{}, pluginInvalid("供应商插件正在切换启停状态，请稍后再试", nil)
	}
	defer activity.endLifecycle()

	if activity.runningSnapshot() != nil {
		return types.ProviderPluginView{}, pluginInvalid("供应商插件正在安装或更新，完成后再切换启停", nil)
	}
	if err := s.savePluginState(ctx, record.manifest.ID, pluginState{Enabled: true}); err != nil {
		return types.ProviderPluginView{}, err
	}
	s.setFailure(record.manifest.ID, "")
	if record.manifest.Hosting.Resident && record.manifest.Hosting.Start == types.ProviderPluginStartBoot {
		if _, err := s.ensureResidentSession(ctx, record); err != nil {
			s.setFailure(record.manifest.ID, err.Error())
		}
	}
	return s.LoadPlugin(ctx, record.manifest.ID)
}

func (s *system) DisablePlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error) {
	record, err := s.findRecord(ctx, pluginID)
	if err != nil {
		return types.ProviderPluginView{}, err
	}
	targetID := record.locatorID()
	activity := s.activityFor(targetID)
	if !activity.tryBeginLifecycle() {
		return types.ProviderPluginView{}, pluginInvalid("供应商插件正在切换启停状态，请稍后再试", nil)
	}
	defer activity.endLifecycle()

	if activity.runningSnapshot() != nil {
		return types.ProviderPluginView{}, pluginInvalid("供应商插件正在安装或更新，完成后再切换启停", nil)
	}
	if err := s.savePluginState(ctx, targetID, pluginState{Enabled: false}); err != nil {
		return types.ProviderPluginView{}, err
	}
	stopCtx, cancel := context.WithTimeout(ctx, s.updateWaitTimeout)
	defer cancel()
	_ = activity.waitForIdle(stopCtx)
	_ = s.stopResidentSession(stopCtx, targetID)
	return s.LoadPlugin(ctx, targetID)
}
