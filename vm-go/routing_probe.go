//go:build darwin && arm64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

type reading struct {
	// MS is 0 when there is nothing to measure yet and -1 on failure.
	MS  int
	IP  string
	Loc string
	// Sites holds one time per sample of the rule, -1 where unreachable.
	Sites []int
}

// exitTargets answer with the address they see, one per measurable rule.
var exitTargets = map[string]string{
	"claude": "https://claude.ai/cdn-cgi/trace",
	"cn":     "https://ip.3322.net/",
	"other":  "https://www.cloudflare.com/cdn-cgi/trace",
}

func samplesOf(id string) []plan.Sample {
	for _, preset := range plan.Presets {
		if preset.ID == id {
			return preset.Samples
		}
	}
	return nil
}

// try measures a layout that has not been applied: the gateway binary runs it
// on the side, from the host, leaving the guest's network as it is.
func (w *routingWindow) try(id string, rules map[string]plan.Rule) (reading, error) {
	target, ok := exitTargets[id]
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
	result := reading{MS: -1}
	if results[0].Code == 200 {
		result = parseReading(fmt.Sprintf("%s\n%f", results[0].Body, results[0].Seconds))
	}
	for _, site := range results[1:] {
		ms := -1
		if site.Code > 0 {
			ms = max(1, int(site.Seconds*1000))
		}
		result.Sites = append(result.Sites, ms)
	}
	return result, nil
}

type fetched struct {
	Code    int     `json:"code"`
	Seconds float64 `json:"seconds"`
	Body    string  `json:"body"`
}

// trialFile saves a configuration for the gateway binary to try. It holds node
// credentials; CreateTemp makes it owner-only.
func (w *routingWindow) trialFile(config []byte) (path string, remove func(), err error) {
	file, err := os.CreateTemp(filepath.Dir(w.config), "trial-*.json")
	if err != nil {
		return "", nil, err
	}
	remove = func() { _ = os.Remove(file.Name()) }
	_, err = file.Write(config)
	if closing := file.Close(); err == nil {
		err = closing
	}
	if err != nil {
		remove()
		return "", nil, err
	}
	return file.Name(), remove, nil
}

// fetchThrough has the gateway binary fetch urls through the routes of a
// configuration that is not live.
func (w *routingWindow) fetchThrough(config []byte, urls []string) ([]fetched, error) {
	file, remove, err := w.trialFile(config)
	if err != nil {
		return nil, err
	}
	defer remove()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, w.gateway, append([]string{"measure", file}, urls...)...).Output()
	var results []fetched
	if err != nil || json.Unmarshal(output, &results) != nil || len(results) != len(urls) {
		return nil, errors.New("这条线路试测失败")
	}
	return results, nil
}

// measure asks, from the guest and through the rule's applied route,
// which address the destination sees and how long the request takes.
func (w *routingWindow) measure(id string) reading {
	var result reading
	target, ok := exitTargets[id]
	if !ok {
		return result
	}
	samples := samplesOf(id)
	if !w.whileApplied(func() {
		reply, err := guest.Exec(w.root, 16*time.Second,
			"/usr/bin/curl", "-q", "--noproxy", "*", "-4", "-sSf", "--max-time", "8",
			"--write-out", "\n%{time_total}", target)
		if err != nil || reply.Status != 0 {
			result.MS = -1
		} else {
			result = parseReading(string(reply.Output))
		}
		// curl exits non-zero if any sample fails, so only the output counts.
		reply, err = guest.Exec(w.root, 16*time.Second, sampleCommand(samples)...)
		if err != nil {
			reply.Output = nil
		}
		result.Sites = parseSamples(string(reply.Output), len(samples))
	}) {
		return reading{}
	}
	return result
}

// sampleCommand fetches every sample at once. Any HTTP answer counts as
// reachable: these sites often refuse curl itself.
func sampleCommand(samples []plan.Sample) []string {
	arguments := []string{"/usr/bin/curl", "-q", "--noproxy", "*", "-4", "-s", "--max-time", "8", "--parallel",
		"--write-out", "%{urlnum} %{http_code} %{time_total}\\n"}
	for _, sample := range samples {
		arguments = append(arguments, "-o", "/dev/null", sample.URL)
	}
	return arguments
}

func parseSamples(output string, count int) []int {
	times := make([]int, count)
	for i := range times {
		times[i] = -1
	}
	for _, line := range strings.Split(output, "\n") {
		var index, code int
		var seconds float64
		if _, err := fmt.Sscan(line, &index, &code, &seconds); err == nil && index >= 0 && index < count && code > 0 {
			times[index] = max(1, int(seconds*1000))
		}
	}
	return times
}

// parseReading accepts a Cloudflare trace or a bare address, followed by
// curl's total time on the last line.
func parseReading(output string) reading {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	seconds, err := strconv.ParseFloat(lines[len(lines)-1], 64)
	if err != nil {
		return reading{MS: -1}
	}
	result := reading{MS: max(1, int(seconds*1000))}
	for _, line := range lines[:len(lines)-1] {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "loc="); ok {
			if len(value) == 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] >= 'A' && value[1] <= 'Z' {
				result.Loc = value
			}
			continue
		}
		value := strings.TrimPrefix(line, "ip=")
		if address, err := netip.ParseAddr(value); err == nil {
			result.IP = address.String()
		}
	}
	return result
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
