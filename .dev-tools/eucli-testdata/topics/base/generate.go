package base

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"devtools/eucli-testdata/engine"
	"eucli-box/pkg/types"
	datastorage "eucli-box/src/data-storage-system"
)

// Generate 在 fresh/reset 批次创建基底；在 append 批次幂等复用既有基底。
func (topic *Topic) Generate(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if bc == nil {
		return engine.TopicReport{}, errors.New("批次上下文不能为空")
	}
	if bc.State == nil {
		return engine.TopicReport{}, errors.New("批次共享状态不能为空")
	}
	if bc.Storage == nil || bc.Access == nil {
		return engine.TopicReport{}, errors.New("批次上下文缺少存储或访问系统")
	}
	if bc.State.DefaultProviderID != "" {
		return topic.reuse(ctx, bc)
	}
	if bc.BatchIndex > 1 {
		return engine.TopicReport{}, fmt.Errorf("批次 %s 为增量追加，但批次清单中没有可复用的基底实体；请使用 --reset 重建", bc.BatchPrefix)
	}
	return topic.create(ctx, bc)
}

func (topic *Topic) create(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	version := datastorage.StorageVersion{
		Version:   bc.DataVersion,
		CreatedAt: bc.BaseTime,
		UpdatedAt: bc.BaseTime,
	}
	if err := datastorage.WriteStorageVersion(ctx, bc.OutDir, version); err != nil {
		return engine.TopicReport{}, fmt.Errorf("写入数据版本事实失败：%w", err)
	}
	if err := bc.Storage.Initialize(ctx); err != nil {
		return engine.TopicReport{}, fmt.Errorf("初始化数据存储布局失败：%w", err)
	}
	createdKey, err := bc.Access.CreateKey(ctx, accessKeyName, nil)
	if err != nil {
		return engine.TopicReport{}, fmt.Errorf("创建基底访问 Key 失败：%w", err)
	}
	if err := bc.Storage.SaveProvider(ctx, baseProvider(bc.BaseTime)); err != nil {
		return engine.TopicReport{}, fmt.Errorf("写入基底供应商失败：%w", err)
	}
	if _, err := bc.Storage.SaveModelGroups(ctx, []types.ModelGroup{baseModelGroup(bc.BaseTime)}); err != nil {
		return engine.TopicReport{}, fmt.Errorf("写入基底模型组失败：%w", err)
	}
	if err := bc.Storage.SaveRole(ctx, baseRole(bc.BaseTime)); err != nil {
		return engine.TopicReport{}, fmt.Errorf("写入基底角色失败：%w", err)
	}
	bc.State.DefaultProviderID = providerID
	bc.State.DefaultModelID = modelID
	bc.State.DefaultModelGroupID = modelGroupID
	bc.State.DefaultRoleID = roleID
	bc.State.DefaultAccessKeyID = createdKey.ID
	bc.State.AccessKeySecret = createdKey.PlainKey
	return engine.TopicReport{
		Topic:   "base",
		Summary: "已创建必备基底：供应商、模型组、角色与长期访问 Key",
		Counts: map[string]int{
			"providers":   1,
			"modelGroups": 1,
			"roles":       1,
			"accessKeys":  1,
		},
		Notes: []string{"基底访问 Key 名称：" + accessKeyName},
	}, nil
}

func (topic *Topic) reuse(ctx context.Context, bc *engine.BatchContext) (engine.TopicReport, error) {
	if err := requireBaseState(bc.State); err != nil {
		return engine.TopicReport{}, err
	}
	if err := verifyStorageVersion(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	if err := verifyProvider(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	if err := verifyRole(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	if err := verifyModelGroup(ctx, bc); err != nil {
		return engine.TopicReport{}, err
	}
	plainKey, err := revealAccessKey(ctx, bc)
	if err != nil {
		return engine.TopicReport{}, err
	}
	bc.State.AccessKeySecret = plainKey
	return engine.TopicReport{
		Topic:   "base",
		Summary: "复用既有必备基底，未重复创建实体",
		Counts: map[string]int{
			"providers":   0,
			"modelGroups": 0,
			"roles":       0,
			"accessKeys":  0,
		},
		Notes: []string{"已复用既有基底实体与访问 Key"},
	}, nil
}

func requireBaseState(state *engine.SharedState) error {
	if state.DefaultProviderID == "" || state.DefaultModelID == "" ||
		state.DefaultModelGroupID == "" || state.DefaultRoleID == "" ||
		state.DefaultAccessKeyID == "" {
		return errors.New("批次清单 baseEntities 不完整，无法复用基底；请使用 --reset 重建")
	}
	return nil
}

func verifyStorageVersion(ctx context.Context, bc *engine.BatchContext) error {
	version, exists, err := datastorage.ReadStorageVersion(ctx, bc.OutDir)
	if err != nil {
		return fmt.Errorf("复用基底失败：读取数据版本事实失败（请使用 --reset 重建）：%w", err)
	}
	if !exists {
		return errors.New("复用基底失败：目标目录缺少 .meta/version.json（请使用 --reset 重建）")
	}
	if version.Version != bc.DataVersion {
		return fmt.Errorf("复用基底失败：数据版本事实为 %s，与当前仓库数据版本 %s 不一致（请使用 --reset 重建）", version.Version, bc.DataVersion)
	}
	return nil
}

func verifyProvider(ctx context.Context, bc *engine.BatchContext) error {
	provider, err := bc.Storage.LoadProvider(ctx, bc.State.DefaultProviderID)
	if err != nil {
		return fmt.Errorf("复用基底失败：供应商 %s 读取失败（请使用 --reset 重建）：%w", bc.State.DefaultProviderID, err)
	}
	if !providerHasRegisteredModel(provider, bc.State.DefaultModelID) {
		return fmt.Errorf("复用基底失败：供应商 %s 缺少登记模型 %s（请使用 --reset 重建）", bc.State.DefaultProviderID, bc.State.DefaultModelID)
	}
	return nil
}

func verifyRole(ctx context.Context, bc *engine.BatchContext) error {
	if _, err := bc.Storage.LoadRole(ctx, bc.State.DefaultRoleID); err != nil {
		return fmt.Errorf("复用基底失败：角色 %s 读取失败（请使用 --reset 重建）：%w", bc.State.DefaultRoleID, err)
	}
	return nil
}

func verifyModelGroup(ctx context.Context, bc *engine.BatchContext) error {
	groups, err := bc.Storage.LoadModelGroups(ctx)
	if err != nil {
		return fmt.Errorf("复用基底失败：读取模型组失败（请使用 --reset 重建）：%w", err)
	}
	for _, group := range groups {
		if group.ID != bc.State.DefaultModelGroupID {
			continue
		}
		if !groupHasMember(group, bc.State.DefaultProviderID, bc.State.DefaultModelID) {
			return fmt.Errorf("复用基底失败：模型组 %s 缺少成员 %s/%s（请使用 --reset 重建）", group.ID, bc.State.DefaultProviderID, bc.State.DefaultModelID)
		}
		return nil
	}
	return fmt.Errorf("复用基底失败：模型组 %s 不存在（请使用 --reset 重建）", bc.State.DefaultModelGroupID)
}

func revealAccessKey(ctx context.Context, bc *engine.BatchContext) (string, error) {
	keys, err := bc.Access.ListKeys(ctx)
	if err != nil {
		return "", fmt.Errorf("复用基底失败：读取长期 Key 失败（请使用 --reset 重建）：%w", err)
	}
	for _, key := range keys {
		if key.ID != bc.State.DefaultAccessKeyID {
			continue
		}
		if !key.Enabled {
			return "", errors.New("复用基底失败：基底访问 Key 已被禁用（请使用 --reset 重建）")
		}
		plainKey, err := bc.Access.RevealKey(ctx, key.ID)
		if err != nil {
			return "", fmt.Errorf("复用基底失败：读取基底访问 Key 明文失败（请使用 --reset 重建）：%w", err)
		}
		if strings.TrimSpace(plainKey) == "" {
			return "", errors.New("复用基底失败：基底访问 Key 明文为空（请使用 --reset 重建）")
		}
		return plainKey, nil
	}
	return "", fmt.Errorf("复用基底失败：基底访问 Key %s 不存在（请使用 --reset 重建）", bc.State.DefaultAccessKeyID)
}

func providerHasRegisteredModel(provider types.Provider, targetModelID string) bool {
	for _, model := range provider.RegisteredModels {
		if model.ID == targetModelID {
			return true
		}
	}
	return false
}

func groupHasMember(group types.ModelGroup, targetProviderID string, targetModelID string) bool {
	for _, model := range group.Models {
		for _, member := range model.Members {
			if member.ProviderID == targetProviderID && member.ModelID == targetModelID {
				return true
			}
		}
	}
	return false
}
