package guestscreen

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"local.avm/vm/internal/localunix"
)

const (
	socketName = "screen.sock"
	maxRequest = 64 << 10
	MaxPNGSize = 128 << 20
	timeout    = 15 * time.Second
)

var (
	ErrStopped         = errors.New("子电脑没有运行")
	ErrWindowInvisible = errors.New("子电脑窗口不可见，无法截图或定位指针")
	ErrResized         = errors.New("子电脑画面尺寸已变化，请重新截图")
	errShotRequired    = errors.New("请先截图，再使用 PNG 的像素坐标")
	errDisabled        = errors.New("「查看和操作屏幕」未开启，请在「互联互通」中开启")
)

type Display interface {
	Size(context.Context) (image.Point, error)
	Shot(context.Context) ([]byte, error)
	Inject(context.Context, image.Point, []Event) error
}

type server struct {
	display Display
	allowed func() bool
	mu      sync.Mutex
	last    image.Point
}

func (s *server) handle(ctx context.Context, payload []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.allowed() {
		return nil, errDisabled
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var args []string
	if err := json.Unmarshal(payload, &args); err != nil {
		return nil, errors.New("屏幕请求格式无效")
	}
	action, err := Parse(args)
	if err != nil {
		return nil, err
	}
	switch action.Verb {
	case "shot":
		data, err := s.display.Shot(ctx)
		if err != nil {
			return nil, err
		}
		if len(data) > MaxPNGSize {
			return nil, errors.New("子电脑画面的 PNG 超过大小限制")
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("无法读取子电脑画面的 PNG")
		}
		s.last = image.Pt(cfg.Width, cfg.Height)
		return data, nil
	case "list":
		size, err := s.display.Size(ctx)
		if err != nil {
			return nil, err
		}
		return fmt.Appendf(nil, "1  子电脑屏幕（%d × %d 像素）\n", size.X, size.Y), nil
	}
	var expected image.Point
	if len(action.Events) > 0 && action.Events[0].Kind == MouseMove {
		size, err := s.display.Size(ctx)
		if err != nil {
			return nil, err
		}
		if s.last == (image.Point{}) {
			return nil, errShotRequired
		}
		if size != s.last {
			return nil, ErrResized
		}
		for _, event := range action.Events {
			if !event.Point.In(image.Rectangle{Max: size}) {
				return nil, fmt.Errorf("屏幕坐标 (%d, %d) 超出 %d × %d 像素的画面", event.Point.X, event.Point.Y, size.X, size.Y)
			}
		}
		expected = size
	}
	return nil, s.display.Inject(ctx, expected, action.Events)
}

func Listen(root string, display Display, allowed func() bool) (func(), error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil, errors.New("屏幕套接字需要当前用户所有、权限为 0700 的配置目录")
	}
	path := filepath.Join(root, socketName)
	if info, err := os.Lstat(path); err == nil {
		// 桌面持有配置目录的独占锁，遗留的套接字可在重新打开时清理。
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("屏幕套接字路径已被占用")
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
	ctx, cancel := context.WithCancel(context.Background())
	stop := sync.OnceFunc(func() {
		cancel()
		_ = listener.Close()
		cleanup()
	})
	if err := os.Chmod(path, 0o600); err != nil {
		stop()
		return nil, err
	}
	s := &server{display: display, allowed: allowed}
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go s.serve(ctx, conn)
		}
	}()
	return stop, nil
}

func (s *server) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		kind, payload, err := readFrame(conn, maxRequest)
		if err != nil || kind != 'Q' {
			return
		}
		request, cancel := context.WithTimeout(ctx, timeout-2*time.Second)
		reply, err := s.handle(request, payload)
		cancel()
		kind = 'O'
		if err != nil {
			kind, reply = 'E', []byte(err.Error())
		}
		_ = conn.SetWriteDeadline(time.Now().Add(timeout))
		if writeFrame(conn, kind, reply) != nil {
			return
		}
	}
}

// 单字节类型加四字节长度使 PNG 保持原样，也能在同一连接处理多次请求。
func readFrame(r io.Reader, limit uint32) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	if size > limit {
		return 0, nil, errors.New("屏幕消息超过大小限制")
	}
	data := make([]byte, size)
	_, err := io.ReadFull(r, data)
	return header[0], data, err
}

func writeFrame(w io.Writer, kind byte, data []byte) error {
	header := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(data)))
	_, err := io.Copy(w, io.MultiReader(bytes.NewReader(header), bytes.NewReader(data)))
	return err
}

func dial(root string) (net.Conn, error) {
	address, cleanup, err := localunix.Path(filepath.Join(root, socketName), false)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	conn, err := net.DialTimeout("unix", address, timeout)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, ErrStopped
	}
	return conn, err
}

func Request(root string, args []string) ([]byte, error) {
	conn, err := dial(root)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	return exchange(conn, args)
}

func exchange(conn net.Conn, args []string) ([]byte, error) {
	payload, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxRequest {
		return nil, errors.New("屏幕请求超过大小限制")
	}
	if err := writeFrame(conn, 'Q', payload); err != nil {
		return nil, err
	}
	kind, data, err := readFrame(conn, MaxPNGSize)
	if err != nil {
		return nil, err
	}
	switch kind {
	case 'E':
		return nil, errors.New(string(data))
	case 'O':
		return data, nil
	default:
		return nil, errors.New("屏幕服务返回了无效响应")
	}
}
