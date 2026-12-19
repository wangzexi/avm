//go:build darwin && arm64

package main

/*
#cgo CFLAGS: -fobjc-arc
#include "desktop.h"
*/
import "C"

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"
	"local.avm/vm/internal/localunix"
)

type fitDisplay struct {
	size   func() (float64, float64)
	resize func(float64, float64) error
	auto   func(bool) error
}

func singleFitDisplay(window vmWindow) (fitDisplay, error) {
	if window.vm.State() != vz.VirtualMachineStateRunning {
		return fitDisplay{}, errors.New("子电脑没有运行")
	}
	devices := window.vm.GraphicsDevices()
	if len(devices) != 1 {
		return fitDisplay{}, errors.New("屏幕适配需要一块显示器")
	}
	displays := devices[0].Displays()
	if len(displays) != 1 {
		return fitDisplay{}, errors.New("屏幕适配需要一块显示器")
	}
	display := displays[0]
	return fitDisplay{size: display.SizeInPixels, resize: display.ReconfigureWithSizeInPixels, auto: func(on bool) error {
		value := C.int(0)
		if on {
			value = 1
		}
		C.avmDesktopSetAutoDisplay(value)
		return nil
	}}, nil
}

func listenDesktopFit(root string, display func() (fitDisplay, error)) (func(), error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil, errors.New("屏幕适配需要主电脑当前用户拥有的私有配置目录")
	}
	path := filepath.Join(root, "desktop-fit.sock")
	if entry, err := os.Lstat(path); err == nil {
		if entry.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("屏幕适配套接字路径已被占用")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listenPath, cleanup, err := localunix.Path(path, false)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", listenPath)
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		cleanup()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		// 进程重启时先恢复前一连接的尺寸，再受理新网关的请求。
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serveDesktopFit(ctx, conn, display)
		}
	}()
	return func() {
		cancel()
		_ = listener.Close()
		<-finished
		cleanup()
	}, nil
}

func serveDesktopFit(ctx context.Context, conn net.Conn, open func() (fitDisplay, error)) {
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	var display fitDisplay
	var oldWidth, oldHeight float64
	active := false
	restore := func() error {
		if !active {
			return nil
		}
		active = false
		return errors.Join(display.resize(oldWidth, oldHeight), display.auto(true))
	}
	defer func() {
		if err := restore(); err != nil {
			fmt.Fprintln(os.Stderr, "恢复子电脑显示器：", err)
		}
	}()
	var packet [4]byte
	for ctx.Err() == nil {
		if _, err := io.ReadFull(conn, packet[:]); err != nil {
			return
		}
		width := binary.BigEndian.Uint16(packet[:2])
		height := binary.BigEndian.Uint16(packet[2:])
		var err error
		switch {
		case width == 0 && height == 0:
			err = restore()
		case width < 100 || height < 100 || width > 1920 || height > 1920 ||
			int(width) > 4*int(height) || int(height) > 4*int(width):
			err = errors.New("屏幕适配尺寸无效")
		default:
			initial := !active
			if initial {
				display, err = open()
				if err == nil {
					oldWidth, oldHeight = display.size()
					if oldWidth <= 0 || oldHeight <= 0 {
						err = errors.New("无法读取子电脑的当前分辨率")
					}
				}
				if err == nil {
					err = display.auto(false)
					active = err == nil
				}
			}
			if err == nil {
				err = display.resize(float64(width), float64(height))
				if err != nil && initial {
					err = errors.Join(err, restore())
				}
			}
		}
		status := byte(0)
		if err != nil {
			status = 1
			fmt.Fprintln(os.Stderr, "调整子电脑显示器：", err)
		}
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write([]byte{status}); err != nil {
			return
		}
	}
}
