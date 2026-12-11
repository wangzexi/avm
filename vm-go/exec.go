//go:build darwin && arm64

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	vz "github.com/Code-Hex/vz/v4"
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
				if err := bridgeExec(conn, vm); err != nil {
					_ = json.NewEncoder(conn).Encode(struct {
						Status int    `json:"status"`
						Output []byte `json:"output"`
					}{125, []byte(fmt.Sprintf("avm exec: %v\n", err))})
				}
			}()
		}
	}()
	return listener, nil
}

func bridgeExec(client *net.UnixConn, vm *vz.VirtualMachine) error {
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	frame, err := bufio.NewReaderSize(client, 65536).ReadSlice('\n')
	if err != nil {
		return err
	}
	devices := vm.SocketDevices()
	if len(devices) != 1 {
		return errors.New("guest command socket unavailable")
	}
	guest, err := devices[0].Connect(4050)
	if err != nil {
		return err
	}
	defer guest.Close()
	if _, err := guest.Write(frame); err != nil {
		return err
	}
	written, err := io.Copy(client, guest)
	if written != 0 {
		return nil
	}
	if err == nil {
		err = errors.New("guest command channel returned no reply")
	}
	return err
}
