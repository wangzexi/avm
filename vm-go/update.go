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

// installUpdate 由设置页和命令行共用，以当前可执行文件所在的应用包为更新目标。
func installUpdate() (string, error) {
	source, ok := update.Release()
	if !ok {
		return "", errors.New("这个版本不支持自动更新")
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	// <bundle>/Contents/MacOS/<program>
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	return source.Update(ctx, bundle)
}

func (w *routingWindow) updateNow() {
	version, err := installUpdate()
	message := "已经是最新版本"
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "avm-network: update:", err)
		message = "没能更新，请检查网络后再试"
	case version != "":
		message = "已更新到 " + version + "，子电脑不用重启"
	}
	send(map[string]any{"action": C.avmActionSettings, "message": message})
}
