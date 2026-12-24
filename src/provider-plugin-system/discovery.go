package providerplugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	proto "eucli-box/pkg/providerplugin"
	"eucli-box/pkg/release"
	"eucli-box/pkg/types"
)

type pluginRecord struct {
	manifest      types.ProviderPluginManifest
	sourceID      string
	defaultConfig map[string]any
	directory     string
	dataDirectory string
	executable    string
	compatibility types.CompatibilityStatus
	status        string
	statusMessage string
	enabled       bool
}

func (s *system) ListPlugins(ctx context.Context) ([]types.ProviderPluginSummary, error) {
	index, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	summaries := make([]types.ProviderPluginSummary, 0, len(index.records))
	for _, record := range index.records {
		statusMessage := record.statusMessage
		if failure := s.getFailure(record.manifest.ID); failure != "" && record.status == types.ProviderPluginStatusActive {
			statusMessage = failure
		}
		summaries = append(summaries, types.ProviderPluginSummary{
			ID:                    record.manifest.ID,
			SourceID:              record.sourceID,
			Name:                  record.displayName(),
			Description:           record.manifest.Description,
			Version:               record.manifest.Version,
			EucliBoxCompatibility: record.manifest.EucliBoxCompatibility,
			Compatibility:         record.compatibility,
			Hosting:               record.manifest.Hosting,
			DefaultProtocol:       record.manifest.DefaultProtocol,
			AuthMethods:           cloneAuthMethods(record.manifest.AuthMethods),
			Status:                record.status,
			StatusMessage:         statusMessage,
			Installed:             true,
			CurrentVersion:        record.manifest.Version,
			InstallStatus:         s.installStatusFor(record),
			Active:                s.activityFor(record.manifest.ID).state().Active,
			Enabled:               record.enabled,
		})
	}
	return s.orderPluginSummaries(ctx, summaries)
}

func (s *system) orderPluginSummaries(ctx context.Context, summaries []types.ProviderPluginSummary) ([]types.ProviderPluginSummary, error) {
	byID := make(map[string]types.ProviderPluginSummary, len(summaries))
	ids := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		id := summary.ID
		if id == "" {
			id = summary.SourceID
		}
		if id == "" {
			continue
		}
		byID[id] = summary
		ids = append(ids, id)
	}
	order, err := s.readOrderIDs(ctx)
	if err != nil {
		return nil, err
	}
	ordered := mergeOrderIDs(order, ids)
	result := make([]types.ProviderPluginSummary, 0, len(ordered))
	for _, id := range ordered {
		if summary, ok := byID[id]; ok {
			result = append(result, summary)
		}
	}
	return result, nil
}

func (s *system) ReorderPlugins(ctx context.Context, pluginIDs []string) error {
	s.orderMu.Lock()
	defer s.orderMu.Unlock()

	summaries, err := s.ListPlugins(ctx)
	if err != nil {
		return err
	}
	existing := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		id := summary.ID
		if id == "" {
			id = summary.SourceID
		}
		if id != "" {
			existing = append(existing, id)
		}
	}
	requested := normalizeOrderIDs(pluginIDs)
	if len(requested) == 0 {
		return pluginInvalid("order ids are required", nil)
	}
	present := make(map[string]struct{}, len(existing))
	for _, id := range existing {
		present[id] = struct{}{}
	}
	seen := make(map[string]struct{}, len(requested))
	for _, id := range requested {
		if _, ok := present[id]; !ok {
			return pluginInvalid("order id does not exist: "+id, nil)
		}
		if _, ok := seen[id]; ok {
			return pluginInvalid("order ids contain duplicate: "+id, nil)
		}
		seen[id] = struct{}{}
	}
	order, err := s.readOrderIDs(ctx)
	if err != nil {
		return err
	}
	current := mergeOrderIDs(order, existing)
	remaining := make([]string, 0, len(current)-len(requested))
	for _, id := range current {
		if _, ok := seen[id]; !ok {
			remaining = append(remaining, id)
		}
	}
	return s.writeOrderIDs(ctx, append(requested, remaining...))
}

func (s *system) LoadPlugin(ctx context.Context, pluginID string) (types.ProviderPluginView, error) {
	index, err := s.discover(ctx)
	if err != nil {
		return types.ProviderPluginView{}, err
	}
	record, ok := index.find(pluginID)
	if !ok {
		return types.ProviderPluginView{}, pluginInvalid("provider plugin was not found", nil)
	}
	view := record.view()
	if failure := s.getFailure(record.manifest.ID); failure != "" && record.status == types.ProviderPluginStatusActive {
		view.StatusMessage = failure
	}
	view.Active = s.activityFor(record.locatorID()).state().Active
	view.InstallStatus = s.installStatusFor(record)
	return view, nil
}

func (s *system) discover(ctx context.Context) (*pluginIndex, error) {
	if err := ctx.Err(); err != nil {
		return nil, pluginReadFailed("read cancelled", err)
	}
	var (
		records []pluginRecord
		err     error
	)
	if s.managedPrograms() {
		records, err = s.discoverManaged(ctx)
	} else {
		records, err = s.discoverDev(ctx)
	}
	if err != nil {
		return nil, err
	}
	return buildPluginIndex(records), nil
}

func (s *system) findRecord(ctx context.Context, pluginID string) (pluginRecord, error) {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return pluginRecord{}, pluginInvalid("provider plugin id is required", nil)
	}
	index, err := s.discover(ctx)
	if err != nil {
		return pluginRecord{}, err
	}
	record, ok := index.find(pluginID)
	if !ok {
		return pluginRecord{}, pluginInvalid("provider plugin was not found", nil)
	}
	return record, nil
}

func (s *system) discoverDev(ctx context.Context) ([]pluginRecord, error) {
	entries, err := os.ReadDir(s.sourceDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, pluginReadFailed("failed to read provider plugin source directory", err)
	}
	records := []pluginRecord{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, pluginReadFailed("read cancelled", err)
		}
		record, ok := s.loadRecord(ctx, filepath.Join(s.sourceDir, entry.Name()), entry.Name())
		if ok {
			records = append(records, record)
		}
	}
	sortRecords(records)
	return records, nil
}

func (s *system) discoverManaged(ctx context.Context) ([]pluginRecord, error) {
	entries, err := os.ReadDir(s.sourceDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, pluginReadFailed("failed to read provider plugin program directory", err)
	}
	records := []pluginRecord{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, pluginReadFailed("read cancelled", err)
		}
		pluginID := entry.Name()
		directory := filepath.Join(s.sourceDir, pluginID)
		store, err := release.NewProgramStore(directory, types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindProviderPlugin, ID: pluginID})
		if err != nil {
			continue
		}
		current, err := store.Current()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			records = append(records, unavailablePluginRecord(pluginID, directory, "当前供应商插件版本记录不可读："+err.Error(), s.boxVersion))
			continue
		}
		record, ok := s.loadManagedRecord(ctx, current.ProgramDirectory, pluginID, current.Version)
		if ok {
			records = append(records, record)
		}
	}
	sortRecords(records)
	return records, nil
}

func sortRecords(records []pluginRecord) {
	sort.SliceStable(records, func(i int, j int) bool {
		return records[i].displayName() < records[j].displayName()
	})
}

func (s *system) loadRecord(ctx context.Context, directory string, sourceID string) (pluginRecord, bool) {
	manifestFile := filepath.Join(directory, "manifest.json")
	if !fileExists(manifestFile) {
		return pluginRecord{}, false
	}
	manifest, err := readJSONFile[types.ProviderPluginManifest](ctx, manifestFile)
	if err != nil {
		return unavailablePluginRecord(sourceID, directory, "供应商插件声明无法读取："+err.Error(), s.boxVersion), true
	}
	manifest = normalizeManifest(manifest)
	return s.buildRecord(ctx, manifest, sourceID, directory), true
}

func (s *system) loadManagedRecord(ctx context.Context, directory string, sourceID string, expectedVersion string) (pluginRecord, bool) {
	manifestFile := filepath.Join(directory, "manifest.json")
	if !fileExists(manifestFile) {
		return unavailablePluginRecord(sourceID, directory, "供应商插件版本目录缺少 manifest.json", s.boxVersion), true
	}
	manifest, err := readJSONFile[types.ProviderPluginManifest](ctx, manifestFile)
	if err != nil {
		return unavailablePluginRecord(sourceID, directory, "供应商插件声明无法读取："+err.Error(), s.boxVersion), true
	}
	manifest = normalizeManifest(manifest)
	if manifest.Version != strings.TrimSpace(expectedVersion) {
		return unavailablePluginRecord(sourceID, directory, "供应商插件版本与当前版本记录不一致", s.boxVersion), true
	}
	return s.buildRecord(ctx, manifest, sourceID, directory), true
}

func (s *system) buildRecord(ctx context.Context, manifest types.ProviderPluginManifest, sourceID string, directory string) pluginRecord {
	record := pluginRecord{
		manifest:      manifest,
		sourceID:      sourceID,
		directory:     directory,
		compatibility: release.AssessEucliBoxCompatibility(manifest.Version, s.boxVersion, manifest.EucliBoxCompatibility),
		status:        types.ProviderPluginStatusActive,
		enabled:       true,
	}
	if err := validateManifestCore(manifest); err != nil {
		record.markUnavailable("供应商插件声明无效：" + err.Error())
	}
	if !record.compatibility.Compatible {
		record.markUnavailable(record.compatibility.Reason)
	}
	if manifest.ID != "" {
		if dataDirectory, err := s.pluginDataDirectory(manifest.ID); err != nil {
			record.markUnavailable("供应商插件资料位置无效：" + err.Error())
		} else {
			record.dataDirectory = dataDirectory
		}
	}
	defaultConfig, err := readMapFile(ctx, filepath.Join(directory, "config.json"))
	if err != nil {
		record.markUnavailable(err.Error())
	} else {
		record.defaultConfig = defaultConfig
	}
	if manifest.ID != "" {
		state, err := s.loadPluginState(ctx, manifest.ID)
		if err != nil {
			record.markUnavailable(err.Error())
		} else {
			record.enabled = state.Enabled
		}
	}
	if executable, err := selectExecutable(directory, manifest.Binaries); err != nil {
		record.markUnavailable(err.Error())
	} else {
		record.executable = executable
	}
	return record
}

func normalizeManifest(manifest types.ProviderPluginManifest) types.ProviderPluginManifest {
	manifest.ID = strings.TrimSpace(manifest.ID)
	manifest.Name = strings.TrimSpace(manifest.Name)
	manifest.Description = strings.TrimSpace(manifest.Description)
	manifest.Version = strings.TrimSpace(manifest.Version)
	manifest.Hosting.Start = strings.TrimSpace(manifest.Hosting.Start)
	manifest.Hosting.Restart = strings.TrimSpace(manifest.Hosting.Restart)
	manifest.DefaultProtocol = types.ProviderProtocol(strings.TrimSpace(string(manifest.DefaultProtocol)))
	for index := range manifest.Binaries {
		manifest.Binaries[index].GOOS = strings.TrimSpace(manifest.Binaries[index].GOOS)
		manifest.Binaries[index].GOARCH = strings.TrimSpace(manifest.Binaries[index].GOARCH)
		manifest.Binaries[index].Path = strings.TrimSpace(manifest.Binaries[index].Path)
	}
	for index := range manifest.AuthMethods {
		manifest.AuthMethods[index].ID = strings.TrimSpace(manifest.AuthMethods[index].ID)
		manifest.AuthMethods[index].Type = strings.TrimSpace(manifest.AuthMethods[index].Type)
		manifest.AuthMethods[index].Label = strings.TrimSpace(manifest.AuthMethods[index].Label)
		manifest.AuthMethods[index].Description = strings.TrimSpace(manifest.AuthMethods[index].Description)
	}
	return manifest
}

func validateManifestCore(manifest types.ProviderPluginManifest) error {
	if manifest.ProtocolVersion != proto.ProtocolVersion {
		return pluginInvalid("provider plugin protocolVersion is not supported", nil)
	}
	if manifest.ID == "" {
		return pluginInvalid("provider plugin manifest id is required", nil)
	}
	if manifest.Name == "" {
		return pluginInvalid("provider plugin manifest name is required", nil)
	}
	if manifest.Description == "" {
		return pluginInvalid("provider plugin manifest description is required", nil)
	}
	if manifest.Hosting.Start != types.ProviderPluginStartBoot && manifest.Hosting.Start != types.ProviderPluginStartLazy {
		return pluginInvalid("provider plugin hosting start must be boot or lazy", nil)
	}
	if manifest.Hosting.Restart != types.ProviderPluginRestartOnFailure && manifest.Hosting.Restart != types.ProviderPluginRestartNever {
		return pluginInvalid("provider plugin hosting restart must be on-failure or never", nil)
	}
	if manifest.Hosting.StopTimeoutMs <= 0 {
		return pluginInvalid("provider plugin hosting stopTimeoutMs must be positive", nil)
	}
	if !manifest.Hosting.Resident && manifest.Hosting.Start != types.ProviderPluginStartLazy {
		return pluginInvalid("provider plugin hosting start must be lazy when the plugin is not resident", nil)
	}
	if len(manifest.Binaries) == 0 {
		return pluginInvalid("provider plugin manifest must declare at least one binary", nil)
	}
	if !isSupportedProviderProtocol(manifest.DefaultProtocol) {
		return pluginInvalid("provider plugin defaultProtocol is not supported", nil)
	}
	seenAuth := map[string]struct{}{}
	for _, method := range manifest.AuthMethods {
		if method.ID == "" || method.Label == "" {
			return pluginInvalid("provider plugin authMethod id and label are required", nil)
		}
		if method.Type != types.ProviderPluginAuthTypeBrowser && method.Type != types.ProviderPluginAuthTypeManual {
			return pluginInvalid("provider plugin authMethod type must be browser or manual", nil)
		}
		if _, exists := seenAuth[method.ID]; exists {
			return pluginInvalid("provider plugin authMethod id must be unique", nil)
		}
		seenAuth[method.ID] = struct{}{}
	}
	return nil
}

func isSupportedProviderProtocol(protocol types.ProviderProtocol) bool {
	switch protocol {
	case types.ProviderProtocolOpenAI, types.ProviderProtocolAnthropicLatest, types.ProviderProtocolAnthropicLegacy:
		return true
	default:
		return false
	}
}

func selectExecutable(directory string, binaries []types.ProviderPluginBinary) (string, error) {
	for _, binary := range binaries {
		if binary.GOOS != runtime.GOOS || binary.GOARCH != runtime.GOARCH {
			continue
		}
		if binary.Path == "" {
			return "", pluginInvalid("provider plugin binary path is required", nil)
		}
		executable := filepath.Join(directory, filepath.Clean(binary.Path))
		absDirectory, err := filepath.Abs(directory)
		if err != nil {
			return "", pluginInvalid("failed to resolve provider plugin directory", err)
		}
		absExecutable, err := filepath.Abs(executable)
		if err != nil {
			return "", pluginInvalid("failed to resolve provider plugin executable", err)
		}
		if !pathWithin(absDirectory, absExecutable) {
			return "", pluginInvalid("provider plugin executable must stay inside plugin directory", nil)
		}
		info, err := os.Stat(absExecutable)
		if err != nil {
			return "", err
		}
		if info.IsDir() {
			return "", pluginInvalid("provider plugin executable is a directory", nil)
		}
		return filepath.Clean(absExecutable), nil
	}
	return "", pluginInvalid("provider plugin has no binary for current platform", nil)
}

func (r pluginRecord) view() types.ProviderPluginView {
	return types.ProviderPluginView{
		ID:                    r.manifest.ID,
		SourceID:              r.sourceID,
		Name:                  r.displayName(),
		Description:           r.manifest.Description,
		Version:               r.manifest.Version,
		EucliBoxCompatibility: r.manifest.EucliBoxCompatibility,
		Compatibility:         r.compatibility,
		Hosting:               r.manifest.Hosting,
		DefaultProtocol:       r.manifest.DefaultProtocol,
		AuthMethods:           cloneAuthMethods(r.manifest.AuthMethods),
		Status:                r.status,
		StatusMessage:         r.statusMessage,
		Installed:             true,
		CurrentVersion:        r.manifest.Version,
		Enabled:               r.enabled,
		DefaultConfig:         copyMap(r.defaultConfig),
		ConfigSchema:          copyMap(r.manifest.ConfigSchema),
	}
}

func (s *system) installStatusFor(record pluginRecord) string {
	operationFile := filepath.Join(s.pluginProgramRoot(record.locatorID()), "operation.json")
	if recordValue, err := release.ReadOperationRecord(operationFile); err == nil && recordValue.Result == release.OperationResultFailed {
		return types.ArtifactStatusFailed
	}
	if record.status == types.ProviderPluginStatusActive {
		return types.ArtifactStatusActive
	}
	return types.ArtifactStatusUnavailable
}

func (s *system) managedPrograms() bool {
	return s.programRoot != ""
}

func unavailablePluginRecord(sourceID string, directory string, reason string, boxVersion string) pluginRecord {
	return pluginRecord{
		manifest:      types.ProviderPluginManifest{Description: "供应商插件资料不可用"},
		sourceID:      sourceID,
		directory:     directory,
		compatibility: types.CompatibilityStatus{Reason: reason, CurrentEucliBoxVersion: boxVersion},
		status:        types.ProviderPluginStatusUnavailable,
		statusMessage: reason,
		enabled:       true,
	}
}

func (r *pluginRecord) markUnavailable(reason string) {
	if r.status == types.ProviderPluginStatusUnavailable {
		return
	}
	r.status = types.ProviderPluginStatusUnavailable
	r.statusMessage = strings.TrimSpace(reason)
}

func (r pluginRecord) locatorID() string {
	if r.manifest.ID != "" {
		return r.manifest.ID
	}
	return r.sourceID
}

func (r pluginRecord) displayName() string {
	if r.manifest.Name != "" {
		return r.manifest.Name
	}
	return r.sourceID
}

func cloneAuthMethods(methods []types.ProviderPluginAuthMethod) []types.ProviderPluginAuthMethod {
	if len(methods) == 0 {
		return nil
	}
	out := make([]types.ProviderPluginAuthMethod, len(methods))
	for i, method := range methods {
		out[i] = method
		out[i].InputSchema = copyMap(method.InputSchema)
	}
	return out
}

func readJSONFile[T any](ctx context.Context, path string) (T, error) {
	var value T
	if err := ctx.Err(); err != nil {
		return value, err
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(payload, &value); err != nil {
		return value, err
	}
	return value, nil
}

func readMapFile(ctx context.Context, path string) (map[string]any, error) {
	if !fileExists(path) {
		return nil, pluginReadFailed("provider plugin config.json is required", nil)
	}
	value, err := readJSONFile[map[string]any](ctx, path)
	if err != nil {
		return nil, pluginReadFailed("failed to read provider plugin config", err)
	}
	return value, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func pathWithin(base string, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(child))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func copyMap(source map[string]any) map[string]any {
	if len(source) == 0 {
		return nil
	}
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}
