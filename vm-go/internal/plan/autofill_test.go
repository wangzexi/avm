package plan

import (
	"slices"
	"strings"
	"testing"
)

// fakeNodes takes IDs of the form "<country>-<anything>" and returns the nodes
// with where each leaves from. An ID starting with "-" did not answer.
func fakeNodes(ids ...string) ([]Node, map[string]string) {
	var nodes []Node
	exits := map[string]string{}
	for _, id := range ids {
		nodes = append(nodes, Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1080}})
		if country, _, _ := strings.Cut(id, "-"); country != "" {
			exits[id] = country
		}
	}
	return nodes, exits
}

func TestAutoFillPicksOneCountryForEachRoute(t *testing.T) {
	for _, c := range []struct {
		nodes, ai, other []string
	}{
		{[]string{"US-1", "SG-1", "HK-1", "SG-2", "HK-2", "JP-1"}, []string{"SG-1", "SG-2"}, []string{"HK-1", "HK-2"}},
		{[]string{"US-1", "JP-1", "TW-1", "JP-2"}, []string{"JP-1", "JP-2"}, []string{"TW-1"}},
		{[]string{"US-1", "US-2", "US-3", "US-4"}, []string{"US-1", "US-2"}, []string{"US-1", "US-2"}},
		{[]string{"FR-1", "NL-1", "FR-2"}, []string{"FR-1", "FR-2"}, []string{"FR-1", "FR-2"}},
		// Nodes that did not answer are never used.
		{[]string{"-dead", "US-1"}, []string{"US-1"}, []string{"US-1"}},
		// AI traffic stays blocked rather than leave from where it is refused.
		{[]string{"HK-1", "CN-1"}, nil, []string{"HK-1"}},
	} {
		nodes, exits := fakeNodes(c.nodes...)
		p := Plan{Nodes: nodes}
		if !p.AutoFill(nil, exits) {
			t.Fatalf("%v: nothing filled", c.nodes)
		}
		for id, want := range map[string][]string{"claude": c.ai, "other": c.other} {
			var got []string
			if stages := p.Rules[id].Stages; len(stages) == 1 {
				got = stages[0]
			}
			if !slices.Equal(got, want) {
				t.Errorf("%v: %s route %v, want %v", c.nodes, id, got, want)
			}
		}
		for _, id := range []string{"cn", p.LeadOf(LAN)} {
			if got := p.Rules[id].Stages; len(got) != 1 || !slices.Equal(got[0], []string{Direct}) {
				t.Errorf("%s route %v", id, got)
			}
		}
		if _, err := p.Compile(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAutoFillNeedsANodeThatAnswers(t *testing.T) {
	nodes, exits := fakeNodes("-a", "-b")
	p := Plan{Nodes: nodes}
	if p.AutoFill(nil, exits) {
		t.Errorf("routed through nodes that do not answer: %v", p.Rules)
	}
}

func TestAutoFillLeavesChosenRoutesAlone(t *testing.T) {
	nodes, exits := fakeNodes("US-1", "JP-1")
	chosen := map[string]Rule{"claude": {Stages: [][]string{{"JP-1"}}}}
	saved := Plan{Nodes: nodes, Rules: chosen}
	if saved.AutoFill(nil, exits) {
		t.Error("replaced a saved route")
	}
	draft := Plan{Nodes: nodes}
	if draft.AutoFill(chosen, exits) {
		t.Error("replaced a route being edited")
	}
	off := Plan{Nodes: nodes, Rules: map[string]Rule{"other": {Disabled: true}}}
	if off.AutoFill(nil, exits) {
		t.Error("turned a switched-off rule back on")
	}
	// A direct route the user turned off stays off.
	noDirect := Plan{Nodes: nodes, Rules: map[string]Rule{"cn": {Disabled: true}}}
	if !noDirect.AutoFill(nil, exits) || !noDirect.Rules["cn"].Disabled {
		t.Errorf("domestic rule %v", noDirect.Rules["cn"])
	}
}

func TestAutoFillPreservesSavedBlocksOnAddAndRefresh(t *testing.T) {
	const link = "https://sub.example/a"
	for _, refresh := range []bool{false, true} {
		p := Plan{Rules: map[string]Rule{"cn": {}, LAN: {}}}
		node := Node{Name: "JP", Kind: "trojan"}
		if refresh {
			p.Merge(link, []Node{node})
			p.Merge(link, []Node{node})
		} else {
			p.Add([]Node{node})
		}
		if !p.AutoFill(nil, map[string]string{p.Nodes[0].ID: "JP"}) {
			t.Fatal("absent routes were not seeded")
		}
		for _, id := range []string{"cn", p.LeadOf(LAN)} {
			if rule, ok := p.Rules[id]; !ok || len(rule.Stages) != 0 {
				t.Fatalf("refresh=%v: %s rule %+v", refresh, id, rule)
			}
		}
	}
	p := Plan{Nodes: []Node{{ID: "jp"}}, Rules: map[string]Rule{"other": {}}}
	if p.AutoFill(nil, map[string]string{"jp": "JP"}) {
		t.Fatal("replaced a deliberate block")
	}
}

func TestIsDefault(t *testing.T) {
	nodes, exits := fakeNodes("JP-1", "JP-2", "HK-1")
	p := Plan{Nodes: nodes}
	if p.IsDefault(exits) || !p.AutoFill(nil, exits) || !p.IsDefault(exits) {
		t.Fatalf("only the filled layout is the default: %v", p.Rules)
	}
	slices.Reverse(p.Rules["claude"].Stages[0])
	if !p.IsDefault(exits) {
		t.Error("the order within a hop does not matter")
	}
	if p.IsDefault(nil) {
		t.Error("nothing to compare with when no node answers")
	}
	p.Rules["other"] = Rule{Stages: [][]string{{"JP-1"}}}
	if p.IsDefault(exits) {
		t.Error("a changed route is not the default")
	}
}
