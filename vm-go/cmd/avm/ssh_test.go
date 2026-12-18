//go:build darwin && arm64

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local.avm/vm/internal/guestssh"
	"local.avm/vm/internal/profile"
)

func TestSSHArgumentsAndExitStatus(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".avm-dev")
	t.Setenv("HOME", home)
	args := []string{"-A", "-L", "1234:localhost:22", "-o", "LogLevel=DEBUG", "--", "echo", "-n", "a b"}
	got, err := sshArguments(root, home, append([]string{"ssh"}, args...))
	want := append([]string{"-F", guestssh.ConfigPath(root)}, args[:6]...)
	want = append(want, "avm-dev", "echo", "-n", "a b")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("SSH 参数 %q，%v，预期 %q", got, err, want)
	}
	fake := filepath.Join(home, "fake-ssh")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >\"$HOME/argv\"\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if status, err := runSSH(fake, got, nil); err != nil || status != 7 {
		t.Fatalf("SSH 退出码 %d，%v", status, err)
	}
	passed, err := os.ReadFile(filepath.Join(home, "argv"))
	if err != nil || string(passed) != strings.Join(want, "\n")+"\n" {
		t.Fatalf("实际传给 SSH 的参数 %q，%v", passed, err)
	}
}

func TestExecArgumentsAndExitStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".avm")
	args := []string{"exec", "--", "/bin/echo", "a b", "", "a'b", "$HOME", "; extra"}
	got, err := sshArguments(root, home, args)
	wantPrefix := []string{"-F", guestssh.ConfigPath(root), "-T", "-o", "BatchMode=yes", "--", "avm"}
	if err != nil || len(got) != len(wantPrefix)+1 || !slices.Equal(got[:len(got)-1], wantPrefix) {
		t.Fatalf("exec 参数 %q，%v", got, err)
	}
	remote := got[len(got)-1]
	cmd := exec.Command("/bin/sh", "-c", "set -- "+remote+`; printf '%s\n' "$@"`)
	if output, err := cmd.Output(); err != nil || string(output) != strings.Join(args[2:], "\n")+"\n" {
		t.Fatalf("子电脑收到的参数 %q，%v", output, err)
	}
	fake := filepath.Join(home, "fake-ssh")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 42\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if status, err := runSSH(fake, got, nil); err != nil || status != 42 {
		t.Fatalf("exec 退出码 %d，%v", status, err)
	}
}

func TestSSHCommandsRespectHostControl(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	if err := profile.SaveSettings(root, map[string]bool{"hostControl": false}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"ssh"}, {"exec", "--", "true"}, {"vm", "true"}} {
		if status, err := sshCommand(root, home, args); status != 1 || err != errHostControlOff {
			t.Fatalf("%s: %d, %v", args[0], status, err)
		}
	}
	if status, err := sshProxy([]string{"ssh-proxy", root}); status != 1 || err != errHostControlOff {
		t.Fatalf("ProxyCommand: %d, %v", status, err)
	}
}
