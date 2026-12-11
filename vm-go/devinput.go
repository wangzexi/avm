//go:build darwin && arm64

package main

/*
#include <stdlib.h>
#include "desktop.h"
*/
import "C"

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

// serveDevInput listens on <root>/input.sock when AVM_DEV_INPUT=1. It lets
// automated tests drive the guest's setup screens without the host console
// being unlocked. Commands, one per line:
//
//	key <keycode> [modifier-flags]
//	click <x> <y>     (points in the guest view, origin top-left)
//	shot <png-path>   (capture of the VM window)
//	vnc               (port of the AVM_DEV_VNC server, 0 if off)
//	toolbar           (open the full screen toolbar, to capture it in a shot)
func serveDevInput(root string) (func(), error) {
	if os.Getenv("AVM_DEV_INPUT") != "1" {
		return func() {}, nil
	}
	path := filepath.Join(root, "input.sock")
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				lines := bufio.NewScanner(conn)
				for lines.Scan() {
					fmt.Fprintln(conn, devInput(devFields(lines.Text())))
				}
			}()
		}
	}()
	return func() { listener.Close(); _ = os.Remove(path) }, nil
}

// devFields splits a command line, keeping a screenshot path whole because
// profile paths contain spaces.
func devFields(line string) []string {
	if path, ok := strings.CutPrefix(strings.TrimSpace(line), "shot "); ok {
		return []string{"shot", strings.TrimSpace(path)}
	}
	return strings.Fields(line)
}

func devInput(fields []string) string {
	number := func(i int) (float64, bool) {
		if i >= len(fields) {
			return 0, false
		}
		v, err := strconv.ParseFloat(fields[i], 64)
		return v, err == nil
	}
	switch {
	case len(fields) >= 2 && fields[0] == "key":
		code, ok := number(1)
		if !ok {
			return "error: keycode"
		}
		flags, _ := number(2)
		C.avmDesktopKey(C.uint16_t(code), C.uint64_t(flags))
	case len(fields) == 1 && fields[0] == "toolbar":
		C.avmDesktopShowToolbar()
	case len(fields) == 1 && fields[0] == "vnc":
		return fmt.Sprintf("ok %d", int(C.avmDesktopVNCPort()))
	case len(fields) == 2 && fields[0] == "shot":
		path := C.CString(fields[1])
		defer C.free(unsafe.Pointer(path))
		if C.avmDesktopSnapshot(path) != 0 {
			return "error: snapshot failed"
		}
	case len(fields) == 3 && fields[0] == "click":
		x, okX := number(1)
		y, okY := number(2)
		if !okX || !okY {
			return "error: coordinates"
		}
		C.avmDesktopClick(C.double(x), C.double(y))
	default:
		return "error: unknown command"
	}
	return "ok"
}
