//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"local.avm/vm/internal/proxylock"
)

func saveProxyIf(gateway, active string, data []byte, expected *string) error {
	return (&windowProcesses{}).saveProxyIf(gateway, active, data, expected)
}

func (p *windowProcesses) saveProxyIf(gateway, active string, data []byte, expected *string) error {
	lock, err := proxylock.Acquire(filepath.Dir(active))
	if err != nil {
		return err
	}
	defer lock.Close()
	if expected != nil {
		actual, err := savedHash(active)
		if err != nil {
			return err
		}
		if actual != *expected {
			return errors.New("配置已被其他操作修改，请重新打开网络线路")
		}
	}
	if gateway == "" {
		return errors.New("代理网关未启用")
	}
	tmp, err := os.CreateTemp(filepath.Dir(active), ".gateway-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if output, err := p.run(15*time.Second, gateway, "check", tmp.Name()); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("代理配置检查超时")
		}
		return fmt.Errorf("代理配置检查失败：%s", strings.TrimSpace(string(output)))
	}
	return os.Rename(tmp.Name(), active)
}
