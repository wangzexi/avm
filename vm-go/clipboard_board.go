//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
)

// pasteboardScript runs on both sides. Contents go through stdin and stdout, so
// nothing is written to disk. A pasteboard name is only passed by tests.
const pasteboardScript = `
function run(argv) {
	ObjC.import("AppKit");
	const [mode, name, expected] = argv;
	const board = name ? $.NSPasteboard.pasteboardWithName(name) : $.NSPasteboard.generalPasteboard;
	const input = () => $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
	const output = data => { $.NSFileHandle.fileHandleWithStandardOutput.writeData(data); };
	const replace = write => {
		if (expected && String(board.changeCount) !== expected) return "changed";
		board.clearContents;
		if (!write()) throw new Error("cannot set the pasteboard");
		return String(board.changeCount);
	};
	if (mode === "count") return String(board.changeCount);
	if (mode === "files") {
		const paths = [];
		const items = board.pasteboardItems;
		for (let i = 0; i < items.count; i++) {
			const text = items.objectAtIndex(i).stringForType("public.file-url");
			if (!text.isNil()) paths.push($.NSURL.URLWithString(text).filePathURL.path.js);
		}
		return JSON.stringify(paths);
	}
	if (mode === "text") {
		const text = board.stringForType("public.utf8-plain-text");
		if (!text.isNil()) output(text.dataUsingEncoding($.NSUTF8StringEncoding));
		return;
	}
	if (mode === "image") {
		let data = board.dataForType("public.png");
		if (data.isNil()) {
			const tiff = board.dataForType("public.tiff");
			if (tiff.isNil()) return;
			data = $.NSBitmapImageRep.imageRepWithData(tiff).representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({}));
		}
		output(data);
		return;
	}
	const data = input();
	if (mode === "write-text") return replace(() => board.setDataForType(data, "public.utf8-plain-text"));
	if (mode === "write-image") return replace(() => board.setDataForType(data, "public.png"));
	const text = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
	const files = $(JSON.parse(text).map(path => $.NSURL.fileURLWithPath(path)));
	return replace(() => board.writeObjects(files));
}`

const (
	maxClipboardText  = 4 << 20
	maxClipboardImage = 40 << 20
)

// machine is where one side's commands run.
type machine interface {
	pipe(timeout time.Duration, stdin io.Reader, stdout io.Writer, argv ...string) error
}

type hostMachine struct{}

func (hostMachine) pipe(timeout time.Duration, stdin io.Reader, stdout io.Writer, argv ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return nil
}

type guestMachine struct{ root string }

func (g guestMachine) pipe(timeout time.Duration, stdin io.Reader, stdout io.Writer, argv ...string) error {
	return guest.Pipe(g.root, timeout, stdin, stdout, argv...)
}

// limited fails once more than left bytes have been written to it.
type limited struct {
	w    io.Writer
	left int64
}

var errTooLarge = errors.New("内容太大，没有同步")

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, errTooLarge
	}
	l.left -= int64(len(p))
	return l.w.Write(p)
}

// clipValue is what a pasteboard holds, as far as it is synced.
type clipValue struct {
	// kind is 't' for text, 'i' for a PNG image, 'f' for files, 0 for nothing.
	kind  byte
	data  []byte
	files []string
}

// key tells values apart. It is empty when there is nothing to copy.
func (v clipValue) key() []byte {
	if v.kind == 0 {
		return nil
	}
	return append([]byte{v.kind}, v.data...)
}

// board is one side's pasteboard. It remembers what it last held, so contents
// are only transferred when the pasteboard changes.
type board struct {
	machine
	// name picks a private pasteboard in tests.
	name  string
	count string
	value clipValue
}

func (b *board) script(mode string, stdin io.Reader, limit int64) ([]byte, error) {
	var out bytes.Buffer
	err := b.pipe(20*time.Second, stdin, &limited{&out, limit},
		"/usr/bin/osascript", "-l", "JavaScript", "-e", pasteboardScript, mode, b.name, b.count)
	return out.Bytes(), err
}

func (b *board) read() (clipValue, error) {
	out, err := b.script("count", nil, 64)
	if err != nil {
		return clipValue{}, err
	}
	count := strings.TrimSpace(string(out))
	if count == b.count {
		return b.value, nil
	}
	value, err := b.look(count)
	if err != nil {
		return clipValue{}, err
	}
	b.count, b.value = count, value
	return value, nil
}

// look reads the contents. Files come first: a copied file also offers its name
// as text and its icon as an image.
func (b *board) look(count string) (clipValue, error) {
	out, err := b.script("files", nil, maxClipboardText)
	if err != nil {
		return clipValue{}, err
	}
	var files []string
	if err := json.Unmarshal(out, &files); err != nil {
		return clipValue{}, err
	}
	if len(files) > 0 {
		// The count makes copying a file again, after editing it, a new value.
		return clipValue{kind: 'f', data: []byte(count + "\n" + strings.Join(files, "\n")), files: files}, nil
	}
	for _, x := range []struct {
		kind  byte
		mode  string
		limit int64
	}{{'t', "text", maxClipboardText}, {'i', "image", maxClipboardImage}} {
		data, err := b.script(x.mode, nil, x.limit)
		if errors.Is(err, errTooLarge) {
			return clipValue{}, nil
		}
		if err != nil {
			return clipValue{}, err
		}
		if len(data) > 0 {
			return clipValue{kind: x.kind, data: data}, nil
		}
	}
	return clipValue{}, nil
}

// write puts content on the pasteboard and remembers value, which is what the
// other side holds, so that it is not copied back.
func (b *board) write(mode string, content []byte, value clipValue) (bool, error) {
	out, err := b.script(mode, bytes.NewReader(content), 64)
	if err != nil {
		return false, err
	}
	count := strings.TrimSpace(string(out))
	if count == "changed" {
		return false, nil
	}
	b.count, b.value = count, value
	return true, nil
}
