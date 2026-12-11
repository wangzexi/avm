//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"local.avm/vm/internal/plan"
)

// exitsName holds the country each node was last seen to leave from. It is kept
// apart from the configuration so that learning it does not reload the gateway.
const exitsName = "exits.json"

// Each trial is a process of its own.
const exitTrials = 8

func loadExits(root string) map[string]string {
	exits := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(root, exitsName)); err == nil {
		_ = json.Unmarshal(data, &exits)
	}
	return exits
}

// exitCountry visits Cloudflare through one node, or directly, and nothing
// else, and returns the country it saw. A node that does not answer has none.
func (w *routingWindow) exitCountry(node plan.Node) string {
	// The local network, which otherwise starts out direct, is switched off so
	// the trial has no way out but the node.
	layout := plan.Plan{Rules: map[string]plan.Rule{
		"other":  {Stages: [][]string{{node.ID}}},
		plan.LAN: {Disabled: true},
	}}
	if node.ID != plan.Direct {
		layout.Nodes = []plan.Node{node}
	}
	data, err := layout.Compile()
	if err != nil {
		return ""
	}
	results, err := w.fetchThrough(data, []string{exitTargets["other"]})
	if err != nil || results[0].Code != 200 {
		return ""
	}
	return parseReading(results[0].Body + "\n0").Loc
}

// detect finds where nodes leave from: those not known yet, or all of them.
// The page hears of each as it comes in.
func (w *routingWindow) detect(all bool) {
	w.detection.Lock()
	defer w.detection.Unlock()
	if w.gateway == "" {
		return
	}
	w.mu.Lock()
	// Where a direct connection leaves from changes when this Mac moves, so it is
	// looked up every time.
	unknown := []plan.Node{{ID: plan.Direct}}
	for _, n := range w.body.Nodes {
		if !n.Missing && (all || w.exits[n.ID] == "") {
			unknown = append(unknown, n)
		}
	}
	if w.exits == nil {
		w.exits = map[string]string{}
	}
	w.pending = map[string]bool{}
	for _, n := range unknown {
		w.pending[n.ID] = true
	}
	w.publishExits()
	w.mu.Unlock()

	var group sync.WaitGroup
	slots := make(chan struct{}, exitTrials)
	for _, n := range unknown {
		group.Add(1)
		slots <- struct{}{}
		go func() {
			defer group.Done()
			country := w.exitCountry(n)
			<-slots
			w.mu.Lock()
			defer w.mu.Unlock()
			delete(w.pending, n.ID)
			if country == "" {
				delete(w.exits, n.ID)
			} else {
				w.exits[n.ID] = country
			}
			w.publishExits()
		}()
	}
	group.Wait()

	w.mu.Lock()
	defer w.mu.Unlock()
	if data, err := json.Marshal(w.exits); err == nil && w.root != "" {
		_ = replaceFile(filepath.Join(w.root, exitsName), data)
	}
}

// publishExits is called with w.mu held.
func (w *routingWindow) publishExits() {
	send(map[string]any{"action": C.avmActionExits, "exits": maps.Clone(w.exits), "pending": maps.Clone(w.pending)})
}
