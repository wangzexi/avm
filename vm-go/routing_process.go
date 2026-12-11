//go:build darwin && arm64

package main

/*
#include <stdlib.h>
#include "desktop.h"
*/
import "C"

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime/cgo"
	"sync"
	"time"
)

// The routing window runs in its own process so that they can be rebuilt and
// reopened while the VM keeps running. They share nothing with the VM process
// but the profile files, exec.sock and the shutdown signal.

var routingProcess struct {
	sync.Mutex
	pid int
}

func routingArgs(opts options) []string {
	args := []string{"-network", "-attached", "-root", opts.root}
	if opts.gateway != "" {
		args = append(args, "-gateway", opts.gateway)
	}
	if opts.proxy != "" {
		args = append(args, "-proxy", opts.proxy)
	}
	return args
}

func openRouting(opts options) error {
	routingProcess.Lock()
	defer routingProcess.Unlock()
	if routingProcess.pid != 0 {
		C.avmActivateProcess(C.int(routingProcess.pid))
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.Command(filepath.Join(filepath.Dir(executable), "avm-network"), routingArgs(opts)...)
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Start(); err != nil {
		return err
	}
	routingProcess.pid = command.Process.Pid
	go func() {
		_ = command.Wait()
		routingProcess.Lock()
		routingProcess.pid = 0
		routingProcess.Unlock()
	}()
	return nil
}

// runRouting serves the routing window. When attached, the
// parent is the VM process and the window closes with it. Without -attached it
// edits a profile with no VM, for development.
func runRouting(opts options, attached, firstRun bool) error {
	config := opts.proxy
	if config == "" {
		config = filepath.Join(opts.root, "singbox.json")
	}
	if attached {
		parent := os.Getppid()
		go func() {
			for os.Getppid() == parent {
				time.Sleep(time.Second)
			}
			C.avmDesktopStop()
		}()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	window := &routingWindow{root: opts.root, gateway: opts.gateway, config: config, home: home, attached: attached, firstRun: firstRun}
	var handler actionHandler = window
	handle := cgo.NewHandle(handler)
	defer handle.Delete()
	inDock := C.int(0)
	if firstRun {
		inDock = 1
	}
	C.avmRoutingRun(C.uintptr_t(handle), inDock)
	// The installer is a process of its own and must not outlive the window.
	window.stopCreating()
	return nil
}
