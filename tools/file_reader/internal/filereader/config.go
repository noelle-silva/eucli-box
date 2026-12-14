package filereader

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"eucli-box/tools/file_reader/internal/types"
)

const (
	defaultMaxFileBytes    = 10 * 1024 * 1024
	defaultReadLines       = 2000
	defaultMaxReadLines    = 2000
	defaultMaxLineChars    = 2000
	defaultMaxOutputChars  = 50000
	defaultMaxSearchResult = 100
	defaultSearchTimeoutMs = 3 * 60 * 1000
)

type Config struct {
	MaxFileBytes     int64
	DefaultReadLines int
	MaxReadLines     int
	MaxLineChars     int
	MaxOutputChars   int
	MaxSearchResults int
	SearchTimeoutMs  int64
}

func loadConfig(input types.ToolExecutionInput) (Config, error) {
	config := Config{
		MaxFileBytes:     defaultMaxFileBytes,
		DefaultReadLines: defaultReadLines,
		MaxReadLines:     defaultMaxReadLines,
		MaxLineChars:     defaultMaxLineChars,
		MaxOutputChars:   defaultMaxOutputChars,
		MaxSearchResults: defaultMaxSearchResult,
		SearchTimeoutMs:  defaultSearchTimeoutMs,
	}
	var err error
	if config.MaxFileBytes, err = mergedInt64(input, "maxFileBytes", config.MaxFileBytes); err != nil {
		return Config{}, err
	}
	if config.DefaultReadLines, err = mergedInt(input, "defaultReadLines", config.DefaultReadLines); err != nil {
		return Config{}, err
	}
	if config.MaxReadLines, err = mergedInt(input, "maxReadLines", config.MaxReadLines); err != nil {
		return Config{}, err
	}
	if config.MaxLineChars, err = mergedInt(input, "maxLineChars", config.MaxLineChars); err != nil {
		return Config{}, err
	}
	if config.MaxOutputChars, err = mergedInt(input, "maxOutputChars", config.MaxOutputChars); err != nil {
		return Config{}, err
	}
	if config.MaxSearchResults, err = mergedInt(input, "maxSearchResults", config.MaxSearchResults); err != nil {
		return Config{}, err
	}
	if config.SearchTimeoutMs, err = mergedInt64(input, "searchTimeoutMs", config.SearchTimeoutMs); err != nil {
		return Config{}, err
	}
	if err := validateConfig(&config); err != nil {
		return Config{}, err
	}
	return config, nil
}

func validateConfig(config *Config) error {
	if config.MaxFileBytes <= 0 {
		return fmt.Errorf("maxFileBytes must be greater than zero")
	}
	if config.DefaultReadLines <= 0 {
		return fmt.Errorf("defaultReadLines must be greater than zero")
	}
	if config.MaxReadLines <= 0 {
		return fmt.Errorf("maxReadLines must be greater than zero")
	}
	if config.DefaultReadLines > config.MaxReadLines {
		config.DefaultReadLines = config.MaxReadLines
	}
	if config.MaxLineChars <= 0 {
		return fmt.Errorf("maxLineChars must be greater than zero")
	}
	if config.MaxOutputChars <= 0 {
		return fmt.Errorf("maxOutputChars must be greater than zero")
	}
	if config.MaxSearchResults <= 0 {
		return fmt.Errorf("maxSearchResults must be greater than zero")
	}
	if config.SearchTimeoutMs <= 0 {
		return fmt.Errorf("searchTimeoutMs must be greater than zero")
	}
	return nil
}

func effectiveSearchTimeoutMs(input types.ToolExecutionInput, config Config) (int64, error) {
	if raw, ok := argumentValue(input, "timeoutMs"); ok {
		requested, err := int64Value(raw, "timeoutMs")
		if err != nil {
			return 0, err
		}
		if requested <= 0 {
			return 0, fmt.Errorf("argument %q must be greater than zero", "timeoutMs")
		}
		if requested > config.SearchTimeoutMs {
			return config.SearchTimeoutMs, nil
		}
		return requested, nil
	}
	if input.TimeoutMs > 0 && input.TimeoutMs < config.SearchTimeoutMs {
		return input.TimeoutMs, nil
	}
	return config.SearchTimeoutMs, nil
}

func searchContext(parent context.Context, timeoutMs int64) (context.Context, context.CancelFunc) {
	const maxMilliseconds = math.MaxInt64 / int64(time.Millisecond)
	if timeoutMs > maxMilliseconds {
		timeoutMs = maxMilliseconds
	}
	return context.WithTimeout(parent, time.Duration(timeoutMs)*time.Millisecond)
}

func mergedValue(input types.ToolExecutionInput, key string) (any, bool) {
	if value, ok := input.UserConfig[key]; ok && value != nil {
		return value, true
	}
	if value, ok := input.DefaultConfig[key]; ok && value != nil {
		return value, true
	}
	return nil, false
}

func rejectConfigArguments(input types.ToolExecutionInput) error {
	configKeys := []string{
		"maxFileBytes",
		"defaultReadLines",
		"maxReadLines",
		"maxLineChars",
		"maxSearchResults",
		"searchTimeoutMs",
	}
	for _, key := range configKeys {
		if _, ok := argumentValue(input, key); ok {
			return fmt.Errorf("argument %q is configuration-only and cannot be supplied by a tool call", key)
		}
	}
	return nil
}

func argumentValue(input types.ToolExecutionInput, key string) (any, bool) {
	value, ok := input.Arguments[key]
	return value, ok && value != nil
}

func stringArgument(input types.ToolExecutionInput, key string, required bool) (string, error) {
	value, ok := argumentValue(input, key)
	if !ok {
		if required {
			return "", fmt.Errorf("argument %q is required", key)
		}
		return "", nil
	}
	text, err := stringValue(value, key)
	if err != nil {
		return "", err
	}
	if required && strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("argument %q is required", key)
	}
	return text, nil
}

func boolArgument(input types.ToolExecutionInput, key string, fallback bool) (bool, error) {
	value, ok := argumentValue(input, key)
	if !ok {
		return fallback, nil
	}
	return boolValue(value, key)
}

func intArgument(input types.ToolExecutionInput, key string, fallback int) (int, error) {
	value, ok := argumentValue(input, key)
	if !ok {
		return fallback, nil
	}
	return intValue(value, key)
}

func mergedInt(input types.ToolExecutionInput, key string, fallback int) (int, error) {
	value, ok := mergedValue(input, key)
	if !ok {
		return fallback, nil
	}
	return intValue(value, key)
}

func mergedInt64(input types.ToolExecutionInput, key string, fallback int64) (int64, error) {
	value, ok := mergedValue(input, key)
	if !ok {
		return fallback, nil
	}
	return int64Value(value, key)
}

func int64Value(value any, key string) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		if math.Trunc(typed) != typed {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		return int64(typed), nil
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("argument %q must be an integer", key)
	}
}

func stringValue(value any, key string) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("argument %q must be a string", key)
	}
	return text, nil
}

func boolValue(value any, key string) (bool, error) {
	switch typed := value.(type) {
	case bool:
		return typed, nil
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return false, nil
		}
		parsed, err := strconv.ParseBool(trimmed)
		if err != nil {
			return false, fmt.Errorf("argument %q must be a boolean", key)
		}
		return parsed, nil
	default:
		return false, fmt.Errorf("argument %q must be a boolean", key)
	}
}

func intValue(value any, key string) (int, error) {
	switch typed := value.(type) {
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case float64:
		if math.Trunc(typed) != typed {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		return int(typed), nil
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, fmt.Errorf("argument %q must be an integer", key)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("argument %q must be an integer", key)
	}
}
