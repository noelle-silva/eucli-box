//go:build unix

package localrun

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func acquireDataLock(path string) (*DataLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开数据目录锁文件失败：%w", err)
	}
	fd := int(file.Fd())
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("LOCAL_BOX_DATA_IN_USE：%w", err)
		}
		return nil, fmt.Errorf("获取数据目录锁失败：%w", err)
	}
	return &DataLock{
		path: path,
		release: func() error {
			unlockErr := syscall.Flock(fd, syscall.LOCK_UN)
			closeErr := file.Close()
			if unlockErr != nil || closeErr != nil {
				return fmt.Errorf("释放数据独占证明失败：%w", errors.Join(unlockErr, closeErr))
			}
			return nil
		},
	}, nil
}
