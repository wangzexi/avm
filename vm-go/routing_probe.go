//go:build darwin && arm64

package main

import (
	"context"
	"os"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

// reading is how long the sites of one route take.
type reading struct {
	// Sites holds one delay per sample of the rule, -1 where unreachable.
	Sites []int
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

// configMatches reports whether hash is that of the saved configuration.
func configMatches(path, hash string) bool {
	data, err := os.ReadFile(path)
	return err == nil && hash != "" && profile.Hash(data) == hash
}
