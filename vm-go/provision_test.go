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

func TestOnlyTheAttachedImageIsEverModified(t *testing.T) {
	listed := []byte(`{"Containers":[
	 {"PhysicalStores":[{"DeviceIdentifier":"disk0s2"}],"Volumes":[
	   {"DeviceIdentifier":"disk3s1","Roles":["System"]},{"DeviceIdentifier":"disk3s5","Roles":["Data"]}]},
	 {"PhysicalStores":[{"DeviceIdentifier":"disk8s1"}],"Volumes":[{"DeviceIdentifier":"disk9s1","Roles":["xART"]}]},
	 {"PhysicalStores":[{"DeviceIdentifier":"disk8s2"}],"Volumes":[
	   {"DeviceIdentifier":"disk10s1","Roles":["System"]},{"DeviceIdentifier":"disk10s5","Roles":["Data"]}]}]}`)
	if got, err := dataVolume(listed, []string{"disk8", "disk8s1", "disk8s2"}); err != nil || got != "disk10s5" {
		t.Errorf("got %q %v", got, err)
	}
	if got, err := dataVolume(listed, []string{"disk8", "disk8s1"}); err == nil {
		t.Errorf("chose %q, which is not on the image", got)
	}
}

func TestFirstBootDoesNotTracePassword(t *testing.T) {
	if strings.Contains(string(firstbootScript), "set -x") {
		t.Fatal("first boot must not trace commands containing the password")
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
