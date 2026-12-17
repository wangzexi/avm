//go:build darwin && arm64

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

// reading is how long the sites of one route take.
type reading struct {
	// Sites holds one delay per sample of the rule, -1 where unreachable.
	Sites []int
	// MS is the delay to the router, for the local network, which has no sites;
	// -1 on failure.
	MS int
}

// millis is a delay in whole milliseconds; anything that answered took one.
func millis(seconds float64) int {
	return max(1, int(seconds*1000))
}

// samplesOf are the sites a group is measured with: those of all its destinations.
func samplesOf(id string, layout plan.Plan) []plan.Sample {
	var samples []plan.Sample
	presets := layout.Presets()
	for _, member := range layout.GroupOf(id) {
		for _, preset := range presets {
			if preset.ID == member {
				samples = append(samples, preset.Samples...)
			}
		}
	}
	return samples
}

// probeDraft measures a route that has not been applied: the gateway binary runs
// it on the side, from the host, leaving the guest's network as it is.
func (w *routingWindow) probeDraft(id string, rules map[string]plan.Rule) (reading, error) {
	w.mu.Lock()
	layout := w.body
	layout.Rules = rules
	samples := samplesOf(id, layout)
	if len(samples) == 0 || w.gateway == "" {
		w.mu.Unlock()
		return reading{}, nil
	}
	data, err := layout.Compile()
	w.mu.Unlock()
	if err != nil {
		return reading{}, err
	}
	urls := []string{}
	for _, sample := range samples {
		urls = append(urls, sample.URL)
	}
	results, err := w.fetchThrough(context.Background(), data, urls)
	if err != nil {
		return reading{}, err
	}
	var result reading
	for _, site := range results {
		ms := -1
		if site.Code > 0 {
			ms = millis(site.Seconds)
		}
		result.Sites = append(result.Sites, ms)
	}
	return result, nil
}

// probeApplied measures a rule as the guest sees it, through the applied route.
func (w *routingWindow) probeApplied(id string) reading {
	var result reading
	w.mu.Lock()
	samples := samplesOf(id, w.body)
	w.mu.Unlock()
	if len(samples) == 0 {
		return result
	}
	if !w.whileApplied(func() {
		// curl exits non-zero if any sample fails, so only the output counts.
		reply, err := guest.Exec(w.root, 16*time.Second, sampleCommand(samples)...)
		if err != nil {
			reply.Output = nil
		}
		result.Sites = parseSamples(string(reply.Output), len(samples))
	}) {
		return reading{}
	}
	return result
}

// sampleCommand visits every sample at once, each twice over one connection so
// that the second time, which parseSamples keeps, is a plain round trip. Any
// HTTP answer counts as reachable: these sites often refuse curl itself.
func sampleCommand(samples []plan.Sample) []string {
	script := ""
	for i, sample := range samples {
		script += fmt.Sprintf("/usr/bin/curl -q --noproxy '*' -4 -s -I --max-time 6 --write-out '%d %%{urlnum} %%{exitcode} %%{http_code} %%{time_total}\\n' "+
			"-o /dev/null -o /dev/null '%s' '%s' & ", i, sample.URL, sample.URL)
	}
	return []string{"/bin/sh", "-c", script + "wait"}
}

func parseSamples(output string, count int) []int {
	times := make([]int, count)
	for i := range times {
		times[i] = -1
	}
	for _, line := range strings.Split(output, "\n") {
		var index, visit, status, code int
		var seconds float64
		if _, err := fmt.Sscan(line, &index, &visit, &status, &code, &seconds); err == nil && index >= 0 && index < count && visit == 1 && status == 0 && code > 0 {
			times[index] = millis(seconds)
		}
	}
	return times
}

// configMatches reports whether hash is that of the saved configuration.
func configMatches(path, hash string) bool {
	data, err := os.ReadFile(path)
	return err == nil && hash != "" && profile.Hash(data) == hash
}

// whileApplied runs probe only while the gateway runs the saved configuration
// and reports whether that still held when probe returned.
func (w *routingWindow) whileApplied(probe func()) bool {
	status := filepath.Dir(w.config)
	before, err := profile.ReadStatus(status)
	if w.gateway == "" || err != nil || before.State == "blocked" || !configMatches(w.config, before.AppliedHash) {
		return false
	}
	probe()
	after, err := profile.ReadStatus(status)
	return err == nil && after.State == before.State && after.AppliedHash == before.AppliedHash && after.Instance == before.Instance &&
		after.Revision == before.Revision && configMatches(w.config, after.AppliedHash)
}
