//go:build darwin && arm64

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

// reading is what one route shows: where it comes out and how long its sites
// take.
type reading struct {
	exitAddress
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

func samplesOf(id string) []plan.Sample {
	for _, preset := range plan.Presets {
		if preset.ID == id {
			return preset.Samples
		}
	}
	return nil
}

// probeDraft measures a route that has not been applied: the gateway binary runs
// it on the side, from the host, leaving the guest's network as it is.
func (w *routingWindow) probeDraft(id string, rules map[string]plan.Rule) (reading, error) {
	target, ok := exitTarget(id, rules)
	if !ok || w.gateway == "" {
		return reading{}, nil
	}
	w.mu.Lock()
	layout := w.body
	layout.Rules = rules
	data, err := layout.Compile()
	w.mu.Unlock()
	if err != nil {
		return reading{}, err
	}
	urls := []string{target}
	for _, sample := range samplesOf(id) {
		urls = append(urls, sample.URL)
	}
	results, err := w.fetchThrough(data, urls)
	if err != nil {
		return reading{}, err
	}
	var result reading
	if results[0].Code == 200 {
		result.exitAddress = parseAddress(results[0].Body)
	}
	for _, site := range results[1:] {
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
	target, ok := exitTarget(id, w.body.Rules)
	w.mu.Unlock()
	if !ok {
		return result
	}
	samples := samplesOf(id)
	if !w.whileApplied(func() {
		// The address and the sites are asked for at once; neither needs the other.
		var lookup sync.WaitGroup
		lookup.Add(1)
		go func() {
			defer lookup.Done()
			reply, err := guest.Exec(w.root, 16*time.Second,
				"/usr/bin/curl", "-q", "--noproxy", "*", "-4", "-sSf", "--max-time", "8", target)
			if err == nil && reply.Status == 0 {
				result.exitAddress = parseAddress(string(reply.Output))
			}
		}()
		// curl exits non-zero if any sample fails, so only the output counts.
		reply, err := guest.Exec(w.root, 16*time.Second, sampleCommand(samples)...)
		if err != nil {
			reply.Output = nil
		}
		result.Sites = parseSamples(string(reply.Output), len(samples))
		lookup.Wait()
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
	data, err := profile.ReadConfig(path)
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
