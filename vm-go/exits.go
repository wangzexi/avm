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
	"slices"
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

// measureNode asks one address service through one node, or directly, and
// nothing else: it gives the country the node comes out in and how long that
// visit took. A node that does not answer has neither. Direct is this Mac's own
// line, asked of a domestic service because a home router may
// send foreign sites out elsewhere.
func (w *routingWindow) measureNode(node plan.Node) (string, int) {
	// The local network, which otherwise starts out direct, is switched off so
	// the trial has no way out but the one asked about.
	rule, target := "other", traceLookup
	if node.ID == plan.Direct {
		rule, target = "cn", domesticLookup
	}
	layout := plan.Plan{Rules: map[string]plan.Rule{
		rule:     {Stages: [][]string{{node.ID}}},
		plan.LAN: {Disabled: true},
	}}
	if node.ID != plan.Direct {
		layout.Nodes = []plan.Node{node}
	}
	data, err := layout.Compile()
	if err != nil {
		return "", 0
	}
	urls := []string{target}
	if node.ID == plan.Direct {
		// The lookup service takes its time answering; a static file does not.
		urls = append(urls, domesticPing)
	}
	results, err := w.fetchThrough(data, urls)
	if err != nil || results[0].Code != 200 {
		return "", 0
	}
	timed := results[len(results)-1]
	ms := 0
	if timed.Code != 0 {
		ms = millis(timed.Seconds)
	}
	return parseCountry(results[0].Body), ms
}

// measureNodes finds where nodes come out and how long they take: those named in only, or else those not
// known yet, or all of them. The page hears of each as it comes in.
func (w *routingWindow) measureNodes(all bool, only ...string) {
	w.detection.Lock()
	defer w.detection.Unlock()
	if w.gateway == "" {
		return
	}
	w.mu.Lock()
	// Where a direct connection leaves from changes when this Mac moves, so it is
	// looked up every time.
	var unknown []plan.Node
	if len(only) == 0 || slices.Contains(only, plan.Direct) {
		unknown = append(unknown, plan.Node{ID: plan.Direct})
	}
	for _, n := range w.body.Nodes {
		wanted := all || w.exits[n.ID] == ""
		if len(only) > 0 {
			wanted = slices.Contains(only, n.ID)
		}
		if !n.Missing && wanted {
			unknown = append(unknown, n)
		}
	}
	if w.exits == nil {
		w.exits = map[string]string{}
	}
	if w.delays == nil {
		w.delays = map[string]int{}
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
			country, ms := w.measureNode(n)
			<-slots
			w.mu.Lock()
			defer w.mu.Unlock()
			delete(w.pending, n.ID)
			if country == "" {
				delete(w.exits, n.ID)
				delete(w.delays, n.ID)
			} else {
				w.exits[n.ID], w.delays[n.ID] = country, ms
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
	send(map[string]any{"action": C.avmActionExits, "exits": maps.Clone(w.exits), "pending": maps.Clone(w.pending), "delays": maps.Clone(w.delays)})
}
