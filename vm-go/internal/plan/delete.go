package plan

import (
	"fmt"
	"slices"
	"time"
)

// ManualSource marks the nodes the user added one by one.
const ManualSource = "manual"

// Delete removes the nodes gone picks and takes them out of the routes. A hop
// left without a node empties the whole route, which then blocks: leaving out
// only that hop would send the traffic out from somewhere else. It returns how
// many nodes went and the names of the rules left without a route, judged with
// drafts, the rules on screen, over the saved ones.
func (p *Plan) Delete(gone func(Node) bool, drafts map[string]Rule) (removed int, blocked []string) {
	known := map[string]Node{}
	dead := map[string]bool{}
	for _, n := range p.Nodes {
		known[n.ID] = n
		if gone(n) {
			dead[n.ID] = true
		}
	}
	// prune reports the hops without the dead nodes, and whether any was there.
	prune := func(rule Rule) (stages [][]string, touched bool) {
		for _, hop := range rule.Hops(known) {
			kept := slices.DeleteFunc(slices.Clone(hop), func(id string) bool { return dead[id] })
			touched = touched || len(kept) < len(hop)
			stages = append(stages, kept)
		}
		if slices.ContainsFunc(stages, func(hop []string) bool { return len(hop) == 0 }) {
			stages = [][]string{}
		}
		return stages, touched
	}
	// The drafts hold the layout on screen, groups included.
	shown := *p
	shown.Rules = p.Rules
	if drafts != nil {
		shown.Rules = drafts
	}
	if groups, err := shown.Layout(); err == nil {
		for _, group := range groups {
			if stages, touched := prune(group.Rule); touched && len(stages) == 0 && !group.Rule.Disabled {
				blocked = append(blocked, shown.GroupName(group.Modules))
			}
		}
	}
	for id, rule := range p.Rules {
		if stages, touched := prune(rule); touched {
			// 缺一跳时整条线路阻断，避免空 Stages 又启用旧线路。
			rule.Stages = stages
			rule.Chains = nil
			p.Rules[id] = rule
		}
	}
	p.Nodes = slices.DeleteFunc(p.Nodes, func(n Node) bool { return dead[n.ID] })
	return len(dead), blocked
}

// Add appends nodes of the user's own, as far as there is room.
func (p *Plan) Add(nodes []Node) (added int) {
	stamp := time.Now().UnixNano()
	for i, n := range nodes {
		if len(p.Nodes) >= maxNodes {
			break
		}
		n.ID, n.Source = fmt.Sprintf("%s-%d-%d", ManualSource, stamp, i), ManualSource
		p.Nodes = append(p.Nodes, n)
		added++
	}
	return added
}
