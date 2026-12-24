package providerplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"eucli-box/pkg/types"
)

type pluginState struct {
	Enabled bool `json:"enabled"`
}

func (s *system) loadPluginState(ctx context.Context, pluginID string) (pluginState, error) {
	path, err := s.pluginStateFile(pluginID)
	if err != nil {
		return pluginState{}, err
	}
	if err := ctx.Err(); err != nil {
		return pluginState{}, pluginReadFailed("read cancelled", err)
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pluginState{Enabled: true}, nil
		}
		return pluginState{}, pluginReadFailed("failed to read provider plugin state", err)
	}
	state := pluginState{Enabled: true}
	if err := json.Unmarshal(payload, &state); err != nil {
		return pluginState{}, pluginReadFailed("failed to decode provider plugin state", err)
	}
	return state, nil
}

func (s *system) savePluginState(ctx context.Context, pluginID string, state pluginState) error {
	path, err := s.pluginStateFile(pluginID)
	if err != nil {
		return err
	}
	return writeJSONFile(ctx, path, state)
}

func (s *system) pluginStateFile(pluginID string) (string, error) {
	directory, err := s.pluginDataDirectory(pluginID)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, "state.json"), nil
}

func (s *system) pluginDataDirectory(pluginID string) (string, error) {
	pluginID, err := cleanSafeID(pluginID, "provider plugin id")
	if err != nil {
		return "", err
	}
	path := filepath.Join(s.dataDir, pluginID)
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", pluginInvalid("failed to resolve provider plugin data path", err)
	}
	if !pathWithin(s.dataDir, abs) {
		return "", pluginInvalid("provider plugin data path must stay inside data directory", nil)
	}
	return filepath.Clean(abs), nil
}

// instanceDataDirectory 为单个供应商实例分配严格隔离的数据目录，
// 同一供应商插件下的不同账号实例彼此物理隔离。
func (s *system) instanceDataDirectory(pluginID string, instanceID string) (string, error) {
	pluginDir, err := s.pluginDataDirectory(pluginID)
	if err != nil {
		return "", err
	}
	cleanInstance, err := cleanSafeID(instanceID, "provider instance id")
	if err != nil {
		return "", err
	}
	instancesRoot := filepath.Join(pluginDir, "instances")
	path := filepath.Join(instancesRoot, cleanInstance)
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", pluginInvalid("failed to resolve provider instance data path", err)
	}
	if !pathWithin(instancesRoot, abs) {
		return "", pluginInvalid("provider instance data path must stay inside plugin instances directory", nil)
	}
	return filepath.Clean(abs), nil
}

func (s *system) ValidateInstanceConfig(ctx context.Context, pluginID string, instanceConfig map[string]any) error {
	record, err := s.findRecord(ctx, pluginID)
	if err != nil {
		return err
	}
	if record.status != types.ProviderPluginStatusActive {
		return pluginInvalid(nonEmpty(record.statusMessage, "provider plugin is unavailable"), nil)
	}
	return validateConfigValues(record.manifest.ConfigSchema, instanceConfig)
}

func (s *system) CleanupInstanceData(ctx context.Context, pluginID string, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return pluginWriteFailed("cleanup cancelled", err)
	}
	dir, err := s.instanceDataDirectory(pluginID, instanceID)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return pluginWriteFailed("failed to remove provider instance data directory", err)
	}
	return nil
}

func cleanSafeID(value string, label string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "." || value == ".." || strings.Contains(value, "..") || strings.ContainsAny(value, `/\\`) {
		return "", pluginInvalid(label+" contains unsafe path characters", nil)
	}
	return value, nil
}

func mergeConfigMaps(defaults map[string]any, override map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range defaults {
		out[key] = value
	}
	for key, value := range override {
		out[key] = value
	}
	return out
}

func validateConfigValues(schema map[string]any, values map[string]any) error {
	return validateConfigObject("", schema, values)
}

func validateConfigObject(path string, schema map[string]any, values map[string]any) error {
	properties := objectMap(schema["properties"])
	if len(properties) == 0 || len(values) == 0 {
		return nil
	}
	for key, value := range values {
		fieldSchema := objectMap(properties[key])
		if len(fieldSchema) == 0 {
			continue
		}
		fieldPath := joinConfigPath(path, key)
		if err := validateConfigValue(fieldPath, fieldSchema, value); err != nil {
			return err
		}
	}
	return nil
}

func validateConfigValue(path string, schema map[string]any, value any) error {
	allowedValues := stringSet(schema["enum"])
	if len(allowedValues) == 0 {
		if childValues := objectMap(value); len(childValues) > 0 {
			return validateConfigObject(path, schema, childValues)
		}
		return nil
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if _, ok := allowedValues[text]; !ok {
		return pluginInvalid("provider plugin config value is outside declared options: "+path, nil)
	}
	return nil
}

func joinConfigPath(parent string, key string) string {
	key = strings.TrimSpace(key)
	if parent == "" {
		return key
	}
	if key == "" {
		return parent
	}
	return parent + "." + key
}

func objectMap(value any) map[string]any {
	if out, ok := value.(map[string]any); ok {
		return out
	}
	return nil
}

func stringSet(value any) map[string]struct{} {
	out := map[string]struct{}{}
	switch items := value.(type) {
	case []any:
		for _, item := range items {
			addStringSetItem(out, item)
		}
	case []string:
		for _, item := range items {
			addStringSetItem(out, item)
		}
	default:
		return nil
	}
	return out
}

func addStringSetItem(out map[string]struct{}, item any) {
	text := strings.TrimSpace(fmt.Sprint(item))
	if text == "" {
		return
	}
	out[text] = struct{}{}
}

func writeJSONFile(ctx context.Context, target string, value any) error {
	if err := ctx.Err(); err != nil {
		return pluginWriteFailed("write cancelled", err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return pluginWriteFailed("failed to create provider plugin config directory", err)
	}
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return pluginWriteFailed("failed to encode provider plugin config", err)
	}
	payload = append(payload, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(target), ".tmp-*.json")
	if err != nil {
		return pluginWriteFailed("failed to create temporary config file", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return pluginWriteFailed("failed to write temporary config file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return pluginWriteFailed("failed to sync temporary config file", err)
	}
	if err := tmp.Close(); err != nil {
		return pluginWriteFailed("failed to close temporary config file", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return pluginWriteFailed("failed to replace provider plugin config", err)
	}
	return nil
}
