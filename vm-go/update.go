//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"local.avm/vm/internal/update"
)

// appBundle 是当前可执行文件所在的应用包。
func appBundle() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	// <bundle>/Contents/MacOS/<program>
	return filepath.Dir(filepath.Dir(filepath.Dir(executable))), nil
}

// pendingVersion 是已装到磁盘、重新打开应用后才会用上的版本，没有则为空。
func pendingVersion() string {
	bundle, err := appBundle()
	if err != nil {
		return ""
	}
	return update.Pending(bundle)
}

// updateMessage 说明更新的结果。installed 是这次装上的版本，为空时看磁盘上是否
// 已有尚未运行的新版，避免显示旧版本号的同时说“已经是最新版本”。
func updateMessage(installed, pending string) string {
	switch {
	case installed != "":
		return "已更新到 " + installed + "，重新打开应用后生效"
	case pending != "":
		return pending + " 已安装，重新打开应用后生效"
	}
	return "已经是最新版本"
}

// installUpdate 由设置页和命令行共用，以当前可执行文件所在的应用包为更新目标。
func installUpdate() (string, error) {
	source, ok := update.Release()
	if !ok {
		return "", errors.New("这个版本不支持自动更新")
	}
	bundle, err := appBundle()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	return source.Update(ctx, bundle)
}

func (w *routingWindow) updateNow() {
	version, err := installUpdate()
	message := updateMessage(version, pendingVersion())
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-network: update:", err)
		message = "没能更新，请检查网络后再试"
	}
	send(map[string]any{"action": C.avmActionSettings, "message": message})
}
