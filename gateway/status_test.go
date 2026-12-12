package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStatusTracksExactConfigurationWithoutCredentials(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "singbox.json")
	data := []byte(`{"outbounds":[],"route":{"final":"avm-block"}}`)
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, hash, err := configSnapshot(p)
	if err != nil || hash == "" {
		t.Fatalf("snapshot: %q %v", hash, err)
	}
	if err = writeStatus(p, gatewayStatus{State: "loaded", AppliedHash: hash}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "gateway-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s gatewayStatus
	if err = json.Unmarshal(raw, &s); err != nil || s.AppliedHash != hash || s.Updated == 0 {
		t.Fatalf("status: %+v %v", s, err)
	}
	if info, err := os.Stat(filepath.Join(root, "gateway-status.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	if err = os.WriteFile(p, []byte(`{"invalid":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = configSnapshot(p); err == nil {
		t.Fatal("invalid config accepted")
	}
}

func TestReloadStatusRetainsActiveIdentityAndBlocksOnRemoval(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "singbox.json")
	raw := []byte(`{"outbounds":[],"route":{"final":"avm-block"}}`)
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gateway.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &reloader{path: p, ctx: ctx}
	exit, dns := r.initial()
	a, b := datagramPair(t)
	defer b.Close()
	g, err := NewGateway(a, testMAC, exit, dns)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	r.gateway = g
	original := r.status.AppliedHash
	if r.status.State != "loaded" || original == "" {
		t.Fatalf("initial status: %+v", r.status)
	}
	if err = os.WriteFile(p, []byte(`{"broken":`), 0600); err != nil {
		t.Fatal(err)
	}
	r.apply()
	if r.status.State != "loaded" || r.status.AppliedHash != original || r.status.Reason != "configuration_invalid" {
		t.Fatalf("invalid replacement: %+v", r.status)
	}
	if err = os.Remove(p); err != nil {
		t.Fatal(err)
	}
	r.apply()
	if r.status.State != "blocked" || r.status.AppliedHash != "" {
		t.Fatalf("missing config: %+v", r.status)
	}
	if _, ok := g.currentExit().(deadExit); !ok {
		t.Fatal("removed configuration did not block")
	}
}
