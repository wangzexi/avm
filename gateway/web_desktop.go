package main

import (
	"context"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// 明文 HTTP：入口只在 Tailscale 内，链路已由 WireGuard 加密，见 docs/design/remote-access.md。
const webDesktopPort uint16 = 8080

func webDesktopURL(host string) string {
	return "http://" + net.JoinHostPort(host, strconv.Itoa(int(webDesktopPort))) + "/"
}

//go:embed web
var desktopFiles embed.FS

type desktopWebSession struct {
	peer          string
	authenticated bool
}

type webDesktop struct {
	ctx     context.Context
	dial    func(context.Context) (net.Conn, error)
	fitDial func(context.Context) (net.Conn, error)
	files   fs.FS

	mu       sync.Mutex
	sessions map[string]*desktopWebSession
	owner    *desktopWebSession
	fit      net.Conn
}

func newWebDesktop(ctx context.Context, dial, fitDial func(context.Context) (net.Conn, error)) *webDesktop {
	files, _ := fs.Sub(desktopFiles, "web")
	d := &webDesktop{ctx: ctx, dial: dial, fitDial: fitDial, files: files, sessions: make(map[string]*desktopWebSession)}
	context.AfterFunc(ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.fit != nil {
			_ = d.fit.Close()
			d.fit, d.owner = nil, nil
		}
	})
	return d
}

func (d *webDesktop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.ctx.Err() != nil {
		http.Error(w, "网页远程桌面已关闭", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'self' ws://"+r.Host+"; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	switch r.URL.Path {
	case "/ws", "/fit":
		if r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "网页来源无效", http.StatusForbidden)
			return
		}
		id := r.URL.Query().Get("session")
		if _, err := hex.DecodeString(id); len(id) != 32 || err != nil {
			http.Error(w, "会话编号无效", http.StatusBadRequest)
			return
		}
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		if r.URL.Path == "/ws" {
			d.bridge(w, r, id, peer)
		} else {
			d.resize(w, r, id, peer)
		}
	default:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "请求方法无效", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if info, err := fs.Stat(d.files, path); err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(path, ".webmanifest") {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		http.FileServerFS(d.files).ServeHTTP(w, r)
	}
}

func (d *webDesktop) removeSession(id string, s *desktopWebSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, id)
	if d.owner == s {
		d.owner = nil
	}
}

func (d *webDesktop) bridge(w http.ResponseWriter, r *http.Request, id, peer string) {
	s := &desktopWebSession{peer: peer}
	d.mu.Lock()
	if d.sessions[id] != nil {
		d.mu.Unlock()
		http.Error(w, "会话编号已存在", http.StatusConflict)
		return
	}
	d.sessions[id] = s
	d.mu.Unlock()
	defer d.removeSession(id, s)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		return
	}
	// 升级后的连接仍随 Tailscale 节点和网页入口的生命周期结束。
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	browser := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer browser.Close()
	defer ws.CloseNow()
	dialCtx, stopDial := context.WithTimeout(ctx, dialTimeout)
	guest, err := d.dial(dialCtx)
	stopDial()
	if err != nil {
		_ = ws.Close(websocket.StatusTryAgainLater, "子电脑屏幕共享尚未就绪")
		return
	}
	defer guest.Close()
	defer context.AfterFunc(ctx, func() { _ = guest.Close() })()

	deadline := time.Now().Add(2 * time.Minute)
	_ = browser.SetDeadline(deadline)
	_ = guest.SetDeadline(deadline)
	if err := relayDesktopAuth(browser, guest); err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "Apple 屏幕共享认证失败")
		return
	}
	_ = browser.SetDeadline(time.Time{})
	_ = guest.SetDeadline(time.Time{})
	d.mu.Lock()
	s.authenticated = true
	d.mu.Unlock()

	go keepDesktopAlive(ctx, cancel, ws)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(guest, browser)
		cancel()
	}()
	_, _ = io.Copy(browser, guest)
	cancel()
	<-done
}

func keepDesktopAlive(ctx context.Context, cancel context.CancelFunc, ws *websocket.Conn) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			pingCtx, stop := context.WithTimeout(ctx, 10*time.Second)
			err := ws.Ping(pingCtx)
			stop()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

type desktopFitRequest struct {
	Mode   string `json:"mode"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func (d *webDesktop) resize(w http.ResponseWriter, r *http.Request, id, peer string) {
	if r.Method != http.MethodPost {
		http.Error(w, "请求方法无效", http.StatusMethodNotAllowed)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "需要 JSON 请求", http.StatusUnsupportedMediaType)
		return
	}
	var fit desktopFitRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fit); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "尺寸请求无效", http.StatusBadRequest)
		return
	}
	width, height, valid := desktopFitSize(fit.Width, fit.Height)
	if fit.Mode != "disable" && (fit.Mode != "enable" || !valid) {
		http.Error(w, "尺寸请求无效", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[id]
	if s == nil || !s.authenticated || s.peer != peer {
		http.Error(w, "需要已认证的屏幕共享会话", http.StatusUnauthorized)
		return
	}
	if d.ctx.Err() != nil {
		http.Error(w, "网页远程桌面已关闭", http.StatusServiceUnavailable)
		return
	}
	if fit.Mode != "enable" && d.owner != s {
		http.Error(w, "另一台设备拥有屏幕适配", http.StatusConflict)
		return
	}
	var err error
	if fit.Mode == "disable" {
		err = d.releaseFit()
	} else {
		err = d.applyFit(r.Context(), s, width, height)
	}
	if err != nil {
		http.Error(w, "子电脑暂时无法调整分辨率", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func desktopFitSize(width, height int) (uint16, uint16, bool) {
	if width < 100 || height < 100 || width > 8192 || height > 8192 ||
		width > 4*height || height > 4*width {
		return 0, 0, false
	}
	// 以两倍 CSS 像素为起点，限制最长边及总像素开销。
	width, height = width*2, height*2
	if longest := max(width, height); longest > 1920 {
		width, height = width*1920/longest, height*1920/longest
	}
	return uint16(width), uint16(height), true
}

func (d *webDesktop) applyFit(ctx context.Context, s *desktopWebSession, width, height uint16) error {
	if d.fit == nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		conn, err := d.fitDial(ctx)
		if err != nil {
			return err
		}
		d.fit = conn
	}
	err := sendDesktopFit(d.fit, width, height)
	if errors.Is(err, errDesktopFitRejected) && d.owner != nil {
		return err
	}
	if err != nil {
		_ = d.fit.Close()
		d.fit, d.owner = nil, nil
		return err
	}
	d.owner = s
	return nil
}

func (d *webDesktop) releaseFit() error {
	defer d.fit.Close()
	err := sendDesktopFit(d.fit, 0, 0)
	d.fit, d.owner = nil, nil
	return err
}

func sendDesktopFit(conn net.Conn, width, height uint16) error {
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	packet := [4]byte{byte(width >> 8), byte(width), byte(height >> 8), byte(height)}
	if _, err := conn.Write(packet[:]); err != nil {
		return err
	}
	var result [1]byte
	if _, err := io.ReadFull(conn, result[:]); err != nil {
		return err
	}
	if result[0] != 0 {
		return errDesktopFitRejected
	}
	return nil
}

var errDesktopFitRejected = errors.New("子电脑拒绝分辨率请求")

// 释放连接时唤醒只服务该连接的 HTTP 监听器，不绑定主电脑地址。
type desktopHTTPConn struct {
	net.Conn
	done      chan struct{}
	closeDone func()
}

func (c *desktopHTTPConn) Close() error {
	defer c.closeDone()
	return c.Conn.Close()
}

type desktopHTTPListener struct {
	conn     *desktopHTTPConn
	accepted bool
}

func (l *desktopHTTPListener) Accept() (net.Conn, error) {
	if l.accepted {
		<-l.conn.done
		return nil, net.ErrClosed
	}
	l.accepted = true
	return l.conn, nil
}

func (l *desktopHTTPListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *desktopHTTPListener) Close() error   { return l.conn.Close() }

func (d *webDesktop) serveHTTP(flow context.Context, conn net.Conn) {
	done := make(chan struct{})
	wrapped := &desktopHTTPConn{Conn: conn, done: done, closeDone: sync.OnceFunc(func() { close(done) })}
	listener := &desktopHTTPListener{conn: wrapped}
	defer context.AfterFunc(d.ctx, func() { _ = wrapped.Close() })()
	server := http.Server{
		ReadHeaderTimeout: time.Minute,
		ReadTimeout:       time.Minute,
		WriteTimeout:      75 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return flow },
		Handler:           d,
	}
	// 浏览器的 WebSocket 使用 HTTP/1.1，避免 HTTP/2 的升级差异。
	var protos http.Protocols
	protos.SetHTTP1(true)
	server.Protocols = &protos
	_ = server.Serve(listener)
}
