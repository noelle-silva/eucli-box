package accesssystem

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"eucli-box/pkg/types"
	"eucli-box/pkg/utils"
)

// RelayKeyManager 管理全部 API 中转专用 Key 记录：创建、启停、有效期、查看、核对和删除。
// 中转 Key 与业务长期 Key 使用独立记录文件、独立管理逻辑与独立核验路径，仅用于 /v1/* 中转端点。
// 记录文件损坏时进入「记录不可用」状态：本体照常启动，读取如实报错；
// 新建一条中转 Key 即完成记录重建。
type RelayKeyManager struct {
	dataDir string
	protect secretProtector
	now     func() time.Time

	mu          sync.Mutex
	keys        []types.RelayKey
	problem     error
	connections map[string]map[io.Closer]struct{}
}

func NewRelayKeyManager(dataDir string) (*RelayKeyManager, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("访问设置数据目录不能为空")
	}
	manager := &RelayKeyManager{
		dataDir:     dataDir,
		protect:     dpapiProtector{},
		now:         func() time.Time { return time.Now().UTC() },
		connections: map[string]map[io.Closer]struct{}{},
	}
	config, err := readRelayKeys(dataDir)
	if err == nil {
		manager.keys = config.Keys
		return manager, nil
	}
	// 读取失败只登记为「记录不可用」状态，本体照常启动；读取方会如实收到该错误。
	manager.problem = err
	return manager, nil
}

// WithProtector 注入系统保护实现，主要用于测试。
func (m *RelayKeyManager) WithProtector(protector secretProtector) *RelayKeyManager {
	if protector != nil {
		m.protect = protector
	}
	return m
}

// List 返回全部中转 Key 摘要，不包含明文或加密内容。
func (m *RelayKeyManager) List(ctx context.Context) ([]types.RelayKeyView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.problem != nil {
		return nil, m.problemLocked()
	}
	views := make([]types.RelayKeyView, 0, len(m.keys))
	for _, key := range m.keys {
		views = append(views, relayKeyView(key))
	}
	return views, nil
}

// Create 生成带 ebr_ 前缀的随机中转 Key，使用系统保护加密后保存；默认启用；返回明文完整 Key（仅此一次）。
func (m *RelayKeyManager) Create(ctx context.Context, name string, expiresAt *string) (types.RelayKeyCreated, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return types.RelayKeyCreated{}, fmt.Errorf("中转 Key 名称不能为空")
	}
	if err := validateExpiresAt(expiresAt); err != nil {
		return types.RelayKeyCreated{}, err
	}
	plainKey, err := newRandomRelayKey()
	if err != nil {
		return types.RelayKeyCreated{}, fmt.Errorf("生成中转 Key 失败：%w", err)
	}
	encrypted, err := m.protect.Protect(ctx, plainKey)
	if err != nil {
		return types.RelayKeyCreated{}, fmt.Errorf("保护中转 Key 失败：%w", err)
	}
	now := m.now()
	record := types.RelayKey{
		ID:           utils.NewID("relay-key"),
		Name:         name,
		EncryptedKey: encrypted,
		Enabled:      true,
		ExpiresAt:    normalizeExpiresAt(expiresAt),
		CreatedAt:    now.Format(time.RFC3339Nano),
		LastUsedAt:   nil,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return types.RelayKeyCreated{}, err
	}
	// 新建记录允许在不可用状态下重建记录文件。
	next := append(m.snapshotLocked(), record)
	if err := m.commitLocked(next); err != nil {
		return types.RelayKeyCreated{}, err
	}
	return types.RelayKeyCreated{ID: record.ID, Name: record.Name, PlainKey: plainKey, ExpiresAt: record.ExpiresAt, CreatedAt: record.CreatedAt}, nil
}

// Reveal 解密指定中转 Key 并返回完整明文；找不到记录或记录不可用时明确失败。
func (m *RelayKeyManager) Reveal(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	if m.problem != nil {
		problem := m.problemLocked()
		m.mu.Unlock()
		return "", problem
	}
	key, ok := findRelayKey(m.keys, id)
	m.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("中转 Key 不存在")
	}
	plain, err := m.protect.Unprotect(ctx, key.EncryptedKey)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(plain) == "" {
		return "", fmt.Errorf("中转 Key 解密结果为空")
	}
	return plain, nil
}

// SetEnabled 修改中转 Key 启用状态；停用时立即结束使用该 Key 的所有持续连接。
func (m *RelayKeyManager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.mutateKeyLocked(ctx, id, func(key *types.RelayKey) {
		key.Enabled = enabled
	}); err != nil {
		return err
	}
	if !enabled {
		m.terminateConnectionsLocked(id)
	}
	return nil
}

// SetExpiration 修改中转 Key 有效期；null 表示永不过期；新有效期已过期时立即结束持续连接。
func (m *RelayKeyManager) SetExpiration(ctx context.Context, id string, expiresAt *string) error {
	if err := validateExpiresAt(expiresAt); err != nil {
		return err
	}
	normalized := normalizeExpiresAt(expiresAt)
	m.mu.Lock()
	defer m.mu.Unlock()
	key, err := m.mutateKeyLocked(ctx, id, func(record *types.RelayKey) {
		record.ExpiresAt = normalized
	})
	if err != nil {
		return err
	}
	if relayKeyExpired(*key, m.now()) {
		m.terminateConnectionsLocked(id)
	}
	return nil
}

// Delete 删除中转 Key 记录并立即结束使用该 Key 的所有持续连接。
func (m *RelayKeyManager) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.problem != nil {
		return m.problemLocked()
	}
	if !m.keyExistsLocked(id) {
		return fmt.Errorf("中转 Key 不存在")
	}
	next := make([]types.RelayKey, 0, len(m.keys)-1)
	for _, key := range m.keys {
		if key.ID != id {
			next = append(next, key)
		}
	}
	if err := m.commitLocked(next); err != nil {
		return err
	}
	m.terminateConnectionsLocked(id)
	return nil
}

// HasValidKey 判断是否存在至少一个启用且未过期的中转 Key；记录不可用时返回 false。
func (m *RelayKeyManager) HasValidKey() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.problem != nil {
		return false
	}
	for _, key := range m.keys {
		if key.Enabled && !relayKeyExpired(key, m.now()) {
			return true
		}
	}
	return false
}

// VerifyKey 核对提供的 Key 与全部启用且未过期中转 Key 的匹配情况。
// 匹配成功时更新该 Key 的最后使用时间；任何错误都返回验证失败。
func (m *RelayKeyManager) VerifyKey(ctx context.Context, providedKey string) types.RelayKeyVerifyResult {
	providedKey = strings.TrimSpace(providedKey)
	if providedKey == "" {
		return types.RelayKeyVerifyResult{Valid: false}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.problem != nil {
		return types.RelayKeyVerifyResult{Valid: false}
	}
	now := m.now()
	for index := range m.keys {
		key := &m.keys[index]
		if !key.Enabled {
			continue
		}
		if relayKeyExpired(*key, now) {
			m.terminateConnectionsLocked(key.ID)
			continue
		}
		plain, err := m.protect.Unprotect(ctx, key.EncryptedKey)
		if err != nil {
			continue
		}
		if constantTimeEqual(providedKey, plain) {
			updated := now.Format(time.RFC3339Nano)
			key.LastUsedAt = &updated
			config := types.RelayKeysConfig{Keys: m.keys}
			if err := writeRelayKeys(m.dataDir, config); err != nil {
				log.Printf("access-system: 更新中转 Key 最后使用时间失败（不影响本次验证）：%v", err)
			}
			return types.RelayKeyVerifyResult{Valid: true, KeyID: key.ID}
		}
	}
	return types.RelayKeyVerifyResult{Valid: false}
}

// RegisterConnection 登记一条使用指定中转 Key 建立的持续连接；Key 不存在、已停用或已过期时立即关闭连接。
func (m *RelayKeyManager) RegisterConnection(keyID string, closer io.Closer) {
	if closer == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.keyUsableLocked(keyID) {
		_ = closer.Close()
		return
	}
	connections := m.connections[keyID]
	if connections == nil {
		connections = map[io.Closer]struct{}{}
		m.connections[keyID] = connections
	}
	connections[closer] = struct{}{}
}

// UnregisterConnection 注销一条持续连接。
func (m *RelayKeyManager) UnregisterConnection(keyID string, closer io.Closer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if connections := m.connections[keyID]; connections != nil {
		delete(connections, closer)
		if len(connections) == 0 {
			delete(m.connections, keyID)
		}
	}
}

// CloseAllConnections 结束全部持续连接，用于业务端退出。
func (m *RelayKeyManager) CloseAllConnections() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for keyID := range m.connections {
		m.terminateConnectionsLocked(keyID)
	}
}

// mutateKeyLocked 在记录可用时找到指定 Key，在副本上执行修改并落盘（调用方持有锁）。
// 落盘成功后才替换内存状态；落盘失败时内存记录保持原样。
func (m *RelayKeyManager) mutateKeyLocked(ctx context.Context, id string, mutate func(*types.RelayKey)) (*types.RelayKey, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.problem != nil {
		return nil, m.problemLocked()
	}
	next := m.snapshotLocked()
	key := findRelayKeyPtr(next, id)
	if key == nil {
		return nil, fmt.Errorf("中转 Key 不存在")
	}
	mutate(key)
	if err := m.commitLocked(next); err != nil {
		return nil, err
	}
	return key, nil
}

// snapshotLocked 复制当前记录切片，供变更前构造新状态（调用方持有锁）。
func (m *RelayKeyManager) snapshotLocked() []types.RelayKey {
	next := make([]types.RelayKey, len(m.keys))
	copy(next, m.keys)
	return next
}

// commitLocked 先落盘候选状态，成功后才替换内存记录并解除不可用状态（调用方持有锁）。
func (m *RelayKeyManager) commitLocked(next []types.RelayKey) error {
	if err := writeRelayKeys(m.dataDir, types.RelayKeysConfig{Keys: next}); err != nil {
		return err
	}
	m.keys = next
	m.problem = nil
	return nil
}

// problemLocked 返回记录不可用的错误（调用方持有锁）。
func (m *RelayKeyManager) problemLocked() error {
	return fmt.Errorf("中转 Key 记录不可用：%w", m.problem)
}

func (m *RelayKeyManager) keyExistsLocked(id string) bool {
	return findRelayKeyPtr(m.keys, id) != nil
}

// keyUsableLocked 判断指定 Key 当前是否可用于建立持续连接（调用方持有锁）。
func (m *RelayKeyManager) keyUsableLocked(id string) bool {
	if m.problem != nil {
		return false
	}
	key := findRelayKeyPtr(m.keys, id)
	return key != nil && key.Enabled && !relayKeyExpired(*key, m.now())
}

func (m *RelayKeyManager) terminateConnectionsLocked(keyID string) {
	connections := m.connections[keyID]
	if len(connections) == 0 {
		delete(m.connections, keyID)
		return
	}
	for closer := range connections {
		_ = closer.Close()
	}
	delete(m.connections, keyID)
}

func findRelayKey(keys []types.RelayKey, id string) (types.RelayKey, bool) {
	for _, key := range keys {
		if key.ID == id {
			return key, true
		}
	}
	return types.RelayKey{}, false
}

func findRelayKeyPtr(keys []types.RelayKey, id string) *types.RelayKey {
	for index := range keys {
		if keys[index].ID == id {
			return &keys[index]
		}
	}
	return nil
}

func relayKeyView(key types.RelayKey) types.RelayKeyView {
	return types.RelayKeyView{
		ID:         key.ID,
		Name:       key.Name,
		Enabled:    key.Enabled,
		ExpiresAt:  key.ExpiresAt,
		CreatedAt:  key.CreatedAt,
		LastUsedAt: key.LastUsedAt,
	}
}

func relayKeyExpired(key types.RelayKey, now time.Time) bool {
	if key.ExpiresAt == nil {
		return false
	}
	expires, err := time.Parse(time.RFC3339Nano, *key.ExpiresAt)
	if err != nil {
		return true
	}
	return !expires.After(now)
}

// newRandomRelayKey 使用 crypto/rand 生成 32 字节随机内容，以 URL 安全 base64 编码并加上 ebr_ 前缀，
// 与业务长期 Key 明确区分，且不命中第三方厂商密钥扫描规则。
func newRandomRelayKey() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "ebr_" + base64.RawURLEncoding.EncodeToString(value), nil
}
