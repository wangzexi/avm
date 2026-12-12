//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"testing"

	"local.avm/vm/internal/plan"
)

func TestExitCountriesComeOnlyFromTheNodeItself(t *testing.T) {
	root := t.TempDir()
	// Stands in for the gateway: only the node on port 1111 answers, and a
	// trial that could reach any other way out is rejected.
	gateway := filepath.Join(root, "gateway")
	script := `#!/bin/sh
grep -q '"direct"' "$2" && exit 1
grep -q 1111 "$2" && grep -q 2222 "$2" && exit 1
grep -q 1111 "$2" || exit 1
printf '[{"code":200,"seconds":0.1,"body":"ip=192.0.2.1\\nloc=JP\\n"}]'
`
	if err := os.WriteFile(gateway, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	node := func(id string, port int) plan.Node {
		return plan.Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": port}}
	}
	w := &routingWindow{root: root, gateway: gateway, config: filepath.Join(root, "singbox.json"),
		body:  plan.Plan{Nodes: []plan.Node{node("up", 1111), node("down", 2222)}},
		exits: map[string]string{"down": "US"}}
	w.measureNodes(true)
	if w.exits["up"] != "JP" {
		t.Errorf("reachable node: %q", w.exits["up"])
	}
	if w.delays["up"] != 100 || len(w.delays) != 1 {
		t.Errorf("delays %v", w.delays)
	}
	if country, ok := w.exits["down"]; ok {
		t.Errorf("a node that does not answer is shown in %q", country)
	}
	if saved := loadExits(root); saved["up"] != "JP" || len(saved) != 1 {
		t.Errorf("saved %v", saved)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "trial-*")); len(left) != 0 {
		t.Errorf("node credentials left behind: %v", left)
	}
	delete(w.exits, "up")
	w.measureNodes(false, "down")
	if _, ok := w.exits["up"]; ok {
		t.Error("asking about one node tried another")
	}
}
