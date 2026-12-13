//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"local.avm/vm/internal/plan"
)

// testCLI runs commands against a fresh profile, with a gateway that accepts
// every configuration.
func testCLI(t *testing.T) (string, func(args ...string) (string, error)) {
	t.Helper()
	root := t.TempDir()
	gateway := filepath.Join(root, "gateway")
	if err := os.WriteFile(gateway, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return root, func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runCLI(options{root: root, gateway: gateway}, args, &out)
		return out.String(), err
	}
}

func TestCommandLineRoutesAManualNode(t *testing.T) {
	root, run := testCLI(t)
	node := filepath.Join(root, "node.json")
	for name, address := range map[string]string{"first": "203.0.113.1", "second": "203.0.113.2"} {
		if err := os.WriteFile(node, []byte(`{"type":"socks","server":"`+address+`","server_port":1080,"password":"example"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := run("network", "node", "add", name, node); err != nil {
			t.Fatal(err)
		}
	}
	list, err := run("network", "node", "list")
	if err != nil || !strings.Contains(list, "first") || strings.Contains(list, "example") {
		t.Fatalf("list must name the nodes and keep secrets out: %q %v", list, err)
	}
	if _, err := run("network", "route", "set", "ai", "first,second"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("network", "route", "set", "other", "first", "second"); err != nil {
		t.Fatal(err)
	}
	saved, err := plan.Load(filepath.Join(root, "singbox.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Rules["claude"].Stages; len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("one hop with a choice: %v", got)
	}
	if got := saved.Rules["other"].Stages; len(got) != 2 {
		t.Fatalf("two hops in order: %v", got)
	}
	if _, err := run("network", "node", "remove", "first"); err == nil {
		t.Fatal("removed a node a route uses")
	}
	if _, err := run("network", "route", "off", "ai"); err != nil {
		t.Fatal(err)
	}
	listed, err := run("network", "route", "list")
	var rules []struct {
		Rule string     `json:"rule"`
		On   bool       `json:"on"`
		Hops [][]string `json:"hops"`
	}
	if err != nil || json.Unmarshal([]byte(listed), &rules) != nil || rules[0].Rule != "ai" || rules[0].On || len(rules[0].Hops) != 1 {
		t.Fatalf("route list: %s %v", listed, err)
	}
}

func TestCommandLineRefusesWithoutChanging(t *testing.T) {
	root, run := testCLI(t)
	for _, args := range [][]string{
		{"network", "route", "set", "other", "nobody"},
		{"network", "route", "set", "other"},
		{"network", "node", "add", "x", filepath.Join(root, "missing.json")},
		{"network", "sub", "remove", "unknown"},
		{"advanced", "clipboard", "maybe"},
		{"advanced", "hostControl", "off"},
		{"link", "clipboard", "off"},
		{"advanced", "delete"},
		{"network"},
		{"nonsense"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "singbox.json")); !os.IsNotExist(err) {
		t.Fatal("a refused command wrote a configuration")
	}
}

func TestCommandLineSwitches(t *testing.T) {
	root, run := testCLI(t)
	if _, err := run("advanced", "clipboard", "off"); err != nil {
		t.Fatal(err)
	}
	if p := loadPreferences(root); p.Clipboard || !p.Audio || p.GuestControl {
		t.Fatalf("only the clipboard changes: %+v", p)
	}
	status, err := run("status")
	if err != nil || !strings.Contains(status, `"clipboard": false`) || !strings.Contains(status, `"running": false`) {
		t.Fatalf("status: %s %v", status, err)
	}
}

func TestCommandLineTailnetSwitchesAndStatus(t *testing.T) {
	_, run := testCLI(t)
	for _, args := range [][]string{{"tailnet", "on"}, {"tailnet", "exit", "off"}} {
		if _, err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := run("status")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Tailnet struct {
			Enabled bool
			Exit    bool
			State   string
		}
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil || !s.Tailnet.Enabled || s.Tailnet.Exit || s.Tailnet.State != "waiting_vm" {
		t.Fatalf("status = %+v (%v)", s, err)
	}
	if _, err := run("tailnet", "login-url"); err == nil {
		t.Fatal("returned a login URL with no gateway running")
	}
	if _, err := run("tailnet", "logout"); err != nil {
		t.Fatal(err)
	}
	if raw, err := run("tailnet", "status"); err != nil || !strings.Contains(raw, `"state": "disabled"`) {
		t.Fatalf("tailnet status after logout = %s (%v)", raw, err)
	}
}
