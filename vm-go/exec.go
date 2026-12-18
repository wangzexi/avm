//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"

	vz "github.com/Code-Hex/vz/v4"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/localunix"
)

func listenExec(path string, vm *vz.VirtualMachine) (func(), error) {
	if info, err := os.Lstat(path); err == nil {
		// The caller holds the profile lock, so an existing socket can be left by a previous crash.
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("exec path is not a socket: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	address, cleanup, err := localunix.Path(path, false)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		cleanup()
		return nil, err
	}
	stop := sync.OnceFunc(func() {
		_ = listener.Close()
		cleanup()
	})
	if err := os.Chmod(path, 0600); err != nil {
		stop()
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if err := guest.Serve(conn, func() (net.Conn, error) { return dialGuest(vm) }); err != nil {
					fmt.Fprintln(os.Stderr, "avm-vm-go: exec:", err)
				}
			}()
		}
	}()
	return stop, nil
}

// dialGuest reaches the Guest Agent over vsock.
func dialGuest(vm *vz.VirtualMachine) (net.Conn, error) {
	devices := vm.SocketDevices()
	if len(devices) != 1 {
		return nil, errors.New("子电脑命令套接字不可用")
	}
	conn, err := devices[0].Connect(guest.Port)
	if err != nil {
		return nil, err
	}
	return conn, nil
}
