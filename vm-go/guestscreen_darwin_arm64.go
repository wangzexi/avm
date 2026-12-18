//go:build darwin && arm64

package main

/*
#cgo LDFLAGS: -framework CoreImage -framework ImageIO -framework IOSurface
#include <stddef.h>
#include "desktop.h"
*/
import "C"

import (
	"context"
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"unsafe"

	"local.avm/vm/internal/guestscreen"
)

type desktopScreen struct{}

type screenResult struct {
	size image.Point
	png  []byte
	err  error
}

type screenCall struct {
	ctx   context.Context
	reply chan screenResult
}

var screenRequests sync.Map
var screenRequestID atomic.Uint64

var screenErrors = map[C.int]error{
	C.avmScreenStopped:      guestscreen.ErrStopped,
	C.avmScreenUnavailable:  errors.New("当前系统不支持读取或操作子电脑画面"),
	C.avmScreenNoDisplay:    errors.New("子电脑屏幕还没有可用的画面尺寸"),
	C.avmScreenNoFrame:      errors.New("当前系统无法读取子电脑画面：截图返回错误或空画面"),
	C.avmScreenUnknownImage: errors.New("当前系统返回了 AVM 不支持的子电脑画面类型"),
	C.avmScreenEncodeFailed: errors.New("无法将子电脑画面编码为 PNG"),
	C.avmScreenResized:      guestscreen.ErrResized,
}

func screenCallOnDesktop(ctx context.Context, run func(C.uint64_t)) (screenResult, error) {
	id := C.uint64_t(screenRequestID.Add(1))
	call := screenCall{ctx: ctx, reply: make(chan screenResult, 1)}
	screenRequests.Store(id, call)
	defer screenRequests.Delete(id)
	run(id)
	select {
	case result := <-call.reply:
		return result, result.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return screenResult{}, errors.New("等待子电脑屏幕响应超时")
		}
		return screenResult{}, guestscreen.ErrStopped
	}
}

func (desktopScreen) Size(ctx context.Context) (image.Point, error) {
	result, err := screenCallOnDesktop(ctx, func(id C.uint64_t) { C.avmScreenSize(id) })
	return result.size, err
}

func (desktopScreen) Shot(ctx context.Context) ([]byte, error) {
	result, err := screenCallOnDesktop(ctx, func(id C.uint64_t) { C.avmScreenTakeShot(id) })
	return result.png, err
}

func (desktopScreen) Inject(ctx context.Context, size image.Point, events []guestscreen.Event) error {
	batch := make([]C.AVMScreenEvent, len(events))
	for i, event := range events {
		batch[i] = C.AVMScreenEvent{kind: C.uint8_t(event.Kind), code: C.uint16_t(event.Code), flags: C.uint64_t(event.Flags),
			x: C.int32_t(event.Point.X), y: C.int32_t(event.Point.Y), count: C.int32_t(event.Count)}
	}
	_, err := screenCallOnDesktop(ctx, func(id C.uint64_t) {
		var first *C.AVMScreenEvent
		if len(batch) > 0 {
			first = &batch[0]
		}
		C.avmScreenInject(id, C.int(size.X), C.int(size.Y), first, C.uint(len(batch)))
	})
	return err
}

//export avmScreenRequestActive
func avmScreenRequestActive(id C.uint64_t) C.int {
	if value, ok := screenRequests.Load(id); ok && value.(screenCall).ctx.Err() == nil {
		return 1
	}
	return 0
}

//export avmScreenReply
func avmScreenReply(id C.uint64_t, status, width, height C.int, data unsafe.Pointer, length C.size_t) {
	value, ok := screenRequests.LoadAndDelete(id)
	if !ok {
		return
	}
	result := screenResult{size: image.Pt(int(width), int(height)), err: screenErrors[status]}
	switch {
	case status != C.avmScreenOK && result.err == nil:
		result.err = errors.New("子电脑屏幕操作失败")
	case length > guestscreen.MaxPNGSize:
		result.err = errors.New("子电脑画面的 PNG 超过大小限制")
	case length > 0:
		result.png = C.GoBytes(data, C.int(length))
	}
	value.(screenCall).reply <- result
}

func desktopScreenPoint(size, pixel image.Point, bounds [4]float64, flipped bool) [2]float64 {
	rect := [4]C.double{C.double(bounds[0]), C.double(bounds[1]), C.double(bounds[2]), C.double(bounds[3])}
	var point [2]C.double
	var flip C.int
	if flipped {
		flip = 1
	}
	C.avmScreenPoint(C.int(size.X), C.int(size.Y), C.int(pixel.X), C.int(pixel.Y), &rect[0], flip, &point[0])
	return [2]float64{float64(point[0]), float64(point[1])}
}
