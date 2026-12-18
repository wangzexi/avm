//go:build darwin && arm64

package main

import (
	"image"
	"testing"
)

func TestGuestScreenWindowGeometry(t *testing.T) {
	for _, tt := range []struct {
		name       string
		screenRect [4]float64
		desktopTop float64
		scale      float64
		crop       [4]float64
		pixels     image.Point
	}{
		{"Retina 窗口", [4]float64{120, 100, 1152, 720}, 1000, 2, [4]float64{120, 180, 1152, 720}, image.Pt(2304, 1440)},
		{"工具栏较高", [4]float64{120, 100, 1152, 696}, 1000, 2, [4]float64{120, 204, 1152, 696}, image.Pt(2304, 1392)},
		{"左上方 1x 显示器", [4]float64{-1280, 1000, 1280, 800}, 1000, 1, [4]float64{-1280, -800, 1280, 800}, image.Pt(1280, 800)},
		{"Retina 全屏", [4]float64{0, 0, 1600, 1000}, 1000, 2, [4]float64{0, 0, 1600, 1000}, image.Pt(3200, 2000)},
		{"半点边界", [4]float64{120.5, 100, 1152.5, 720.5}, 1000, 2, [4]float64{120.5, 179.5, 1152.5, 720.5}, image.Pt(2305, 1441)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			crop, pixels := desktopScreenGeometry(tt.screenRect, tt.desktopTop, tt.scale)
			if crop != tt.crop || pixels != tt.pixels {
				t.Errorf("裁剪 %v，尺寸 %v；期望 %v 和 %v", crop, pixels, tt.crop, tt.pixels)
			}
		})
	}
}

func TestGuestScreenPixelToViewPoint(t *testing.T) {
	for _, tt := range []struct {
		name    string
		size    image.Point
		pixel   image.Point
		bounds  [4]float64
		flipped bool
		want    [2]float64
	}{
		{"Retina", image.Pt(2880, 1800), image.Pt(200, 400), [4]float64{0, 0, 1440, 900}, true, [2]float64{100.25, 200.25}},
		{"AppKit", image.Pt(2880, 1800), image.Pt(200, 400), [4]float64{0, 0, 1440, 900}, false, [2]float64{100.25, 699.75}},
		{"1x 左上角含视图偏移", image.Pt(1000, 600), image.Pt(0, 0), [4]float64{10, 20, 1000, 600}, true, [2]float64{10.5, 20.5}},
		{"2x 右下角含视图偏移", image.Pt(1600, 1200), image.Pt(1599, 1199), [4]float64{10, 20, 800, 600}, false, [2]float64{809.75, 20.25}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := desktopScreenPoint(tt.size, tt.pixel, tt.bounds, tt.flipped); got != tt.want {
				t.Errorf("坐标 %v，期望 %v", got, tt.want)
			}
		})
	}
}
