package acpsystem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const reservedCapabilityLabel = "agentclientprotocol"

// ExtensionContext 提供自定义 ACP 扩展处理器访问连接通知的能力。
type ExtensionContext interface {
	SendNotification(ctx context.Context, method string, params any) error
}

// ExtensionMethodHandler 处理以 `_` 开头的自定义 JSON-RPC 请求。
type ExtensionMethodHandler func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage) (any, error)

// ExtensionNotificationHandler 处理以 `_` 开头的自定义 JSON-RPC 通知。
type ExtensionNotificationHandler func(ctx context.Context, extCtx ExtensionContext, params json.RawMessage)

// ExtensionRegistry 是可插拔的 ACP 自定义扩展注册表：
// 负责管理 `_` 前缀的自定义请求、自定义通知与能力元数据声明。
type ExtensionRegistry struct {
	mu            sync.RWMutex
	methods       map[string]ExtensionMethodHandler
	notifications map[string]ExtensionNotificationHandler
	capabilities  map[string]any
}

// NewExtensionRegistry 创建空白的 ACP 扩展注册表。
func NewExtensionRegistry() *ExtensionRegistry {
	return &ExtensionRegistry{
		methods:       make(map[string]ExtensionMethodHandler),
		notifications: make(map[string]ExtensionNotificationHandler),
		capabilities:  make(map[string]any),
	}
}

// RegisterMethod 注册一个以 `_` 开头的自定义请求处理器。
func (r *ExtensionRegistry) RegisterMethod(method string, handler ExtensionMethodHandler) error {
	if r == nil {
		return errors.New("acp extension: registry is nil")
	}
	name, err := validateExtensionMethodName(method)
	if err != nil {
		return err
	}
	if handler == nil {
		return fmt.Errorf("acp extension: handler for method %q must not be nil", name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.methods == nil {
		r.methods = make(map[string]ExtensionMethodHandler)
	}
	if _, exists := r.methods[name]; exists {
		return fmt.Errorf("acp extension: method %q is already registered", name)
	}
	r.methods[name] = handler
	return nil
}

// RegisterNotification 注册一个以 `_` 开头的自定义通知处理器。
func (r *ExtensionRegistry) RegisterNotification(method string, handler ExtensionNotificationHandler) error {
	if r == nil {
		return errors.New("acp extension: registry is nil")
	}
	name, err := validateExtensionMethodName(method)
	if err != nil {
		return err
	}
	if handler == nil {
		return fmt.Errorf("acp extension: handler for notification %q must not be nil", name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.notifications == nil {
		r.notifications = make(map[string]ExtensionNotificationHandler)
	}
	if _, exists := r.notifications[name]; exists {
		return fmt.Errorf("acp extension: notification %q is already registered", name)
	}
	r.notifications[name] = handler
	return nil
}

// AdvertiseCapability 声明一个自定义扩展能力，在 initialize 的 agentCapabilities._meta 中透出。
func (r *ExtensionRegistry) AdvertiseCapability(namespace string, value any) error {
	if r == nil {
		return errors.New("acp extension: registry is nil")
	}
	key, err := validateCapabilityNamespace(namespace)
	if err != nil {
		return err
	}
	cloned, err := cloneCapabilityValue(value)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.capabilities == nil {
		r.capabilities = make(map[string]any)
	}
	if _, exists := r.capabilities[key]; exists {
		return fmt.Errorf("acp extension: capability %q is already advertised", key)
	}
	r.capabilities[key] = cloned
	return nil
}

// CapabilitiesMeta 返回所有已声明扩展能力的只读副本。
func (r *ExtensionRegistry) CapabilitiesMeta() map[string]any {
	if r == nil {
		return nil
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.capabilities) == 0 {
		return nil
	}
	out := make(map[string]any, len(r.capabilities))
	for k, v := range r.capabilities {
		cloned, err := cloneCapabilityValue(v)
		if err != nil {
			continue
		}
		out[k] = cloned
	}
	return out
}

func (r *ExtensionRegistry) lookupMethod(method string) (ExtensionMethodHandler, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	handler, ok := r.methods[method]
	return handler, ok
}

func (r *ExtensionRegistry) lookupNotification(method string) (ExtensionNotificationHandler, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	handler, ok := r.notifications[method]
	return handler, ok
}

func validateExtensionMethodName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("acp extension: method name must not be empty")
	}
	if strings.HasPrefix(name, "$/") {
		return "", fmt.Errorf("acp extension: method %q uses reserved $/ prefix", name)
	}
	if !strings.HasPrefix(name, "_") || len(name) <= 1 {
		return "", fmt.Errorf("acp extension: method %q must start with '_' followed by a name", name)
	}
	return name, nil
}

func validateCapabilityNamespace(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", errors.New("acp extension: capability namespace must not be empty")
	}

	prefix, rest, hasSlash := strings.Cut(key, "/")
	if hasSlash {
		return validateSlashedNamespace(key, prefix, rest)
	}

	if !isReverseDNSNamespace(key) {
		return "", fmt.Errorf("acp extension: capability namespace %q must include a '/' or reverse-DNS prefix", key)
	}
	if hasReservedCapabilityLabel(key) {
		return "", fmt.Errorf("acp extension: capability namespace %q uses reserved %q domain", key, reservedCapabilityLabel)
	}
	return key, nil
}

func validateSlashedNamespace(key string, prefix string, rest string) (string, error) {
	if strings.TrimSpace(prefix) == "" || strings.TrimSpace(rest) == "" {
		return "", fmt.Errorf("acp extension: capability namespace %q must have non-empty prefix and name", key)
	}
	if hasReservedCapabilityLabel(prefix) {
		return "", fmt.Errorf("acp extension: capability namespace %q uses reserved %q domain", key, reservedCapabilityLabel)
	}
	return key, nil
}

func isReverseDNSNamespace(key string) bool {
	if !strings.Contains(key, ".") {
		return false
	}
	for _, label := range strings.Split(key, ".") {
		if strings.TrimSpace(label) == "" {
			return false
		}
	}
	return true
}

func hasReservedCapabilityLabel(domain string) bool {
	for _, label := range strings.Split(strings.ToLower(strings.TrimSpace(domain)), ".") {
		if label == reservedCapabilityLabel {
			return true
		}
	}
	return false
}

func cloneCapabilityValue(v any) (any, error) {
	switch val := v.(type) {
	case nil, bool, string,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return val, nil
	case map[string]any:
		return cloneCapabilityMap(val)
	case []any:
		return cloneCapabilitySlice(val)
	default:
		return cloneViaJSON(val)
	}
}

func cloneCapabilityMap(src map[string]any) (any, error) {
	if src == nil {
		return nil, nil
	}
	out := make(map[string]any, len(src))
	for k, elem := range src {
		cloned, err := cloneCapabilityValue(elem)
		if err != nil {
			return nil, err
		}
		out[k] = cloned
	}
	return out, nil
}

func cloneCapabilitySlice(src []any) (any, error) {
	if src == nil {
		return nil, nil
	}
	out := make([]any, len(src))
	for i, elem := range src {
		cloned, err := cloneCapabilityValue(elem)
		if err != nil {
			return nil, err
		}
		out[i] = cloned
	}
	return out, nil
}

func cloneViaJSON(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("acp extension: capability value is not JSON-serializable: %w", err)
	}
	var cloned any
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return nil, fmt.Errorf("acp extension: decode capability value: %w", err)
	}
	return cloned, nil
}
