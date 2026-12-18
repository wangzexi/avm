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
	if err := writeFirstBoot(volume, []byte("agent"), account{"a&b"}, "fake'<&>pass", []byte("ssh-ed25519 fake-key\n")); err != nil {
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

func TestFirstBootSSHAuthorizedKeys(t *testing.T) {
	volume := t.TempDir()
	t.Setenv("HOME", volume)
	for _, dir := range []string{"private/etc", "private/var/db", "Library/LaunchDaemons", "Users/test"} {
		if err := os.MkdirAll(filepath.Join(volume, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(volume, rootOwned), nil, 0644); err != nil {
		t.Fatal(err)
	}
	public := []byte("ssh-ed25519 fake-test-key\n")
	if err := writeFirstBoot(volume, []byte("agent"), account{"test"}, "fake-test-password", public); err != nil {
		t.Fatal(err)
	}
	support := filepath.Join(volume, supportDirectory)
	staged := filepath.Join(support, "authorized_keys")
	if data, err := os.ReadFile(staged); err != nil || !bytes.Equal(data, public) {
		t.Fatalf("离线授权文件 %q，%v", data, err)
	}
	home := filepath.Join(volume, "Users", "test")
	for range 2 {
		cmd := exec.Command("/bin/sh", filepath.Join(support, "authorize-ssh.sh"), home)
		cmd.Stdin = bytes.NewReader(public)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("安装授权文件: %s: %v", out, err)
		}
	}
	sshDir := filepath.Join(home, ".ssh")
	keyFile := filepath.Join(sshDir, "authorized_keys")
	if data, err := os.ReadFile(keyFile); err != nil || strings.TrimSpace(string(data)) != strings.TrimSpace(string(public)) {
		t.Fatalf("重复写入或缺少公钥：%q，%v", data, err)
	}
	for path, mode := range map[string]os.FileMode{staged: 0600, sshDir: 0700, keyFile: 0600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		owner := info.Sys().(*syscall.Stat_t)
		if info.Mode().Perm() != mode || owner.Uid != uint32(os.Getuid()) || owner.Gid != uint32(os.Getgid()) {
			t.Fatalf("权限或属主错误：%s %v %d:%d", path, info.Mode(), owner.Uid, owner.Gid)
		}
	}
	original := []byte("no-agent-forwarding " + strings.TrimSpace(string(public)) + " existing-comment")
	if err := os.WriteFile(keyFile, original, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", filepath.Join(support, "authorize-ssh.sh"), home)
	cmd.Stdin = bytes.NewReader(public)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("核对已授权的公钥：%s: %v", out, err)
	}
	if data, err := os.ReadFile(keyFile); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("改动了已有的授权条目：%q，%v", data, err)
	}
	if !bytes.Contains(firstbootScript, []byte(`chown "$user:staff" "$home/.ssh" "$home/.ssh/authorized_keys" || exit 1`)) {
		t.Fatal("首启缺少子电脑账户的属主设置")
	}
}
