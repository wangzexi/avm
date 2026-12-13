//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGatewayRestart(t *testing.T) {
	root := t.TempDir()
	pidPath := filepath.Join(root, "pid")
	launcher := filepath.Join(root, "gateway")
	script := []byte("#!/bin/sh\nprintf '%s' \"$$\" > \"$1\"\nexec /bin/sleep 30\n")
	if err := os.WriteFile(launcher, script, 0700); err != nil {
		t.Fatal(err)
	}
	stop, err := superviseGateway(launcher, pidPath, "", root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	waitForPID := func(previous int) int {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			data, _ := os.ReadFile(pidPath)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 && pid != previous {
				return pid
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("gateway did not start a new process")
		return 0
	}
	first := waitForPID(0)
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	second := waitForPID(first)
	if err := syscall.Kill(second, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitForPID(second)
}

func TestReplacedGatewayIsRestarted(t *testing.T) {
	dir := t.TempDir()
	program, ran := filepath.Join(dir, "gateway"), filepath.Join(dir, "ran")
	install := func(name string) {
		script := "#!/bin/sh\necho " + name + " >> '" + ran + "'\nexec /bin/sleep 60\n"
		if err := os.WriteFile(program+".new", []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(program+".new", program); err != nil {
			t.Fatal(err)
		}
	}
	waitFor := func(want string) {
		t.Helper()
		var data []byte
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if data, _ = os.ReadFile(ran); string(data) == want {
				return
			}
		}
		t.Fatalf("started %q, want %q", data, want)
	}
	nic, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer nic.Close()
	install("old")
	stop, err := superviseGateway(program, "config", "mac", dir, nic)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitFor("old\n")
	install("new")
	waitFor("old\nnew\n")
}
