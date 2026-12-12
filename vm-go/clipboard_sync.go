//go:build darwin && arm64

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"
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

func syncClipboard(root string, done <-chan struct{}) {
	cache, err := os.UserCacheDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go: clipboard:", err)
		return
	}
	moves := &files{
		host:      &board{machine: hostMachine{}},
		guest:     &board{machine: guestMachine{root}},
		hostCache: filepath.Join(cache, "avm-clipboard"),
		shared:    func(guestHome string) ([]sharedPair, error) { return sharedFolders(root, guestHome) },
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
		if err := s.step(moves); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go: clipboard:", err)
		}
	}
}

type clipboardSync struct {
	previousHost, previousGuest []byte
	ready                       bool
}

// step copies whichever side changed since the last call to the other one. It
// reports a failed copy, which is not tried again. A side that cannot be read,
// such as a guest that is still starting, is no error.
func (s *clipboardSync) step(moves *files) error {
	h, err := moves.host.read()
	if err != nil {
		s.ready = false
		return nil
	}
	g, err := moves.guest.read()
	if err != nil {
		s.ready = false
		return nil
	}
	hostKey, guestKey := h.key(), g.key()
	if s.ready {
		var written bool
		switch decideClipboard(s.previousHost, s.previousGuest, hostKey, guestKey) {
		case clipboardToGuest:
			if len(hostKey) > 0 {
				if written, err = moves.copy(moves.guest, h); written {
					guestKey = hostKey
				} else if err == nil {
					s.ready = false
					return nil
				}
			}
		case clipboardToHost:
			if len(guestKey) > 0 {
				if written, err = moves.copy(moves.host, g); written {
					hostKey = guestKey
				} else if err == nil {
					s.ready = false
					return nil
				}
			}
		}
	}
	s.previousHost, s.previousGuest, s.ready = hostKey, guestKey, true
	return err
}
