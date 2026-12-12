//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestSwitchingHostControlOffStopsTheCommand(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"folders":[],"hostControl":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if status, err := runInGuest(root, []string{"vm", "true"}); status == 0 || err == nil || !strings.Contains(err.Error(), "关掉") {
		t.Errorf("got %d %v", status, err)
	}
}
