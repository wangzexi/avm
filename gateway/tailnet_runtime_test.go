package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fakeTailnetNode struct {
	stopped, loggedOut bool
	exit, webDesktop   bool
}

func (n *fakeTailnetNode) setWebDesktop(on bool) { n.webDesktop = on }

func (n *fakeTailnetNode) setExit(on bool) error { n.exit = on; return nil }
func (n *fakeTailnetNode) logout(context.Context) error {
	n.loggedOut = true
	return errors.New("fake control unavailable")
}
func (n *fakeTailnetNode) close() { n.stopped = true }
func (n *fakeTailnetNode) status(cfg tailnetSettings) tailnetStatus {
	return tailnetStatus{Enabled: cfg.Enabled, Exit: n.exit, WebDesktop: n.webDesktop, State: "connected"}
}

func TestTailnetSettingsAndLifecycle(t *testing.T) {
	root := t.TempDir()
	node := new(fakeTailnetNode)
	started := 0
	r := &tailnetRuntime{
		root: root,
		start: func(_ context.Context, dir, hostname string, advertise bool) (tailnetRuntimeNode, error) {
			started++
			info, err := os.Stat(dir)
			if err != nil || info.Mode().Perm() != 0700 || hostname != "avm-test" {
				t.Fatalf("start directory=%v hostname=%s err=%v", info, hostname, err)
			}
			if err := os.WriteFile(filepath.Join(dir, tailnetStateName), []byte("fake state"), 0600); err != nil {
				t.Fatal(err)
			}
			node.exit = advertise
			return node, nil
		},
	}
	ctx := context.Background()
	step := func() tailnetStatus { return r.step(ctx, "avm-test") }
	configure := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if s := step(); s.Enabled || !s.Exit || s.State != "disabled" || started != 0 {
		t.Fatalf("defaults = %+v, started %d", s, started)
	}
	configure(`{"clipboard":false,"tailnetEnabled":true}`)
	if s := step(); !s.Enabled || !s.Exit || s.WebDesktop || started != 1 {
		t.Fatalf("enabled = %+v, started %d", s, started)
	}
	configure(`{"tailnetEnabled":true,"tailnetWebDesktop":true}`)
	if s := step(); !s.WebDesktop || !s.Exit || started != 1 {
		t.Fatalf("web desktop = %+v, started %d", s, started)
	}
	configure(`{"tailnetEnabled":true,"tailnetExit":false}`)
	if s := step(); !s.Enabled || s.Exit || node.exit || s.WebDesktop || started != 1 {
		t.Fatalf("exit switch = %+v, started %d", s, started)
	}
	configure(`{"tailnetEnabled":false,"tailnetLogout":"logout-test"}`)
	if s := step(); !node.stopped || !node.loggedOut || s.Error != "logout_local_only" {
		t.Fatalf("logout = %+v, stopped=%v loggedOut=%v", s, node.stopped, node.loggedOut)
	}
	if _, err := os.Lstat(filepath.Join(root, tailnetDirName, tailnetStateName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old state survived logout: %v", err)
	}
	// A restart must keep the receipt and never replay the logout.
	r = &tailnetRuntime{root: root, start: r.start}
	if s := step(); s.Error != "logout_local_only" || s.Enabled {
		t.Fatalf("logout after restart = %+v", s)
	}
	node = new(fakeTailnetNode)
	configure(`{"tailnetEnabled":true,"tailnetLogout":"logout-test"}`)
	if s := step(); s.State != "connected" || started != 2 || node.loggedOut {
		t.Fatalf("re-enabled = %+v, started=%d, loggedOut=%v", s, started, node.loggedOut)
	}
	configure(`{"tailnetEnabled":false,"tailnetLogout":"logout-test"}`)
	if s := step(); s.State != "disabled" || !node.stopped || node.loggedOut {
		t.Fatalf("disabled = %+v, stopped=%v, loggedOut=%v", s, node.stopped, node.loggedOut)
	}
	if _, err := os.Stat(filepath.Join(root, tailnetDirName, tailnetStateName)); err != nil {
		t.Fatalf("disabling after login did not preserve the new identity: %v", err)
	}
}

func TestTailnetRejectsStateDirectorySymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, tailnetDirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := privateTailnetDir(root); err == nil {
		t.Fatal("accepted symlink as a state directory")
	}
}

func TestTailnetMalformedSettingsStopNode(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"tailnetEnabled":true,"tailnetExit":"on"}`), 0600); err != nil {
		t.Fatal(err)
	}
	node := new(fakeTailnetNode)
	r := &tailnetRuntime{root: root, node: node}
	if s := r.step(context.Background(), "avm-test"); !node.stopped || s.Error != "settings_unreadable" {
		t.Fatalf("malformed settings = %+v, stopped=%v", s, node.stopped)
	}
}
