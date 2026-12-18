//go:build darwin && arm64

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework Foundation
void avmAskMicrophone(void);
*/
import "C"

import (
	"context"
	"os"

	"local.avm/vm/internal/share"
)

// askPermissions has macOS put its questions now, while the user is likely at
// the computer, rather than when the guest first needs the answer, which may be
// hours later and unattended. macOS asks only what it has not been told, and
// nothing here waits for the answer before the guest can start.
func askPermissions(root string) {
	prefs := loadPreferences(root)
	if prefs.Microphone {
		C.avmAskMicrophone()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	folders, err := share.Load(root, home)
	if err != nil {
		return
	}
	for _, f := range folders {
		if f.On {
			// Listing a protected folder is what raises the question.
			_, _ = os.ReadDir(f.Path)
		}
	}
	// macOS confirms screen recording once more at the first picture taken.
	if loadPreferences(root).GuestScreen && hostPermissions().Screen {
		_, _ = screenshot(context.Background(), 1)
	}
}
