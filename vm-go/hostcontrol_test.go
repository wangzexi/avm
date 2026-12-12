//go:build darwin && arm64

package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"local.avm/vm/internal/profile"
)

// Runs the real guest command against the real handler.
func TestGuestRunsHostCommandsOnlyWhenAllowed(t *testing.T) {
	root, guestHome := t.TempDir(), t.TempDir()
	server := httptest.NewServer(hostControl(root, "secret"))
	defer server.Close()
	configure := func(token string) {
		path := filepath.Join(guestHome, ".config", "avm", "host")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(server.URL+"/exec\n"+token+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, int) {
		command := exec.Command("/bin/sh", append([]string{"guest_avm.sh"}, args...)...)
		command.Env = append(os.Environ(), "HOME="+guestHome)
		output, _ := command.CombinedOutput()
		return string(output), command.ProcessState.ExitCode()
	}
	marker := filepath.Join(root, "ran")
	configure("secret")

	if output, status := run("host", "touch '"+marker+"'"); status == 0 || !strings.Contains(output, "没有允许") {
		t.Errorf("ran with the switch off: %d %q", status, output)
	}
	if err := savePreferences(root, preferences{GuestControl: true}); err != nil {
		t.Fatal(err)
	}
	configure("wrong")
	if _, status := run("host", "touch '"+marker+"'"); status == 0 {
		t.Error("ran with the wrong token")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a refused command ran")
	}
	configure("secret")
	if output, status := run("host", "echo a b | tr a-z A-Z; exit 7"); status != 7 || output != "A B\n" {
		t.Errorf("command line: %d %q", status, output)
	}
	if output, status := run("host", "printf", "[%s]", "two words", "a&b=c"); status != 0 || output != "[two words][a&b=c]" {
		t.Errorf("arguments: %d %q", status, output)
	}
	if output, status := run("help"); status != 0 || !strings.Contains(output, "avm host") {
		t.Errorf("help: %d %q", status, output)
	}
}

func TestOnlyTheHostMayControlTheGuestByDefault(t *testing.T) {
	root := t.TempDir()
	for _, saved := range []string{"", "not json", `{"clipboard":false}`} {
		if saved != "" {
			if err := os.WriteFile(filepath.Join(root, profile.SettingsName), []byte(saved), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if p := loadPreferences(root); p.GuestControl || !p.HostControl {
			t.Errorf("%q: %+v", saved, p)
		}
	}
}

func TestGuestAlwaysHasTheCommandButReachesTheHostOnlyWhenOn(t *testing.T) {
	home := t.TempDir()
	install := func(state string) {
		command := exec.Command("/bin/sh", "-c", installScript, "avm", state, "http://host:1/exec", "token", guestCommand)
		command.Env = append(os.Environ(), "HOME="+home)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", state, err, out)
		}
	}
	config := filepath.Join(home, ".config/avm/host")
	for _, state := range []string{"off", "on", "off"} {
		install(state)
		if info, err := os.Stat(filepath.Join(home, ".local/bin/avm")); err != nil || info.Mode().Perm()&0100 == 0 {
			t.Fatalf("%s: the command is missing: %v", state, err)
		}
		if _, err := os.Stat(config); (err == nil) != (state == "on") {
			t.Errorf("%s: access to the host: %v", state, err)
		}
	}
	profile, _ := os.ReadFile(filepath.Join(home, ".zprofile"))
	if strings.Count(string(profile), "# avm command") != 1 {
		t.Errorf("PATH added more than once:\n%s", profile)
	}
}
