//go:build darwin && arm64

package main

import (
	"fmt"
	"net"
	"slices"
	"testing"
	"time"
)

func TestDesktopFitRestoresDisplay(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprint("explicit restore ", explicit), func(t *testing.T) {
			var calls []string
			display := fitDisplay{
				size: func() (float64, float64) { calls = append(calls, "size"); return 1440, 900 },
				resize: func(w, h float64) error {
					calls = append(calls, fmt.Sprintf("%.0fx%.0f", w, h))
					return nil
				},
				auto: func(on bool) error {
					calls = append(calls, fmt.Sprint(on))
					return nil
				},
			}
			client, server := net.Pipe()
			t.Cleanup(func() { _ = client.Close() })
			_ = client.SetDeadline(time.Now().Add(2 * time.Second))
			done := make(chan struct{})
			go func() {
				defer close(done)
				serveDesktopFit(t.Context(), server, func() (fitDisplay, error) { return display, nil })
			}()
			set := func(w, h uint16, want byte) {
				t.Helper()
				if _, err := client.Write([]byte{byte(w >> 8), byte(w), byte(h >> 8), byte(h)}); err != nil {
					t.Fatal(err)
				}
				var result [1]byte
				if _, err := client.Read(result[:]); err != nil || result[0] != want {
					t.Fatalf("resize %dx%d response=%v err=%v", w, h, result, err)
				}
			}
			set(1, 1, 1)
			set(780, 1328, 0)
			set(1328, 780, 0)
			if explicit {
				set(0, 0, 0)
			}
			_ = client.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("screen fit service did not release its lease")
			}
			want := []string{"size", "false", "780x1328", "1328x780"}
			if explicit {
				want = append(want, "1440x900", "true")
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("operations=%v, want %v", calls, want)
			}
		})
	}
}
