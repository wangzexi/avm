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
const autoFillNodes = 2

// AutoFill routes a layout whose AI and other traffic nobody has set up yet,
// so that adding a subscription is enough to get online. exits maps a node to
// the country it was seen to leave from; nodes without one did not answer and
// are not used. drafts are the rules on screen that have not been applied.
// Rules already set are left alone, and it reports whether it filled anything.
func (p *Plan) AutoFill(drafts map[string]Rule, exits map[string]string) bool {
	rules := map[string]Rule{}
	maps.Copy(rules, p.Rules)
	maps.Copy(rules, drafts)
	// The AI route belongs to whichever group holds Claude.
	layout := Plan{Rules: rules, Destinations: p.Destinations}
	aiLead := layout.LeadOf("claude")
	if _, ai := rules[aiLead]; ai {
		return false
	}
	if _, other := rules["other"]; other {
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
		rules[aiLead] = Rule{Stages: [][]string{ai}}
	}
	rules["other"] = Rule{Stages: [][]string{best(forOthers, nil)}}
	for _, id := range []string{"cn", LAN} {
		if _, saved := rules[id]; !saved && layout.LeadOf(id) == id {
			rules[id] = Rule{Stages: [][]string{{Direct}}}
		}
	}
	p.Rules = rules
	return true
}

// IsDefault reports that restoring the default would change nothing on the
// page. Without a node that answers there is no default to compare with.
func (p Plan) IsDefault(exits map[string]string) bool {
	trial := Plan{Nodes: p.Nodes}
	if !trial.AutoFill(nil, exits) {
		return false
	}
	want, err := trial.Layout()
	got, gotErr := p.Layout()
	return err == nil && gotErr == nil && slices.EqualFunc(want, got, sameRow)
}

// The nodes of a hop are picked from by speed, so their order says nothing.
func sameRow(want, got Group) bool {
	same := func(a, b []string) bool {
		a, b = slices.Clone(a), slices.Clone(b)
		slices.Sort(a)
		slices.Sort(b)
		return slices.Equal(a, b)
	}
	return !got.Rule.Disabled && len(got.Rule.Chains) == 0 && same(want.Modules, got.Modules) &&
		slices.EqualFunc(want.Rule.Stages, got.Rule.Stages, same)
}
