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

const updateEvery = 6 * time.Hour

// installUpdate replaces the application this process was started from and
// returns the new version, or "" when there is nothing newer.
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

// keepUpdated installs new releases while the guest runs. This process goes on
// running the old code until the guest is next started.
func keepUpdated(root string, done <-chan struct{}) {
	if _, ok := update.Release(); !ok {
		return
	}
	wait := time.NewTimer(time.Minute)
	defer wait.Stop()
	for {
		select {
		case <-done:
			return
		case <-wait.C:
		}
		if loadPreferences(root).AutoUpdate {
			if version, err := installUpdate(); err != nil {
				fmt.Fprintln(os.Stderr, "avm-vm-go: update:", err)
			} else if version != "" {
				fmt.Println("avm-vm-go: updated to", version)
			}
		}
		wait.Reset(updateEvery)
	}
}

// updateNow is the 检查更新 button.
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
