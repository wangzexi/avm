package main

import (
	"path/filepath"
	"testing"

	"local.avm/vm/internal/plan"
)

func TestRemovingANodeTakesEffectWithoutApplyingTheDrawnRoutes(t *testing.T) {
	node := func(id string) plan.Node {
		return plan.Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1080}}
	}
	root := t.TempDir()
	w := &routingWindow{root: root, gateway: "/usr/bin/true", config: filepath.Join(root, "singbox.json"),
		body: plan.Plan{Nodes: []plan.Node{node("a"), node("b")},
			Rules: map[string]plan.Rule{"other": {Stages: [][]string{{"a"}}}}}}
	var err error
	if w.hash, err = savedHash(w.config); err != nil {
		t.Fatal(err)
	}
	listen(func(map[string]any) {})
	defer listen(nil)
	// "cn" is only drawn on screen.
	w.subscribe(`{"id":"b","remove":true,"rules":{"other":{"stages":[["a"]]},"cn":{"stages":[["a"]]}}}`)
	saved, err := plan.Load(w.config)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Nodes) != 1 || saved.Nodes[0].ID != "a" {
		t.Fatalf("nodes %+v", saved.Nodes)
	}
	if len(saved.Rules["cn"].Stages) != 0 || len(saved.Rules["other"].Stages) != 1 {
		t.Fatalf("rules %+v", saved.Rules)
	}

	w.gateway = "/usr/bin/false"
	w.subscribe(`{"id":"a","remove":true}`)
	if len(w.body.Nodes) != 1 || len(w.body.Rules["other"].Stages) != 1 {
		t.Fatalf("a change that was not saved stayed: %+v", w.body)
	}
}
