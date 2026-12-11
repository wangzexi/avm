package plan

import (
	"maps"
	"slices"
)

var (
	// In order of preference. AI wants where its services are most reliably
	// offered; the rest wants what is closest to China.
	forAI     = []string{"SG", "JP", "US", "TW", "KR", "GB", "DE", "CA", "AU"}
	forOthers = []string{"HK", "TW", "JP", "SG", "KR", "US", "GB", "DE", "CA", "AU"}
	// AI services refuse these.
	refusedByAI = []string{"HK", "CN", "MO", "RU", "BY", "IR", "KP"}
)

// Enough that one failing node does not matter, few enough to remove by hand.
const autoFillNodes = 3

// AutoFill routes a layout whose AI and other traffic nobody has set up yet,
// so that adding a subscription is enough to get online. exits maps a node to
// the country it was seen to leave from; nodes without one did not answer and
// are not used. drafts are the rules on screen that have not been applied.
// Rules already set are left alone, and it reports whether it filled anything.
func (p *Plan) AutoFill(drafts map[string]Rule, exits map[string]string) bool {
	rules := map[string]Rule{}
	maps.Copy(rules, p.Rules)
	maps.Copy(rules, drafts)
	known := map[string]Node{}
	for _, n := range p.Nodes {
		known[n.ID] = n
	}
	set := func(id string) bool {
		r := rules[id]
		return r.Disabled || len(r.Hops(known)) > 0
	}
	if set("claude") || set("other") {
		return false
	}
	var reachable []Node
	for _, n := range p.Nodes {
		if !n.Missing && exits[n.ID] != "" {
			reachable = append(reachable, n)
		}
	}
	if len(reachable) == 0 {
		return false
	}
	// One hop holding several nodes lets the gateway use the fastest. They are
	// all in one country, so that switching between them does not move the
	// user around the world.
	in := func(country string) []string {
		var ids []string
		for _, n := range reachable {
			if exits[n.ID] == country && len(ids) < autoFillNodes {
				ids = append(ids, n.ID)
			}
		}
		return ids
	}
	best := func(preferred, refused []string) []string {
		for _, country := range preferred {
			if ids := in(country); len(ids) > 0 {
				return ids
			}
		}
		for _, n := range reachable {
			if !slices.Contains(refused, exits[n.ID]) {
				return in(exits[n.ID])
			}
		}
		return nil
	}
	// With nowhere suitable to go, AI traffic stays blocked.
	if ai := best(forAI, refusedByAI); len(ai) > 0 {
		rules["claude"] = Rule{Stages: [][]string{ai}}
	}
	rules["other"] = Rule{Stages: [][]string{best(forOthers, nil)}}
	for _, id := range []string{"cn", LAN} {
		if !set(id) {
			rules[id] = Rule{Stages: [][]string{{Direct}}}
		}
	}
	p.Rules = rules
	return true
}
