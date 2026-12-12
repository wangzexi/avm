package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, path string, cfg *Config) {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func chain(name string, hops ...*socksServer) map[string][]json.RawMessage {
	list := make([]json.RawMessage, 0, len(hops))
	for _, h := range hops {
		list = append(list, hop(h.addr))
	}
	return map[string][]json.RawMessage{name: list}
}

func TestReloadSwitchesResetsAndKeepsOldOnFailure(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	target := startBackend(t, echo)
	first, second := startSocks(t), startSocks(t)
	path := filepath.Join(t.TempDir(), "singbox.json")
	writeConfig(t, path, &Config{DNS: dns, Active: "one", Chains: chain("one", first)})

	r := &reloader{path: path, ctx: context.Background()}
	exit, resolver := r.initial()
	g, guest := newRig(t, exit)
	g.SetResolver(resolver)
	r.gateway = g
	t.Cleanup(func() {
		if r.current != nil {
			r.current.Close()
		}
	})

	first.remap, first.keep = target, dns
	c, err := guest.dialTCP(within(t, 5*time.Second), "203.0.113.9:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	pong := make([]byte, 4)
	if _, err := io.ReadFull(c, pong); err != nil || string(pong) != "ping" {
		t.Fatalf("echo = %q, %v", pong, err)
	}

	// Saving a file that leaves the ways out alone must not cut connections.
	r.apply()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, pong); err != nil || string(pong) != "ping" {
		t.Fatalf("an unchanged configuration reset the connection: %q, %v", pong, err)
	}

	// A broken candidate: the second chain is down. The probe must fail and the
	// first chain must stay in charge.
	second.listener.Close()
	writeConfig(t, path, &Config{DNS: dns, Active: "two", Chains: chain("two", second)})
	r.apply()
	before := len(first.seen())
	if c, err := guest.dialTCP(within(t, 3*time.Second), "203.0.113.9:81"); err == nil {
		c.Close()
	}
	if len(first.seen()) <= before {
		t.Fatal("failed candidate replaced the working chain")
	}

	// A valid candidate takes over and old connections are reset.
	live := startSocks(t)
	live.remap, live.keep = target, dns
	writeConfig(t, path, &Config{DNS: dns, Active: "three", Chains: chain("three", live)})
	r.apply()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || !strings.Contains(err.Error(), "reset") {
		t.Fatalf("established connection ended with %v, want a reset", err)
	}
	c2, err := guest.dialTCP(within(t, 5*time.Second), "203.0.113.9:82")
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if _, err := c2.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c2, pong); err != nil || string(pong) != "ping" {
		t.Fatalf("echo through the new chain = %q, %v", pong, err)
	}
	if got := live.seen(); len(got) == 0 || got[len(got)-1] != "203.0.113.9:82" {
		t.Fatalf("new chain saw %v", got)
	}
}

func TestNoConfigMeansNoNetwork(t *testing.T) {
	r := &reloader{path: filepath.Join(t.TempDir(), "missing.json"), ctx: context.Background()}
	exit, _ := r.initial()
	_, guest := newRig(t, exit)
	if c, err := guest.dialTCP(within(t, 2*time.Second), "203.0.113.9:80"); err == nil {
		c.Close()
		t.Fatal("connected without any configuration")
	}
}

func TestCheckProbesBeforeAccepting(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	live, dead := startSocks(t), startSocks(t)
	dead.listener.Close()
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "good.json"), filepath.Join(dir, "bad.json")
	writeConfig(t, good, &Config{DNS: dns, Active: "a", Chains: chain("a", live)})
	writeConfig(t, bad, &Config{DNS: dns, Active: "a", Chains: chain("a", dead)})
	if err := check(good); err != nil {
		t.Fatalf("working chain rejected: %v", err)
	}
	if err := check(bad); err == nil {
		t.Fatal("dead chain accepted")
	}
}
