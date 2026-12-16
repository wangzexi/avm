//go:build darwin && arm64

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local.avm/vm/internal/profile"
)

func TestGuestSSHOptions(t *testing.T) {
	executable := "/Applications/It's AVM/avm"
	root := "/tmp/AVM %h $profile"
	options, err := guestSSHOptions(executable, root, "guest-user")
	if err != nil {
		t.Fatal(err)
	}
	proxy := strings.TrimPrefix(options[0], "ProxyCommand ")
	if !strings.Contains(proxy, "%%h") {
		t.Fatal("profile path contains an unescaped SSH token")
	}
	// Parse the proxy arguments without launching AVM or making a connection.
	proxy = strings.ReplaceAll(proxy, "%%", "%")
	out, err := exec.Command("/bin/sh", "-c", "set -- "+proxy+`; printf '%s\n' "$@"`).Output()
	want := []string{executable, "-root", root, "exec", "--", "/usr/bin/nc", "127.0.0.1", "22"}
	if err != nil || string(out) != strings.Join(want, "\n")+"\n" {
		t.Fatalf("proxy arguments: %q, %v", out, err)
	}
	args := options.argv([]string{"-v", "-p", "22", "--", "sw_vers"})
	wantTail := []string{"-v", "-p", "22", "avm", "sw_vers"}
	if !slices.Equal(args[:2], []string{"-F", "/dev/null"}) ||
		!slices.Equal(args[len(args)-len(wantTail):], wantTail) {
		t.Fatalf("SSH arguments: %q", args)
	}
	config := options.config()
	for _, line := range []string{
		"Host avm\n",
		"    User \"guest-user\"\n",
		"    IdentitiesOnly yes\n",
		"    StrictHostKeyChecking no\n",
	} {
		if !strings.Contains(config, line) {
			t.Errorf("missing %q in %s", line, config)
		}
	}
	withoutUser, err := guestSSHOptions(executable, root, "")
	if err != nil || strings.Contains(withoutUser.config(), "    User ") {
		t.Fatalf("unexpected default username: %v, %v", withoutUser, err)
	}
	if _, err := guestSSHOptions(executable, root+"\nHost *", ""); err == nil {
		t.Fatal("accepted a path that could add config lines")
	}
}

func TestPrepareSSHIsIdempotent(t *testing.T) {
	root, guestHome := t.TempDir(), t.TempDir()
	const key = "ssh-ed25519 fake-public-key"
	generations := 0
	keygen := func(args ...string) error {
		generations++
		want := []string{"-q", "-t", "ed25519", "-N", "", "-C", "avm", "-f"}
		if len(args) != len(want)+1 || !slices.Equal(args[:len(want)], want) {
			t.Fatalf("keygen arguments: %q", args)
		}
		private := args[len(args)-1]
		if err := os.WriteFile(private, []byte("fake private key"), 0644); err != nil {
			return err
		}
		if generations == 1 {
			return errors.New("fake generation failure")
		}
		return os.WriteFile(private+".pub", []byte(key+" avm\n"), 0644)
	}
	authorizations := 0
	authorize := func(public string) error {
		authorizations++
		if public != key {
			t.Fatalf("unexpected key: %q", public)
		}
		if authorizations == 1 {
			return errors.New("fake channel failure")
		}
		script := strings.ReplaceAll(authorizeSSHKey, "$HOME", "$AVM_TEST_GUEST_HOME")
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = append(os.Environ(), "AVM_TEST_GUEST_HOME="+guestHome)
		cmd.Stdin = strings.NewReader(public + "\n")
		return cmd.Run()
	}
	for i := range 4 {
		err := prepareSSH(root, keygen, authorize)
		if (err != nil) != (i < 2) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if generations != 2 || authorizations != 3 {
		t.Fatalf("generated %d times, attempted authorization %d times", generations, authorizations)
	}
	dir := filepath.Join(guestHome, ".ssh")
	file := filepath.Join(dir, "authorized_keys")
	data, err := os.ReadFile(file)
	if err != nil || strings.TrimSpace(string(data)) != key {
		t.Fatalf("public key was not added exactly once: %q, %v", data, err)
	}
	for path, mode := range map[string]os.FileMode{
		dir: 0700, file: 0600, filepath.Join(root, "ssh", "id_ed25519"): 0600,
	} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("unexpected permissions for %s: %v, %v", path, info, err)
		}
	}
}

func TestSSHCommandsRespectHostControl(t *testing.T) {
	root := t.TempDir()
	if err := profile.SaveSettings(root, map[string]bool{"hostControl": false}); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"ssh", "ssh-config"} {
		status, err := sshCommand(root, []string{verb})
		if status != 1 || err == nil || !strings.Contains(err.Error(), "已经关掉") {
			t.Fatalf("%s: status %d, error %v", verb, status, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "ssh.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SSH set up keys with hostControl off: %v", err)
	}
}
