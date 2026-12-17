//go:build darwin && arm64

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFirstBootDoesNotTracePassword(t *testing.T) {
	if strings.Contains(string(firstbootScript), "set -x") {
		t.Fatal("first boot must not trace commands containing the password")
	}
}

func TestFirstBootSetsAndVerifiesGuestNames(t *testing.T) {
	script := string(firstbootScript)
	for _, want := range []string{
		`for name in ComputerName LocalHostName HostName; do`,
		`scutil --set "$name" AVM`,
		`scutil --get "$name"`,
		`[ "$actual" != AVM ]`,
		`rm -f "$daemon"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("首启脚本缺少 %q", want)
		}
	}
}

func TestFirstBootFilesAreWritten(t *testing.T) {
	volume := t.TempDir()
	for _, dir := range []string{"private/etc", "private/var/db", "Library/LaunchDaemons"} {
		if err := os.MkdirAll(filepath.Join(volume, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	list := filepath.Join(volume, rootOwned)
	if err := os.WriteFile(list, []byte("loopback 127\n"), 0644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(list)
	if err := writeFirstBoot(volume, []byte("agent"), account{"a&b"}, "fake'<&>pass"); err != nil {
		t.Fatal(err)
	}
	daemon := filepath.Join(volume, daemonPath)
	after, err := os.Stat(daemon)
	// The daemon has to be the very file that was root's.
	if err != nil || after.Sys().(*syscall.Stat_t).Ino != before.Sys().(*syscall.Stat_t).Ino {
		t.Fatalf("the daemon is a new file: %v", err)
	}
	if after.Mode().Perm() != 0600 {
		t.Fatal("the daemon contains a password and must be private")
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", daemon).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	data, _ := os.ReadFile(daemon)
	if !bytes.Contains(data, []byte("a&amp;b")) {
		t.Errorf("%s", data)
	}
	if kept, _ := os.ReadFile(list); string(kept) != "loopback 127\n" {
		t.Errorf("the borrowed file was not put back: %q", kept)
	}
}

func TestFirstBootShellSyntax(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-n")
	cmd.Stdin = bytes.NewReader(firstbootScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
}
