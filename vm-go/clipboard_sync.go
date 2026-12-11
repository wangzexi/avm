//go:build darwin && arm64

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
)

type clipboardDecision int

const (
	clipboardWait clipboardDecision = iota
	clipboardToGuest
	clipboardToHost
)

// Concurrent edits are left alone until one side changes again.
func decideClipboard(previousHost, previousGuest, host, guest []byte) clipboardDecision {
	h := !bytes.Equal(previousHost, host)
	g := !bytes.Equal(previousGuest, guest)
	if h && !g {
		return clipboardToGuest
	}
	if g && !h {
		return clipboardToHost
	}
	return clipboardWait
}

// pbcopy and pbpaste take their text encoding from the locale. Apps launched
// from Finder have none, which turns Chinese into "??????" or mojibake.
const clipboardLocale = "LC_ALL=en_US.UTF-8"

func pasteboard(tool string, args ...string) *exec.Cmd {
	cmd := exec.Command(tool, args...)
	cmd.Env = append(os.Environ(), clipboardLocale)
	return cmd
}

// clipboard is one side of the sync. Its value is the text, or for an image a
// digest marked with a leading NUL, which synced text never contains.
type clipboard struct {
	readText  func() ([]byte, error)
	writeText func([]byte) error
	images    imageBoard
}

func (c *clipboard) read() ([]byte, error) {
	text, err := c.readText()
	if err != nil || len(text) > 60000 {
		return nil, errors.Join(err, errors.New("clipboard text unavailable"))
	}
	if bytes.IndexByte(text, 0) >= 0 {
		return nil, nil
	}
	if len(text) > 0 {
		return text, nil
	}
	// A failing image transfer must not stop text from syncing.
	png, err := c.images.read()
	if err != nil || png == nil {
		return nil, nil
	}
	return fmt.Appendf(nil, "\x00%x", sha256.Sum256(png)), nil
}

// copyFrom puts the value that was just read from the other side on this one.
func (c *clipboard) copyFrom(other *clipboard, value []byte) error {
	if value[0] == 0 {
		return c.images.write(other.images.png)
	}
	return c.writeText(value)
}

func syncClipboard(root string, done <-chan struct{}) {
	host := &clipboard{
		readText: func() ([]byte, error) { return pasteboard("/usr/bin/pbpaste", "-Prefer", "txt").Output() },
		writeText: func(text []byte) error {
			cmd := pasteboard("/usr/bin/pbcopy")
			cmd.Stdin = bytes.NewReader(text)
			return cmd.Run()
		},
		images: imageBoard{pasteboard: hostImages{}},
	}
	vm := &clipboard{
		readText: func() ([]byte, error) { return guestClipboard(root, false, nil) },
		writeText: func(text []byte) error {
			_, err := guestClipboard(root, true, text)
			return err
		},
		images: imageBoard{pasteboard: guestImages{root: root}},
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var s clipboardSync
	for {
		select {
		case <-done:
			return
		case <-tick.C:
		}
		if !loadPreferences(root).Clipboard {
			// Turning it back on must not copy what changed meanwhile.
			s = clipboardSync{}
			continue
		}
		s.step(host, vm)
	}
}

type clipboardSync struct {
	previousHost, previousGuest []byte
	ready                       bool
}

// step copies whichever side changed since the last call to the other one.
func (s *clipboardSync) step(host, vm *clipboard) {
	h, err := host.read()
	if err != nil {
		s.ready = false
		return
	}
	g, err := vm.read()
	if err != nil {
		s.ready = false
		return
	}
	if s.ready {
		switch decideClipboard(s.previousHost, s.previousGuest, h, g) {
		case clipboardToGuest:
			if len(h) > 0 {
				if vm.copyFrom(host, h) != nil {
					return
				}
				g = h
			}
		case clipboardToHost:
			if len(g) > 0 {
				if host.copyFrom(vm, g) != nil {
					return
				}
				h = g
			}
		}
	}
	s.previousHost, s.previousGuest, s.ready = h, g, true
}

// guestClipboard reads the guest's text clipboard, or replaces it when push.
func guestClipboard(root string, push bool, text []byte) ([]byte, error) {
	args := []string{"/usr/bin/env", clipboardLocale, "/usr/bin/pbpaste", "-Prefer", "txt"}
	if push {
		args = []string{"/usr/bin/env", clipboardLocale, "/bin/sh", "-c", `printf '%s' "$1" | /usr/bin/pbcopy`, "avm", string(text)}
	}
	reply, err := guest.Exec(root, 8*time.Second, args...)
	if err != nil {
		return nil, err
	}
	if reply.Status != 0 {
		return nil, errors.New(strings.TrimSpace(string(reply.Output)))
	}
	return reply.Output, nil
}
