//go:build windows

package accesssystem

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const cryptProtectUIForbidden = 0x1

var (
	dpapiCrypt32            = syscall.NewLazyDLL("crypt32.dll")
	dpapiCryptProtectData   = dpapiCrypt32.NewProc("CryptProtectData")
	dpapiCryptUnprotectData = dpapiCrypt32.NewProc("CryptUnprotectData")

	dpapiKernel32  = syscall.NewLazyDLL("kernel32.dll")
	dpapiLocalFree = dpapiKernel32.NewProc("LocalFree")
)

type dpapiDataBlob struct {
	cbData uint32
	pbData *byte
}

var dpapiEmptySentinel byte

func newDPAPIBlob(data []byte) *dpapiDataBlob {
	if len(data) == 0 {
		return &dpapiDataBlob{
			cbData: 0,
			pbData: &dpapiEmptySentinel,
		}
	}
	return &dpapiDataBlob{
		cbData: uint32(len(data)),
		pbData: &data[0],
	}
}

func copyAndFreeDPAPIBlob(blob *dpapiDataBlob) []byte {
	if blob.pbData == nil {
		return nil
	}
	defer func() {
		_, _, _ = dpapiLocalFree.Call(uintptr(unsafe.Pointer(blob.pbData)))
	}()
	if blob.cbData == 0 {
		return []byte{}
	}
	src := unsafe.Slice(blob.pbData, blob.cbData)
	out := make([]byte, len(src))
	copy(out, src)
	return out
}

// protectSecret 直接调用 Win32 CryptProtectData（DPAPI CurrentUser 范围）加密明文内容。
// 不再拉起 PowerShell 子进程，避免命令行暴露明文与写入宿主 %USERPROFILE%\AppData，且与原有 DPAPI 密文完全互通。
func protectSecret(ctx context.Context, plainSecret string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", fmt.Errorf("DPAPI 加密失败：%w", ctx.Err())
	}
	plainBytes := []byte(plainSecret)
	inBlob := newDPAPIBlob(plainBytes)
	var outBlob dpapiDataBlob
	r1, _, callErr := dpapiCryptProtectData.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	runtime.KeepAlive(plainBytes)
	if r1 == 0 {
		return "", fmt.Errorf("DPAPI 加密失败：%w", callErr)
	}
	encryptedBytes := copyAndFreeDPAPIBlob(&outBlob)
	if len(encryptedBytes) == 0 {
		return "", errors.New("DPAPI 加密失败：未返回密文内容")
	}
	return base64.StdEncoding.EncodeToString(encryptedBytes), nil
}

// unprotectSecret 直接调用 Win32 CryptUnprotectData（DPAPI CurrentUser 范围）解密内容。
// 失败时明确报错，不返回空值冒充成功。
func unprotectSecret(ctx context.Context, encryptedSecret string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", fmt.Errorf("DPAPI 解密失败：%w", ctx.Err())
	}
	encryptedBase64 := strings.TrimSpace(encryptedSecret)
	if encryptedBase64 == "" {
		return "", errors.New("DPAPI 加密内容无效：内容为空")
	}
	encryptedBytes, err := base64.StdEncoding.DecodeString(encryptedBase64)
	if err != nil {
		return "", fmt.Errorf("DPAPI 加密内容无效：%w", err)
	}
	if len(encryptedBytes) == 0 {
		return "", errors.New("DPAPI 加密内容无效：密文字节为空")
	}
	inBlob := newDPAPIBlob(encryptedBytes)
	var outBlob dpapiDataBlob
	r1, _, callErr := dpapiCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	runtime.KeepAlive(encryptedBytes)
	if r1 == 0 {
		return "", fmt.Errorf("DPAPI 解密失败：%w", callErr)
	}
	plainBytes := copyAndFreeDPAPIBlob(&outBlob)
	return string(plainBytes), nil
}
