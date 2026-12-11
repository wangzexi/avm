//go:build darwin && arm64

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"testing"
	"time"
)

func testPNG(t *testing.T, shade uint8) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 600, 400))
	for x := range 600 {
		for y := range 400 {
			picture.Set(x, y, color.RGBA{uint8(x), uint8(y), shade, 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// textlessBoard is a clipboard on a private pasteboard that only holds images.
func textlessBoard(pasteboard imagePasteboard) *clipboard {
	return &clipboard{
		readText:  func() ([]byte, error) { return nil, nil },
		writeText: func([]byte) error { return nil },
		images:    imageBoard{pasteboard: pasteboard},
	}
}

func checkImageSync(t *testing.T, left, right *clipboard, first, second []byte) {
	if err := left.images.write(testPNG(t, 0)); err != nil {
		t.Skip("no pasteboard in this session:", err)
	}
	var s clipboardSync
	s.step(left, right)
	for _, x := range []struct {
		from, to *clipboard
		picture  []byte
	}{{left, right, first}, {right, left, second}} {
		if err := x.from.images.write(x.picture); err != nil {
			t.Fatal(err)
		}
		x.from.images.count = "" // as if another app had copied it
		start := time.Now()
		s.step(left, right)
		t.Logf("synced %d KB in %v", len(x.picture)/1024, time.Since(start).Round(time.Millisecond))
		x.to.images.count = "" // read the real pasteboard, not the cache
		got, err := x.to.images.read()
		if err != nil || !bytes.Equal(got, x.picture) {
			t.Fatalf("image did not arrive: %d bytes, want %d, %v", len(got), len(x.picture), err)
		}
	}
}

func TestImagesSyncBothWays(t *testing.T) {
	checkImageSync(t,
		textlessBoard(hostImages{"local.avm.test.left"}),
		textlessBoard(hostImages{"local.avm.test.right"}),
		testPNG(t, 10), testPNG(t, 200))
}

// noisePNG barely compresses, so it needs several pieces in each direction.
func noisePNG(t *testing.T, width, height int) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range picture.Pix {
		picture.Pix[i] = uint8(rand.Uint32())
		if i%4 == 3 {
			picture.Pix[i] = 255
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Runs against a real guest when AVM_TEST_GUEST_ROOT names its running
// profile. Both sides use private pasteboards.
func TestImagesSyncWithGuest(t *testing.T) {
	root := os.Getenv("AVM_TEST_GUEST_ROOT")
	if root == "" {
		t.Skip("set AVM_TEST_GUEST_ROOT")
	}
	for _, size := range [][2]int{{200, 100}, {1200, 1200}} {
		checkImageSync(t,
			textlessBoard(hostImages{"local.avm.test.left"}),
			textlessBoard(guestImages{root, "local.avm.test.right"}),
			noisePNG(t, size[0], size[1]), noisePNG(t, size[0], size[1]))
	}
}

// The fallback is not reached while the guest can fetch from the host.
func TestImagePushToGuest(t *testing.T) {
	root := os.Getenv("AVM_TEST_GUEST_ROOT")
	if root == "" {
		t.Skip("set AVM_TEST_GUEST_ROOT")
	}
	g := guestImages{root, "local.avm.test.right"}
	picture, path := noisePNG(t, 200, 200), guestTempFile()
	defer g.run("/bin/rm", "-f", path)
	if err := g.push(picture, path); err != nil {
		t.Fatal(err)
	}
	got, err := g.run("/bin/cat", path)
	if err != nil || !bytes.Equal(got, picture) {
		t.Fatalf("got %d bytes, want %d, %v", len(got), len(picture), err)
	}
}
