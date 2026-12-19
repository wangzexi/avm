//go:build with_tailscale

package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
)

type tailnetDesktop struct {
	root    string
	mu      sync.Mutex
	service *webDesktop
	cancel  context.CancelFunc
}

func (n *tailnetNode) setWebDesktop(on bool) {
	d := &n.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	if on && d.service == nil {
		ctx, cancel := context.WithCancel(n.stack.ctx)
		d.cancel = cancel
		d.service = newWebDesktop(ctx, func(ctx context.Context) (net.Conn, error) {
			return n.gateway.dialGuest(ctx, "tcp", 5900)
		}, func(ctx context.Context) (net.Conn, error) {
			return dialDesktopFit(ctx, d.root)
		})
	} else if !on && d.service != nil {
		d.cancel()
		d.service, d.cancel = nil, nil
	}
}

func (n *tailnetNode) webDesktop() *webDesktop {
	n.desktop.mu.Lock()
	defer n.desktop.mu.Unlock()
	return n.desktop.service
}

func (n *tailnetNode) serveWebDesktop(ctx context.Context, conn net.Conn, service *webDesktop) {
	service.serveHTTP(ctx, conn)
}

func dialDesktopFit(ctx context.Context, root string) (net.Conn, error) {
	const name = "desktop-fit.sock"
	path := filepath.Join(root, name)
	if len(path) >= 104 {
		// macOS 的 sun_path 只容纳 103 个字节。
		dir, err := os.MkdirTemp("/tmp", "avm-desktop-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		link := filepath.Join(dir, "d")
		if err := os.Symlink(root, link); err != nil {
			return nil, err
		}
		path = filepath.Join(link, name)
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
