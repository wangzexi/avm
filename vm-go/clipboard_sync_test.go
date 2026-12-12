//go:build darwin && arm64

package main

import (
	"bytes"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestClipboardDecision(t *testing.T) {
	for _, x := range []struct {
		ph, pg, h, g string
		want         clipboardDecision
	}{
		{"a", "a", "b", "a", clipboardToGuest},
		{"a", "a", "a", "b", clipboardToHost},
		{"a", "a", "b", "c", clipboardWait},
		{"a", "a", "a", "a", clipboardWait},
	} {
		if got := decideClipboard([]byte(x.ph), []byte(x.pg), []byte(x.h), []byte(x.g)); got != x.want {
			t.Errorf("%+v: got %v", x, got)
		}
	}
}

// noisePNG barely compresses, so it is a realistic size for a screenshot.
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

// testSides uses private pasteboards, so the user's clipboard is left alone.
// The other side is a real guest when AVM_TEST_GUEST_ROOT names its running
// profile, and otherwise this machine again.
func testSides(t *testing.T) *files {
	var other machine = hostMachine{}
	if root := os.Getenv("AVM_TEST_GUEST_ROOT"); root != "" {
		other = guestMachine{root}
	}
	moves := &files{
		host:      &board{machine: hostMachine{}, name: "local.avm.test.left"},
		guest:     &board{machine: other, name: "local.avm.test.right"},
		hostCache: t.TempDir(),
		shared:    func(string) ([]sharedPair, error) { return nil, nil },
	}
	if _, err := moves.host.read(); err != nil {
		t.Skip("no pasteboard in this session:", err)
	}
	return moves
}

// copied puts content on a side as another program would.
func copied(t *testing.T, b *board, mode string, content []byte) {
	b.count = ""
	if _, err := b.write(mode, content, clipValue{}); err != nil {
		t.Fatal(err)
	}
	b.count = ""
}

// fresh reads what is really on the pasteboard.
func fresh(t *testing.T, b *board) clipValue {
	b.count = ""
	value, err := b.read()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestTextAndImagesSyncBothWays(t *testing.T) {
	// Apps launched from Finder have no locale.
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "C")
	moves := testSides(t)
	copied(t, moves.host, "write-text", []byte("start"))
	copied(t, moves.guest, "write-text", []byte("start"))
	var s clipboardSync
	for i, x := range []struct {
		from, to *board
		mode     string
		content  []byte
	}{
		{moves.host, moves.guest, "write-text", []byte("中文语音测试 🎙\n第二行 '$x'\n")},
		{moves.guest, moves.host, "write-text", bytes.Repeat([]byte("长"), 100_000)},
		{moves.host, moves.guest, "write-image", noisePNG(t, 1200, 1200)},
		{moves.guest, moves.host, "write-image", noisePNG(t, 200, 100)},
	} {
		if err := s.step(moves); err != nil {
			t.Fatal(err)
		}
		copied(t, x.from, x.mode, x.content)
		if err := s.step(moves); err != nil {
			t.Fatal(err)
		}
		if got := fresh(t, x.to); !bytes.Equal(got.data, x.content) {
			t.Fatalf("case %d: got %d bytes, want %d", i, len(got.data), len(x.content))
		}
		x.from.count = ""
	}
}

func TestFilesSyncBothWays(t *testing.T) {
	moves := testSides(t)
	source := t.TempDir()
	// With a guest the files must be on the side they are copied from.
	for i, from := range []*board{moves.host, moves.guest} {
		to := []*board{moves.guest, moves.host}[i]
		dir, err := output(from, "/usr/bin/mktemp", "-d", "/private/tmp/avm-clip-test.XXXXXX")
		if err != nil {
			t.Fatal(err)
		}
		defer output(from, "/bin/rm", "-rf", dir)
		if _, err := output(from, "/bin/sh", "-c", `cd "$1" && printf 内容 > '报告 -x.txt' && mkdir -p 文件夹/子 && printf two > 文件夹/子/b && ln -s 子/b 文件夹/link`, "avm", dir); err != nil {
			t.Fatal(err)
		}
		list := `["` + dir + `/报告 -x.txt","` + dir + `/文件夹"]`
		var s clipboardSync
		copied(t, from, "write-text", []byte("start "+source))
		if err := s.step(moves); err != nil {
			t.Fatal(err)
		}
		copied(t, from, "write-files", []byte(list))
		if err := s.step(moves); err != nil {
			t.Fatal(err)
		}
		got := fresh(t, to)
		if got.kind != 'f' || len(got.files) != 2 || filepath.Base(got.files[0]) != "报告 -x.txt" {
			t.Fatalf("got %c %q", got.kind, got.files)
		}
		text, err := output(to, "/bin/cat", got.files[0], got.files[1]+"/子/b", got.files[1]+"/link")
		if err != nil || text != "内容twotwo" {
			t.Fatalf("contents %q, %v", text, err)
		}
		// The copy that was just made must not travel back.
		to.count = ""
		to.value = got
	}
}

func TestSharedPaths(t *testing.T) {
	pairs := []sharedPair{{"/Users/a/Desktop", "/Users/b/Desktop"}, {"/Volumes/x", "/Users/Shared/x"}}
	for _, x := range []struct {
		path      string
		fromGuest bool
		want      string
	}{
		{"/Users/a/Desktop/f", false, "/Users/b/Desktop/f"},
		{"/Users/a/Desktopf", false, ""},
		{"/Users/Shared/x", true, "/Volumes/x"},
		{"/Users/b/Desktop/../.ssh/key", true, ""},
	} {
		if got, _ := translate(x.path, pairs, x.fromGuest); got != x.want {
			t.Errorf("%+v: got %q", x, got)
		}
	}
	shared, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(shared, "out")); err != nil {
		t.Fatal(err)
	}
	pairs = []sharedPair{{shared, "/g"}}
	if !inside(shared, pairs) || inside(filepath.Join(shared, "out"), pairs) {
		t.Fatal("a link out of a shared folder was accepted")
	}
}

func TestClipboardWriteSkipsChangedDestination(t *testing.T) {
	moves := testSides(t)
	copied(t, moves.host, "write-text", []byte("observed"))
	fresh(t, moves.host)
	other := &board{machine: moves.host.machine, name: moves.host.name}
	copied(t, other, "write-text", []byte("new copy"))
	written, err := moves.host.write("write-text", []byte("stale transfer"), clipValue{})
	if err != nil || written {
		t.Fatalf("write = %v, %v", written, err)
	}
	if got := fresh(t, moves.host); string(got.data) != "new copy" {
		t.Fatalf("destination holds %q", got.data)
	}
}
