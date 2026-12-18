package guestscreen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type fakeDisplay struct {
	size       image.Point
	calls      []string
	lastEvents []Event
	shotError  error
	sizeError  error
	injectSize image.Point
}

func (d *fakeDisplay) Size(context.Context) (image.Point, error) {
	d.calls = append(d.calls, "size")
	return d.size, d.sizeError
}

func (d *fakeDisplay) Shot(context.Context) ([]byte, error) {
	d.calls = append(d.calls, "shot")
	if d.shotError != nil {
		return nil, d.shotError
	}
	var out bytes.Buffer
	err := png.Encode(&out, image.NewRGBA(image.Rectangle{Max: d.size}))
	return out.Bytes(), err
}

func (d *fakeDisplay) Inject(_ context.Context, size image.Point, events []Event) error {
	d.calls = append(d.calls, "inject")
	if d.injectSize != (image.Point{}) {
		d.size = d.injectSize
	}
	if size != (image.Point{}) && size != d.size {
		return ErrResized
	}
	d.lastEvents = events
	return nil
}

func TestScreenSocketFramesAndPermissions(t *testing.T) {
	root := filepath.Join(t.TempDir(), strings.Repeat("长", 50))
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if len(filepath.Join(root, socketName)) < 104 {
		t.Fatal("测试路径未达到长路径限制")
	}
	display := &fakeDisplay{size: image.Pt(24, 16)}
	stop, err := Listen(root, display, func() bool { return true })
	var op *net.OpError
	if errors.As(err, &op) && errors.Is(err, syscall.EPERM) {
		t.Skipf("待主电脑运行：%v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	path := filepath.Join(root, socketName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("套接字权限：%s", info.Mode())
	}
	if data, err := Request(root, []string{"list"}); err != nil || !strings.Contains(string(data), "24 × 16") {
		t.Fatalf("长路径请求：%q %v", data, err)
	}
	stop()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("退出后套接字仍存在：%v", err)
	}
	if _, err := Request(root, []string{"list"}); !errors.Is(err, ErrStopped) {
		t.Fatalf("退出后请求：%v", err)
	}
}

func TestScreenSwitchRevokedOnOpenConnection(t *testing.T) {
	display := &fakeDisplay{size: image.Pt(24, 16)}
	var allowed atomic.Bool
	s := &server{display: display, allowed: allowed.Load}
	client, peer := net.Pipe()
	defer client.Close()
	go s.serve(t.Context(), peer)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	assertDisabled := func() {
		t.Helper()
		for _, args := range [][]string{
			{"list"}, {"shot"}, {"click", "1", "2"}, {"double", "1", "2"},
			{"right", "1", "2"}, {"move", "1", "2"}, {"drag", "1", "2", "3", "4"},
			{"scroll", "1"}, {"type", "hello"}, {"key", "cmd+c"},
		} {
			if _, err := exchange(client, args); err == nil || err.Error() != errDisabled.Error() {
				t.Errorf("%q：%v", args, err)
			}
		}
	}
	assertDisabled()
	allowed.Store(true)
	data, err := exchange(client, []string{"shot"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(data))
	if err != nil || got.Bounds().Size() != display.size {
		t.Fatalf("PNG：%v %v", got, err)
	}
	allowed.Store(false)
	assertDisabled()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(display.calls, []string{"shot"}) {
		t.Fatalf("关闭时触达了后端：%v", display.calls)
	}
}

func TestScreenSocketRejectsPublicProfile(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if stop, err := Listen(root, nil, nil); err == nil {
		stop()
		t.Fatal("接受了公开配置目录")
	}
}

func TestScreenFrameRejectsOversizeAndTruncation(t *testing.T) {
	var packet bytes.Buffer
	payload := []byte{0, 10, 255, 1, 0}
	if err := writeFrame(&packet, 'O', payload); err != nil {
		t.Fatal(err)
	}
	frame := packet.Bytes()
	kind, got, err := readFrame(bytes.NewReader(frame), uint32(len(payload)))
	if kind != 'O' || !bytes.Equal(got, payload) || err != nil {
		t.Fatalf("二进制帧：%c %v %v", kind, got, err)
	}
	if _, _, err := readFrame(bytes.NewReader(frame[:5]), 1); err == nil || !strings.Contains(err.Error(), "大小限制") {
		t.Errorf("超长帧：%v", err)
	}
	if _, _, err := readFrame(bytes.NewReader(frame[:len(frame)-1]), 100); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("截断帧：%v", err)
	}
}

func TestScreenDisplayCallsAndResize(t *testing.T) {
	d := &fakeDisplay{size: image.Pt(24, 16)}
	s := &server{display: d, allowed: func() bool { return true }}
	handle := func(args ...string) ([]byte, error) {
		payload, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return s.handle(t.Context(), payload)
	}
	if _, err := handle("click", "23", "15"); !errors.Is(err, errShotRequired) {
		t.Fatalf("没有截图时的坐标请求：%v", err)
	}
	for _, args := range [][]string{{"shot"}, {"double", "1", "2"}} {
		if _, err := handle(args...); err != nil {
			t.Fatal(err)
		}
	}
	d.size = image.Pt(30, 16)
	d.shotError = ErrWindowInvisible
	if _, err := handle("shot"); !errors.Is(err, d.shotError) {
		t.Fatalf("截图错误：%v", err)
	}
	if data, err := handle("list"); err != nil || !strings.Contains(string(data), "30 × 16") {
		t.Fatalf("列表：%q %v", data, err)
	}
	if _, err := handle("drag", "0", "0", "10", "10"); !errors.Is(err, ErrResized) {
		t.Fatalf("旧坐标：%v", err)
	}
	d.shotError = nil
	if _, err := handle("shot"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle("move", "30", "0"); err == nil || !strings.Contains(err.Error(), "超出") {
		t.Fatalf("边界外坐标：%v", err)
	}
	if _, err := handle("click", "29", "15"); err != nil {
		t.Fatal(err)
	}
	want := []string{"size", "shot", "size", "inject", "shot", "size", "size", "shot", "size", "size", "inject"}
	if !slices.Equal(d.calls, want) {
		t.Errorf("后端调用顺序：%v，期望 %v", d.calls, want)
	}
	if got := d.lastEvents; len(got) != 3 || got[0].Kind != MouseMove || got[1].Kind != LeftDown || got[2].Kind != LeftUp {
		t.Errorf("注入事件顺序：%v", got)
	}
}

func TestScreenWindowUnavailable(t *testing.T) {
	for _, windowErr := range []error{ErrStopped, ErrWindowInvisible} {
		t.Run(windowErr.Error(), func(t *testing.T) {
			d := &fakeDisplay{sizeError: windowErr, shotError: windowErr}
			s := &server{display: d, allowed: func() bool { return true }}
			for _, payload := range []string{`["shot"]`, `["list"]`, `["click","0","0"]`} {
				if data, err := s.handle(t.Context(), []byte(payload)); !errors.Is(err, windowErr) || len(data) != 0 {
					t.Errorf("%s：%q %v", payload, data, err)
				}
			}
			if !slices.Equal(d.calls, []string{"shot", "size", "size"}) || s.last != (image.Point{}) {
				t.Fatalf("窗口不可用时的后端调用和截图尺寸：%v %v", d.calls, s.last)
			}
		})
	}
}

func TestScreenResizedBetweenSizeAndInjection(t *testing.T) {
	d := &fakeDisplay{size: image.Pt(24, 16), injectSize: image.Pt(48, 32)}
	s := &server{display: d, allowed: func() bool { return true }}
	if _, err := s.handle(t.Context(), []byte(`["shot"]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.handle(t.Context(), []byte(`["click","1","2"]`)); !errors.Is(err, ErrResized) {
		t.Fatalf("注入时尺寸已变化：%v", err)
	}
	if !slices.Equal(d.calls, []string{"shot", "size", "inject"}) || len(d.lastEvents) != 0 {
		t.Fatalf("注入前的后端调用和事件：%v %v", d.calls, d.lastEvents)
	}
}
