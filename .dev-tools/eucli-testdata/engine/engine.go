package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	accesssystem "eucli-box/src/access-system"
	datastorage "eucli-box/src/data-storage-system"
	placeholdersystem "eucli-box/src/placeholder-system"
)

// baseTimeEpoch 是确定性基准时间；每批在此基础上增加 24 小时。
var baseTimeEpoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// Generate 使用全局默认注册表执行一次生成。
func Generate(ctx context.Context, request GenerateRequest) (GenerateResult, error) {
	return GenerateWithRegistry(ctx, DefaultRegistry, request)
}

// GenerateWithRegistry 使用指定注册表执行一次生成。
func GenerateWithRegistry(ctx context.Context, registry *Registry, request GenerateRequest) (result GenerateResult, err error) {
	if err := ctx.Err(); err != nil {
		return GenerateResult{}, fmt.Errorf("生成已取消：%w", err)
	}
	if registry == nil {
		return GenerateResult{}, errors.New("主题注册表不能为空")
	}
	request, err = normalizeGenerateRequest(request)
	if err != nil {
		return GenerateResult{}, err
	}
	repoRoot, err := ResolveRepoRoot(request.RepoRoot)
	if err != nil {
		return GenerateResult{}, err
	}
	dataVersion, err := LoadDataVersion(repoRoot)
	if err != nil {
		return GenerateResult{}, err
	}
	plan, err := registry.ResolvePlan(request)
	if err != nil {
		return GenerateResult{}, err
	}
	standaloneRaw := plan[0].StandaloneRaw()
	if standaloneRaw && request.Mode == WriteModeAppend {
		return GenerateResult{}, errors.New("原始落盘主题不支持 --append 增量追加；请使用 fresh 或 --reset 在独立目录生成")
	}
	outDir, err := ResolveSafeOutDir(request.OutDir, repoRoot)
	if err != nil {
		return GenerateResult{}, err
	}
	customRaw, err := loadCustomSpec(request)
	if err != nil {
		return GenerateResult{}, err
	}
	previous, created, err := prepareOutDir(outDir, request.Mode)
	if err != nil {
		return GenerateResult{}, err
	}
	if created {
		defer func() {
			if err != nil {
				_ = os.RemoveAll(outDir)
			}
		}()
	}
	batchIndex := 1
	state := &SharedState{}
	if request.Mode == WriteModeAppend {
		if previous.DataVersion != dataVersion {
			return GenerateResult{}, fmt.Errorf("目标目录数据版本为 %s，与当前仓库数据版本 %s 不一致，无法增量追加；请使用 --reset 重建", previous.DataVersion, dataVersion)
		}
		batchIndex = len(previous.Batches) + 1
		state = stateFromBaseEntities(previous.BaseEntities)
	}
	var (
		storage      datastorage.System
		access       accesssystem.System
		placeholders placeholdersystem.System
	)
	if !standaloneRaw {
		storage, err = datastorage.NewSystem(datastorage.Config{RootDir: outDir})
		if err != nil {
			return GenerateResult{}, fmt.Errorf("初始化数据存储系统失败：%w", err)
		}
		access, err = accesssystem.NewSystem(outDir)
		if err != nil {
			return GenerateResult{}, fmt.Errorf("初始化访问控制系统失败：%w", err)
		}
		placeholders, err = placeholdersystem.NewSystem(placeholdersystem.Config{RootDir: outDir})
		if err != nil {
			return GenerateResult{}, fmt.Errorf("初始化占位符系统失败：%w", err)
		}
	}
	env := batchEnv{
		outDir:       outDir,
		repoRoot:     repoRoot,
		dataVersion:  dataVersion,
		seed:         request.Seed,
		batchIndex:   batchIndex,
		batchPrefix:  fmt.Sprintf("b%03d", batchIndex),
		scale:        request.Scale,
		customRaw:    customRaw,
		baseTime:     baseTimeEpoch.Add(time.Duration(batchIndex) * 24 * time.Hour),
		storage:      storage,
		access:       access,
		placeholders: placeholders,
		state:        state,
	}
	reports, topicNames, counts, err := env.run(ctx, plan)
	if err != nil {
		return GenerateResult{}, err
	}
	if !standaloneRaw {
		if err := storage.RebuildIndexes(ctx); err != nil {
			return GenerateResult{}, fmt.Errorf("重建数据索引失败：%w", err)
		}
	}
	batch := ManifestBatch{
		BatchIndex:  batchIndex,
		BatchPrefix: env.batchPrefix,
		Mode:        string(request.Mode),
		Seed:        request.Seed,
		Preset:      request.Preset,
		Topics:      topicNames,
		Counts:      counts,
	}
	batches := []ManifestBatch{batch}
	if request.Mode == WriteModeAppend {
		batches = append(append([]ManifestBatch{}, previous.Batches...), batch)
	}
	manifest := Manifest{
		Tool:          ToolName,
		SchemaVersion: manifestSchema,
		DataVersion:   dataVersion,
		Batches:       batches,
		BaseEntities:  baseEntitiesFromState(state),
	}
	if err := WriteManifest(outDir, manifest); err != nil {
		return GenerateResult{}, err
	}
	result = GenerateResult{
		OK:           true,
		OutDir:       outDir,
		DataVersion:  dataVersion,
		BatchIndex:   batchIndex,
		BatchPrefix:  env.batchPrefix,
		Seed:         request.Seed,
		Preset:       request.Preset,
		Topics:       topicNames,
		AccessKey:    state.AccessKeySecret,
		BaseEntities: baseEntitiesFromState(state),
		Reports:      reports,
	}
	return result, nil
}

type batchEnv struct {
	outDir       string
	repoRoot     string
	dataVersion  string
	seed         int64
	batchIndex   int
	batchPrefix  string
	scale        int
	customRaw    []byte
	baseTime     time.Time
	storage      datastorage.System
	access       accesssystem.System
	placeholders placeholdersystem.System
	state        *SharedState
}

func (env batchEnv) run(ctx context.Context, plan []Topic) ([]TopicReport, []string, map[string]int, error) {
	reports := make([]TopicReport, 0, len(plan))
	topicNames := make([]string, 0, len(plan))
	counts := make(map[string]int)
	for _, topic := range plan {
		report, err := topic.Generate(ctx, env.contextFor(topic.Name()))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("主题 %s 生成失败：%w", topic.Name(), err)
		}
		if report.Counts == nil {
			report.Counts = map[string]int{}
		}
		report.Topic = topic.Name()
		reports = append(reports, report)
		topicNames = append(topicNames, topic.Name())
		for key, value := range report.Counts {
			counts[key] += value
		}
	}
	return reports, topicNames, counts, nil
}

func (env batchEnv) contextFor(topicName string) *BatchContext {
	return &BatchContext{
		OutDir:        env.outDir,
		RepoRoot:      env.repoRoot,
		DataVersion:   env.dataVersion,
		Seed:          env.seed,
		BatchIndex:    env.batchIndex,
		BatchPrefix:   env.batchPrefix,
		Scale:         env.scale,
		CustomSpecRaw: append([]byte(nil), env.customRaw...),
		RNG:           NewTopicRNG(env.seed, env.batchIndex, topicName),
		BaseTime:      env.baseTime,
		Storage:       env.storage,
		Access:        env.access,
		Placeholders:  env.placeholders,
		State:         env.state,
	}
}

func normalizeGenerateRequest(request GenerateRequest) (GenerateRequest, error) {
	request.OutDir = strings.TrimSpace(request.OutDir)
	request.RepoRoot = strings.TrimSpace(request.RepoRoot)
	request.Preset = strings.TrimSpace(request.Preset)
	request.CustomFile = strings.TrimSpace(request.CustomFile)
	request.CustomJSON = strings.TrimSpace(request.CustomJSON)
	request.Topics = normalizeNames(request.Topics)
	if request.Mode == "" {
		request.Mode = WriteModeFresh
	}
	switch request.Mode {
	case WriteModeFresh, WriteModeReset, WriteModeAppend:
	default:
		return GenerateRequest{}, fmt.Errorf("未知写入模式：%q", request.Mode)
	}
	if request.Scale == 0 {
		request.Scale = 1
	}
	if request.Scale < 0 {
		return GenerateRequest{}, fmt.Errorf("规模参数不能为负数：%d", request.Scale)
	}
	if request.Preset == "" && len(request.Topics) == 0 {
		request.Preset = defaultPresetName
	}
	return request, nil
}

func loadCustomSpec(request GenerateRequest) ([]byte, error) {
	file := strings.TrimSpace(request.CustomFile)
	inline := strings.TrimSpace(request.CustomJSON)
	if file != "" && inline != "" {
		return nil, errors.New("--custom-file 与 --custom-json 不能同时指定")
	}
	if inline != "" {
		return []byte(inline), nil
	}
	if file == "" {
		return nil, nil
	}
	payload, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("读取定向注入文件失败：%w", err)
	}
	return payload, nil
}

func stateFromBaseEntities(entities BaseEntities) *SharedState {
	return &SharedState{
		DefaultProviderID:   entities.ProviderID,
		DefaultModelID:      entities.ModelID,
		DefaultModelGroupID: entities.ModelGroupID,
		DefaultRoleID:       entities.RoleID,
		DefaultAccessKeyID:  entities.AccessKeyID,
	}
}

func baseEntitiesFromState(state *SharedState) BaseEntities {
	return BaseEntities{
		ProviderID:   state.DefaultProviderID,
		ModelID:      state.DefaultModelID,
		ModelGroupID: state.DefaultModelGroupID,
		RoleID:       state.DefaultRoleID,
		AccessKeyID:  state.DefaultAccessKeyID,
	}
}
