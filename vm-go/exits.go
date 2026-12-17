//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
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
func (w *routingWindow) measureNode(ctx context.Context, node plan.Node) (string, int) {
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
	results, err := w.fetchThrough(ctx, data, urls)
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

type nodeDetection struct {
	done   chan struct{}
	cancel context.CancelFunc
}

type nodeReadings struct {
	exits    map[string]string
	delays   map[string]int
	hash     string
	nodeHash string
}

func nodeHash(nodes []plan.Node) string {
	data, _ := json.Marshal(nodes)
	return profile.Hash(data)
}

func (w *routingWindow) measureNodes(all bool, only ...string) bool {
	return w.detectNodes(context.Background(), all, false, only...) != nil
}

func (w *routingWindow) detectNodes(ctx context.Context, all, restoring bool, only ...string) *nodeReadings {
	readings := &nodeReadings{exits: map[string]string{}, delays: map[string]int{}}
	if w.gateway == "" {
		return readings
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	round := &nodeDetection{done: make(chan struct{}), cancel: cancel}
	defer close(round.done)
	w.mu.Lock()
	for w.detection != nil {
		// 恢复默认有独立时限，需要优先于后台检测。
		if restoring {
			w.detection.cancel()
			break
		}
		done := w.detection.done
		w.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil
		}
		w.mu.Lock()
	}
	if ctx.Err() != nil {
		w.mu.Unlock()
		return nil
	}
	w.detection = round
	readings.hash = w.hash
	readings.nodeHash = nodeHash(w.body.Nodes)
	var unknown []plan.Node
	if !restoring && (len(only) == 0 || slices.Contains(only, plan.Direct)) {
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
	w.publishExits(false)
	w.mu.Unlock()

	var group sync.WaitGroup
	slots := make(chan struct{}, exitTrials)
trials:
	for _, n := range unknown {
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			break trials
		case slots <- struct{}{}:
		}
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() { <-slots }()
			country, ms := w.measureNode(ctx, n)
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.detection != round {
				return
			}
			delete(w.pending, n.ID)
			if country == "" {
				delete(w.exits, n.ID)
				delete(w.delays, n.ID)
			} else {
				w.exits[n.ID], w.delays[n.ID] = country, ms
				readings.exits[n.ID], readings.delays[n.ID] = country, ms
			}
			w.publishExits(all && !restoring && len(w.pending) == 0)
		}()
	}
	group.Wait()

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.detection != round {
		return nil
	}
	w.detection = nil
	if len(w.pending) > 0 {
		for id := range w.pending {
			delete(w.exits, id)
			delete(w.delays, id)
		}
		clear(w.pending)
		w.publishExits(false)
	}
	if data, err := json.Marshal(w.exits); err == nil && w.root != "" {
		_ = replaceFile(filepath.Join(w.root, exitsName), data)
	}
	return readings
}

// publishExits is called with w.mu held.
func (w *routingWindow) publishExits(checkDefault bool) {
	payload := map[string]any{"action": C.avmActionExits, "exits": maps.Clone(w.exits), "pending": maps.Clone(w.pending), "delays": maps.Clone(w.delays)}
	if checkDefault {
		payload["atDefault"] = w.body.IsDefault(w.exits, w.delays)
	}
	send(payload)
}
