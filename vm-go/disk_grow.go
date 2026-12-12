//go:build darwin && arm64

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"local.avm/vm/internal/diskgrow"
)

const diskGrowErrorFile = "disk-grow-error.txt"

func applyDiskTarget(bundle string, target int) {
	if target == 0 {
		return
	}
	status := filepath.Join(bundle, diskGrowErrorFile)
	if err := diskgrow.Grow(filepath.Join(bundle, "disk.img"), target, plistCommand); err != nil {
		message := fmt.Sprintf("硬盘扩容至 %d GB 失败，继续使用原硬盘启动：%v", target, err)
		fmt.Fprintln(os.Stderr, message)
		if err := replaceFile(status, []byte(message)); err != nil {
			fmt.Fprintln(os.Stderr, "记录扩容状态:", err)
		}
		return
	}
	_ = os.Remove(status)
}
