//go:build darwin && arm64

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Virtualization -framework AVFoundation -framework WebKit
#include <stdlib.h>
#include "desktop.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/cgo"
	"time"
	"unsafe"

	vz "github.com/Code-Hex/vz/v4"
	"local.avm/vm/internal/guestscreen"
	"local.avm/vm/internal/profile"
)

// actionHandler receives what the user does in this process's windows.
type actionHandler interface {
	handle(action int, input string) error
}

// vmWindow handles the title bar of the VM process.
type vmWindow struct {
	opts    options
	vm      *vz.VirtualMachine
	quit    context.Context
	stop    context.CancelFunc
	routing *routingProcess
}

func (w vmWindow) handle(action int, input string) error {
	switch action {
	case C.avmActionRequestQuit:
		if guestStopped(w.vm) {
			w.stop()
		} else if w.quit.Err() == nil {
			C.avmDesktopConfirmQuit()
		}
	case C.avmActionShutdown:
		w.stop()
	case C.avmActionOpenNetwork:
		if w.quit.Err() == nil {
			return w.routing.open(w.opts)
		}
	}
	return nil
}

func openDesktop(w vmWindow, requests <-chan struct{}, session func(func(bool)) error) error {
	view, err := vz.NewVirtualMachineView(w.vm)
	if err != nil {
		w.stop()
		return errors.Join(err, session(func(bool) {}))
	}
	defer view.Close()
	if err := view.SetAutomaticallyReconfiguresDisplay(true); err != nil {
		w.stop()
		return errors.Join(err, session(func(bool) {}))
	}
	handle := cgo.NewHandle(actionHandler(w))
	defer handle.Delete()
	if err := view.WithNativeView(func(pointer unsafe.Pointer) error {
		C.avmDesktopPrepare(pointer, C.uintptr_t(handle))
		return nil
	}); err != nil {
		w.stop()
		return errors.Join(err, session(func(bool) {}))
	}
	stopScreen, err := guestscreen.Listen(w.opts.root, desktopScreen{vm: w.vm}, func() bool {
		return loadPreferences(w.opts.root).HostScreen
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动子电脑屏幕服务：", err)
		stopScreen = func() {}
	}
	defer stopScreen()
	stopScreenOnQuit := context.AfterFunc(w.quit, stopScreen)
	defer stopScreenOnQuit()
	done := make(chan struct{})
	defer close(done)
	go showNetworkState(w.opts, done)
	stopFit, err := listenDesktopFit(w.opts.root, func() (fitDisplay, error) {
		return singleFitDisplay(w)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动子电脑屏幕适配服务：", err)
		stopFit = func() {}
	}
	go func() {
		for {
			select {
			case <-requests:
				_ = w.handle(C.avmActionRequestQuit, "")
			case <-done:
				return
			}
		}
	}()
	closing := func(active bool) {
		if active {
			C.avmDesktopClosing(1, 0)
		} else if w.quit.Err() == nil {
			C.avmDesktopClosing(0, 0)
		}
	}
	stopShowing := context.AfterFunc(w.quit, func() { C.avmDesktopClosing(1, 1) })
	defer stopShowing()
	finished := make(chan error, 1)
	go func() {
		err := session(closing)
		stopScreen()
		stopFit()
		finished <- err
		C.avmDesktopStop()
	}()
	C.avmDesktopRun()
	select {
	case err := <-finished:
		if err != nil && !errors.Is(err, errRestart) && w.quit.Err() != nil {
			// 启动器收到普通退出状态后才会直接退出。
			fmt.Fprintln(os.Stderr, "avm-vm-go:", err)
			return nil
		}
		return err
	default:
		w.stop()
		return <-finished
	}
}

// showNetworkState keeps the full screen toolbar's network light current.
func showNetworkState(opts options, done <-chan struct{}) {
	config := opts.proxy
	if config == "" {
		config = filepath.Join(opts.root, "singbox.json")
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		status, err := profile.ReadStatus(filepath.Dir(config))
		ok := C.int(0)
		if err == nil && status.State != "blocked" && configMatches(config, status.AppliedHash) {
			ok = 1
		}
		C.avmDesktopNetwork(ok)
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}
}

//export avmDesktopAction
func avmDesktopAction(callback C.uintptr_t, action C.int, input *C.char) {
	handler := cgo.Handle(callback).Value().(actionHandler)
	value := C.GoString(input)
	go func() {
		if err := handler.handle(int(action), value); err != nil {
			message := C.CString(err.Error())
			defer C.free(unsafe.Pointer(message))
			C.avmDesktopMessage(message)
		}
	}()
}
