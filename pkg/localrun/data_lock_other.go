//go:build !windows && !unix

package localrun

import "errors"

// ErrUnsupportedPlatform 表示当前平台不支持数据目录进程锁。
var ErrUnsupportedPlatform = errors.New("数据目录锁在当前平台不受支持")

func acquireDataLock(path string) (*DataLock, error) {
	return nil, ErrUnsupportedPlatform
}
