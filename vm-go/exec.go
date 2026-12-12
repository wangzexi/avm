//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"net"
	"os"

	vz "github.com/Code-Hex/vz/v4"

	"local.avm/vm/internal/guest"
)

func listenExec(path string, vm *vz.VirtualMachine) (*net.UnixListener, error) {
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
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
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
	return listener, nil
}

// dialGuest reaches the Guest Agent over vsock.
func dialGuest(vm *vz.VirtualMachine) (net.Conn, error) {
	devices := vm.SocketDevices()
	if len(devices) != 1 {
		return nil, errors.New("guest command socket unavailable")
	}
	conn, err := devices[0].Connect(guest.Port)
	if err != nil {
		return nil, err
	}
	return conn, nil
}
