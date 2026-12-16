package plan

import (
	"slices"
	"testing"
)

func TestFollowNamesTheRuleAndNodes(t *testing.T) {
	node := func(id string) Node {
		return Node{ID: id, Name: id, Kind: "socks", Dial: map[string]any{"type": "socks"}}
	}
	p := Plan{Nodes: []Node{node("a"), node("b"), node("c")}, Rules: map[string]Rule{
		"claude": {Stages: [][]string{{"a", "b"}, {"c"}}},
		"other":  {Stages: [][]string{{"a"}}},
	}}
	for _, test := range []struct {
		routed              bool
		matched, tag, where string
		want                Journey
	}{
		{true, "rule_set=avm-geosite-anthropic => route(plan-auto-claude)", "plan-claude-2-2", "", Journey{Rule: "claude", Path: []string{"b", "c"}}},
		{true, "domain_suffix=[claude.ai claude.com] => route(plan-auto-claude)", "plan-claude-1-2", "", Journey{Rule: "claude", Path: []string{"a", "c"}}},
		{true, "", "plan-other-1-1", "", Journey{Rule: "other", Path: []string{"a"}}},
		{true, "rule_set=avm-geoip-cn => route(avm-host-direct)", Direct, "", Journey{Rule: "cn", Path: []string{Direct}}},
		{true, "ip_cidr=[10.0.0.0/8 172.16.0.0/12] => route(avm-host-lan)", "avm-host-lan", "192.168.1.1", Journey{Rule: "cn", Path: []string{Direct}}},
		{true, "rule_set=avm-geosite-cn => route(avm-block)", Block, "", Journey{Rule: "cn", Blocked: true}},
		{false, "", "", "192.168.1.1", Journey{Rule: "cn", Blocked: true}},
		{false, "", "", "127.0.0.1", Journey{Blocked: true}},
	} {
		got := p.Follow(test.routed, test.matched, test.tag, test.where)
		if got.Rule != test.want.Rule || got.Blocked != test.want.Blocked || !slices.Equal(got.Path, test.want.Path) {
			t.Errorf("%q %q: got %+v, want %+v", test.matched, test.tag, got, test.want)
		}
	}
}
