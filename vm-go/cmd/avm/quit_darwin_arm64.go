//go:build darwin && arm64

package main

/*
#cgo LDFLAGS: -framework AppKit
int avmLauncherSystemQuit(void);
*/
import "C"

func systemQuitRequested() bool {
	return C.avmLauncherSystemQuit() != 0
}
