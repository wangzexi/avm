//go:build darwin && arm64

package proxylock

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func Acquire(root string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(root, "proxy.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, errors.New("代理正在被另一项操作修改，请稍后重试")
	}
	return f, nil
}
