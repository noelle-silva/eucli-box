//go:build !windows

package accesssystem

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	localSecretKeyEnv    = "EUCLI_BOX_SECRET_KEY_PATH"
	localSecretKeyLength = 32
)

var localSecretMagic = []byte{'E', 'B', 'X', '1'}

// protectSecret 在非 Windows 平台使用当前用户独占主密钥（0600 权限文件）配合 AES-256-GCM 加密明文内容。
// 失败时明确报错，绝不退回明文保存。
func protectSecret(ctx context.Context, plainSecret string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("本地密钥加密已取消：%w", err)
		}
	}
	masterKey, err := loadOrCreateLocalMasterKey()
	if err != nil {
		return "", fmt.Errorf("加载本地保护主密钥失败：%w", err)
	}
	aead, err := newLocalSecretAEAD(masterKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成加密随机数失败：%w", err)
	}
	payload := make([]byte, 0, len(localSecretMagic)+len(nonce)+len(plainSecret)+aead.Overhead())
	payload = append(payload, localSecretMagic...)
	payload = append(payload, nonce...)
	payload = aead.Seal(payload, nonce, []byte(plainSecret), localSecretMagic)
	return base64.StdEncoding.EncodeToString(payload), nil
}

// unprotectSecret 在非 Windows 平台使用当前用户独占主密钥解密 AES-256-GCM 密文内容。
func unprotectSecret(ctx context.Context, encryptedSecret string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("本地密钥解密已取消：%w", err)
		}
	}
	encryptedBase64 := strings.TrimSpace(encryptedSecret)
	if encryptedBase64 == "" {
		return "", errors.New("本地加密内容为空")
	}
	payload, err := base64.StdEncoding.DecodeString(encryptedBase64)
	if err != nil {
		return "", fmt.Errorf("本地加密内容无效：%w", err)
	}
	masterKey, err := loadLocalMasterKey()
	if err != nil {
		return "", fmt.Errorf("读取本地保护主密钥失败：%w", err)
	}
	aead, err := newLocalSecretAEAD(masterKey)
	if err != nil {
		return "", err
	}
	headerLen := len(localSecretMagic) + aead.NonceSize()
	if len(payload) < headerLen+aead.Overhead() || !bytes.Equal(payload[:len(localSecretMagic)], localSecretMagic) {
		return "", errors.New("本地加密内容格式无效")
	}
	nonce := payload[len(localSecretMagic):headerLen]
	ciphertext := payload[headerLen:]
	plainBytes, err := aead.Open(nil, nonce, ciphertext, localSecretMagic)
	if err != nil {
		return "", fmt.Errorf("本地密钥解密失败：%w", err)
	}
	return string(plainBytes), nil
}

func newLocalSecretAEAD(masterKey []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 加密器失败：%w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 加密器失败：%w", err)
	}
	return aead, nil
}

func resolveLocalMasterKeyPath() (string, error) {
	if custom := strings.TrimSpace(os.Getenv(localSecretKeyEnv)); custom != "" {
		return filepath.Abs(custom)
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("无法定位当前用户配置目录：%w", err)
	}
	return filepath.Join(configDir, "eucli-box", "secret.key"), nil
}

func loadLocalMasterKey() ([]byte, error) {
	keyPath, err := resolveLocalMasterKeyPath()
	if err != nil {
		return nil, err
	}
	return readMasterKeyFile(keyPath)
}

func loadOrCreateLocalMasterKey() ([]byte, error) {
	keyPath, err := resolveLocalMasterKeyPath()
	if err != nil {
		return nil, err
	}
	if existing, err := readMasterKeyFile(keyPath); err == nil {
		return existing, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("建立本地密钥目录失败：%w", err)
	}
	candidate := make([]byte, localSecretKeyLength)
	if _, err := io.ReadFull(rand.Reader, candidate); err != nil {
		return nil, fmt.Errorf("生成本地保护主密钥失败：%w", err)
	}
	created, err := writeMasterKeyExclusive(keyPath, candidate)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return readMasterKeyFile(keyPath)
		}
		return nil, err
	}
	return created, nil
}

func writeMasterKeyExclusive(keyPath string, key []byte) ([]byte, error) {
	file, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	encoded := []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	_, writeErr := file.Write(encoded)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(keyPath)
		return nil, fmt.Errorf("写入本地保护主密钥失败：%w", errors.Join(writeErr, syncErr, closeErr))
	}
	return key, nil
}

func readMasterKeyFile(keyPath string) ([]byte, error) {
	info, err := os.Lstat(keyPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		return nil, fmt.Errorf("本地保护主密钥路径非法：%s", keyPath)
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("本地保护主密钥格式无效：%w", err)
	}
	if len(decoded) != localSecretKeyLength {
		return nil, fmt.Errorf("本地保护主密钥长度无效：%d", len(decoded))
	}
	return decoded, nil
}
