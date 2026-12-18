//go:build darwin && arm64

package main

import (
	"slices"
	"testing"
)

func TestGuestCommands(t *testing.T) {
	if got, err := guestArgv([]string{"vm", "ls | wc -l"}); err != nil || !slices.Equal(got, []string{"/bin/zsh", "-lc", "ls | wc -l"}) {
		t.Errorf("command line: %q %v", got, err)
	}
	if got, err := guestArgv([]string{"exec", "--", "/bin/echo", "a b"}); err != nil || !slices.Equal(got, []string{"/bin/echo", "a b"}) {
		t.Errorf("exec: %q %v", got, err)
	}
	if _, err := guestArgv([]string{"vm"}); err == nil {
		t.Error("ran nothing")
	}
}
