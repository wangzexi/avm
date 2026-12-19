package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// 用虚拟子电脑验证实际的明文 HTTP 入口，包括升级后双向数据传输。
func TestWebDesktopHTTPBridge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	guest, upstream := net.Pipe()
	defer guest.Close()
	defer upstream.Close()
	d := newWebDesktop(ctx, func(context.Context) (net.Conn, error) { return upstream, nil }, nil)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go d.serveHTTP(ctx, conn)
		}
	}()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	const origin = "http://100.64.0.1:8080"
	for path, mime := range map[string]string{"/": "text/html", "/manifest.webmanifest": "application/manifest+json", "/desktop.js": "javascript", "/apple-adaptive.js": "javascript", "/zdesk/zdesk_apple_adaptive_bg.wasm": "application/wasm", "/novnc/core/rfb.js": "javascript", "/icon-192.png": "image/png", "/icon-512.png": "image/png", "/icon-180.png": "image/png"} {
		res, err := client.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self' 'wasm-unsafe-eval'") {
			t.Fatal("CSP must allow same-origin WebAssembly compilation")
		}
		n, err := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if err != nil || n == 0 || res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), mime) {
			t.Fatalf("%s: %v %v %v", path, res.Status, res.Header, err)
		}
	}
	ws, _, err := websocket.Dial(ctx, "ws://100.64.0.1:8080/ws?session="+strings.Repeat("a", 32), &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	browser := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	deadline, _ := ctx.Deadline()
	guest.SetDeadline(deadline)
	transfer := func(from, to net.Conn, data []byte) {
		t.Helper()
		sent := make(chan error, 1)
		go func() { _, err := from.Write(data); sent <- err }()
		got := make([]byte, len(data))
		if _, err := io.ReadFull(to, got); err != nil {
			t.Fatal(err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) {
			t.Fatal("转发数据不一致")
		}
	}
	transfer(guest, browser, []byte("RFB 003.889\n"))
	transfer(browser, guest, []byte("RFB 003.008\n"))
	transfer(guest, browser, []byte{1, 30})
	transfer(browser, guest, []byte{30})
	transfer(guest, browser, append([]byte{0, 2, 0, 64}, make([]byte, 128)...))
	transfer(browser, guest, make([]byte, 192))
	transfer(guest, browser, make([]byte, 4))
	transfer(browser, guest, []byte{1})
	transfer(guest, browser, bytes.Repeat([]byte{0x55}, 128*1024))
	transfer(browser, guest, []byte{4, 1, 0, 0, 0, 0, 0, 65})
}
