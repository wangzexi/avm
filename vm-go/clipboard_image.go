//go:build darwin && arm64

package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
)

// imageScript runs on both sides: `count` reports the pasteboard's change
// count, `save` writes its image to a file as PNG, `load` replaces it with a
// PNG file. A pasteboard name is only passed by tests.
const imageScript = `
function run(argv) {
	ObjC.import("AppKit");
	const [mode, path, name] = argv;
	const board = name ? $.NSPasteboard.pasteboardWithName(name) : $.NSPasteboard.generalPasteboard;
	if (mode === "count") return String(board.changeCount);
	if (mode === "save") {
		let data = board.dataForType("public.png");
		if (data.isNil()) {
			const tiff = board.dataForType("public.tiff");
			if (tiff.isNil()) return "none";
			data = $.NSBitmapImageRep.imageRepWithData(tiff).representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({}));
		}
		if (!data.writeToFileAtomically(path, true)) throw new Error("cannot write the image");
		return "saved";
	}
	const data = $.NSData.dataWithContentsOfFile(path);
	if (data.isNil()) throw new Error("cannot read the image");
	board.clearContents;
	if (!board.setDataForType(data, "public.png")) throw new Error("cannot set the image");
	return String(board.changeCount);
}`

const maxClipboardImage = 40 << 20

// imagePasteboard is one side's image clipboard.
type imagePasteboard interface {
	count() (string, error)
	// read returns the image as PNG, or nil if there is none.
	read() ([]byte, error)
	// write returns the change count that results.
	write(png []byte) (string, error)
}

// imageBoard remembers what it last saw, so an image is only transferred when
// the pasteboard changes.
type imageBoard struct {
	pasteboard imagePasteboard
	count      string
	png        []byte
}

func (b *imageBoard) read() ([]byte, error) {
	count, err := b.pasteboard.count()
	if err != nil || count == b.count {
		return b.png, err
	}
	png, err := b.pasteboard.read()
	if err != nil {
		return nil, err
	}
	b.count, b.png = count, png
	return png, nil
}

func (b *imageBoard) write(png []byte) error {
	count, err := b.pasteboard.write(png)
	if err != nil {
		return err
	}
	b.count, b.png = count, png
	return nil
}

type hostImages struct{ name string }

func (h hostImages) script(mode, path string) (string, error) {
	out, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", imageScript, mode, path, h.name).Output()
	return strings.TrimSpace(string(out)), err
}

func (h hostImages) count() (string, error) { return h.script("count", "") }

func (h hostImages) read() ([]byte, error) {
	dir, err := os.MkdirTemp("", "avm-clipboard-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := dir + "/image.png"
	result, err := h.script("save", path)
	if err != nil || result != "saved" {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > maxClipboardImage {
		return nil, err
	}
	return os.ReadFile(path)
}

func (h hostImages) write(png []byte) (string, error) {
	file, err := os.CreateTemp("", "avm-clipboard-*.png")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(png)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return h.script("load", file.Name())
}

// guestImages moves images over the command channel in pieces. The host disk
// share is not used: macOS in the guest may refuse the agent access to it.
type guestImages struct{ root, name string }

// A request holds at most 64 KiB and a reply 8 MiB.
const (
	guestWritePiece = 45000
	guestReadPiece  = 4 << 20
)

func (g guestImages) run(argv ...string) ([]byte, error) {
	reply, err := guest.Exec(g.root, 20*time.Second, argv...)
	if err != nil {
		return nil, err
	}
	if reply.Status != 0 {
		return nil, errors.New(strings.TrimSpace(string(reply.Output)))
	}
	return reply.Output, nil
}

func (g guestImages) script(mode, path string) (string, error) {
	out, err := g.run("/usr/bin/osascript", "-l", "JavaScript", "-e", imageScript, mode, path, g.name)
	return strings.TrimSpace(string(out)), err
}

func (g guestImages) count() (string, error) { return g.script("count", "") }

func guestTempFile() string { return "/private/tmp/avm-clipboard-" + rand.Text() + ".png" }

func (g guestImages) read() ([]byte, error) {
	path := guestTempFile()
	defer g.run("/bin/rm", "-f", path)
	result, err := g.script("save", path)
	if err != nil || result != "saved" {
		return nil, err
	}
	out, err := g.run("/usr/bin/stat", "-f", "%z", path)
	if err != nil {
		return nil, err
	}
	size, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || size > maxClipboardImage {
		return nil, err
	}
	png := make([]byte, 0, size)
	for piece := 0; len(png) < size; piece++ {
		// dd reports on stderr, which would end up in the data.
		data, err := g.run("/bin/sh", "-c", `exec /bin/dd if="$1" bs="$2" skip="$3" count=1 2>/dev/null`,
			"avm", path, strconv.Itoa(guestReadPiece), strconv.Itoa(piece))
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, errors.New("clipboard image ended early")
		}
		png = append(png, data...)
	}
	return png, nil
}

func (g guestImages) write(png []byte) (string, error) {
	path := guestTempFile()
	defer g.run("/bin/rm", "-f", path)
	if g.fetch(png, path) != nil {
		if err := g.push(png, path); err != nil {
			return "", err
		}
	}
	return g.script("load", path)
}

// fetch has the guest download the image from a one-off server on the host's
// loopback, which it reaches by the name "host". The unguessable path keeps
// other local programs from reading the image.
func (g guestImages) fetch(png []byte, path string) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	secret := "/" + rand.Text()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != secret {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(png)
	})}
	go server.Serve(listener)
	defer server.Close()
	url := fmt.Sprintf("http://host:%d%s", listener.Addr().(*net.TCPAddr).Port, secret)
	_, err = g.run("/bin/sh", "-c", `umask 077; exec /usr/bin/curl -sf --noproxy '*' --connect-timeout 2 --max-time 15 -o "$1" "$2"`,
		"avm", path, url)
	return err
}

// push sends the image over the command channel. It is slow but needs no
// network in the guest.
func (g guestImages) push(png []byte, path string) error {
	// A failed fetch may have left part of the file.
	if _, err := g.run("/bin/rm", "-f", path); err != nil {
		return err
	}
	for piece := range slices.Chunk(png, guestWritePiece) {
		if _, err := g.run("/bin/sh", "-c", `umask 077; printf %s "$1" | /usr/bin/base64 -D >> "$2"`,
			"avm", base64.StdEncoding.EncodeToString(piece), path); err != nil {
			return err
		}
	}
	return nil
}
