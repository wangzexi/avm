//go:build darwin && arm64

package main

import (
	"image"
	"testing"
)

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
		{"横向留边", image.Pt(1600, 1200), image.Pt(0, 0), [4]float64{10, 20, 1000, 600}, true, [2]float64{110.25, 20.25}},
		{"纵向留边", image.Pt(1600, 1200), image.Pt(1599, 1199), [4]float64{0, 0, 800, 800}, false, [2]float64{799.75, 100.25}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := desktopScreenPoint(tt.size, tt.pixel, tt.bounds, tt.flipped); got != tt.want {
				t.Errorf("坐标 %v，期望 %v", got, tt.want)
			}
		})
	}
}
