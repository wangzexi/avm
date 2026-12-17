package plan

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

func (p Plan) Compile() ([]byte, error) {
	destinations, err := normalizeDestinations(p.Destinations)
	if err != nil {
		return nil, err
	}
	p.Destinations = destinations
	nodes := make(map[string]Node, len(p.Nodes))
	for _, n := range p.Nodes {
		if n.ID == "" || n.ID == Direct || n.Dial == nil {
			return nil, errors.New("节点库中存在无效节点")
		}
		if _, dup := nodes[n.ID]; dup {
			return nil, errors.New("节点库中存在重复节点")
		}
		nodes[n.ID] = n
	}
	outbounds := []map[string]any{}
	routes := []map[string]any{{"action": "sniff", "sniffer": []string{"tls", "http"}}}
	dnsServers := []map[string]any{{"type": "tcp", "tag": "plan-dns-block", "server": "1.1.1.1", "detour": Block}}
	dnsRules := []map[string]any{}
	final, dnsFinal := Block, "plan-dns-block"
	direct, lan := false, ""
	groups, err := p.Layout()
	if err != nil {
		return nil, err
	}
	targets, resolvers := map[string]string{}, map[string]string{}
	for _, group := range groups {
		rule := group.effectiveRule()
		target := Block
		if !rule.Disabled {
			target, err = compileRule(group.Lead, rule, nodes, &outbounds)
			if err != nil {
				return nil, fmt.Errorf("%s：%w", p.GroupName(group.Modules), err)
			}
		}
		targets[group.Lead] = target
		// Private addresses are routed by the gateway itself; a group of nothing
		// else needs neither a resolver nor the host's direct outbound.
		if len(group.Modules) == 1 && group.Lead == LAN {
			continue
		}
		direct = direct || target == Direct
		resolver := "plan-dns-block"
		if target != Block {
			resolver = "plan-dns-" + group.Lead
			// A domestic exit gets nearby CDN answers only from a domestic resolver.
			server := "1.1.1.1"
			if slices.Contains(group.Modules, "cn") && target == Direct {
				server = "223.5.5.5"
			}
			dnsServers = append(dnsServers, map[string]any{
				"type": "https", "tag": resolver, "server": server, "path": "/dns-query", "detour": target,
			})
		}
		resolvers[group.Lead] = resolver
	}
	lead := map[string]string{}
	for _, group := range groups {
		for _, id := range group.Modules {
			lead[id] = group.Lead
		}
	}
	for _, preset := range p.compileOrder(groups) {
		target, resolver := targets[lead[preset.ID]], resolvers[lead[preset.ID]]
		if preset.ID == LAN {
			// The gateway writes the private-address route itself; the layout
			// only names where it goes.
			switch target {
			case Block:
			case Direct:
				lan = HostLAN
			default:
				lan = target
			}
			continue
		}
		if preset.ID == "other" {
			final, dnsFinal = target, resolver
			continue
		}
		if preset.Network != "" {
			// DNS follows the names a query asks for; this preset has none.
			routes = append(routes, map[string]any{"action": "route", "outbound": target, "network": preset.Network})
			continue
		}
		match := func(action, key, value string) []map[string]any {
			var matches []map[string]any
			add := func() map[string]any {
				m := map[string]any{"action": action}
				if key != "" {
					m[key] = value
				}
				matches = append(matches, m)
				return m
			}
			if len(preset.Suffix) > 0 || len(preset.Exact) > 0 {
				m := add()
				if len(preset.Suffix) > 0 {
					m["domain_suffix"] = preset.Suffix
				}
				if len(preset.Exact) > 0 {
					m["domain"] = preset.Exact
				}
			}
			if preset.Sites != "" {
				add()["rule_set"] = []string{preset.Sites}
			}
			return matches
		}
		routes = append(routes, match("route", "outbound", target)...)
		if len(preset.CIDR) > 0 {
			routes = append(routes, map[string]any{"action": "route", "outbound": target, "ip_cidr": preset.CIDR})
		}
		if preset.Addresses != "" {
			routes = append(routes, map[string]any{"action": "route", "outbound": target, "rule_set": []string{preset.Addresses}})
		}
		if target == Block {
			dnsRules = append(dnsRules, match("reject", "", "")...)
		} else {
			dnsRules = append(dnsRules, match("route", "server", resolver)...)
		}
	}
	if err := p.checkLocalNetworkOverlap(lead, lan); err != nil {
		return nil, err
	}
	if direct {
		outbounds = append(outbounds, map[string]any{"type": "direct", "tag": Direct})
	}
	document := map[string]any{
		"avm_layout": p, "avm_allow_host_direct": direct, "outbounds": outbounds,
		"route": map[string]any{"rules": routes, "final": final},
		"dns":   map[string]any{"servers": dnsServers, "rules": dnsRules, "final": dnsFinal, "strategy": "ipv4_only", "reverse_mapping": true},
	}
	if lan != "" {
		document["avm_lan_route"] = lan
	}
	return json.MarshalIndent(document, "", "  ")
}

// compileOrder 以页面顺序为基础。首条匹配的规则生效，因此有重叠的站点列表先匹配较窄的一方，
// 协议目的地放在站点规则之后，让站点的 UDP 流量也走该站点的线路。
func (p Plan) compileOrder(groups []Group) []Preset {
	presets := p.Presets()
	var order []Preset
	for _, group := range groups {
		for _, id := range group.Modules {
			order = append(order, presets[presetIndex(presets, id)])
		}
	}
	for moved := true; moved; {
		moved = false
		for i, preset := range order {
			for _, before := range preset.After {
				if at := slices.IndexFunc(order, func(o Preset) bool { return o.ID == before }); at > i {
					order = slices.Insert(slices.Delete(order, i, i+1), at, preset)
					moved = true
					break
				}
			}
			if moved {
				break
			}
		}
	}
	slices.SortStableFunc(order, func(a, b Preset) int {
		return cmp.Compare(boolInt(a.Network != ""), boolInt(b.Network != ""))
	})
	return order
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

const maxPlanPaths = 16

// Hops 优先使用各跳的候选节点。只有缺少各跳配置时才读取旧 Chains，
// 手选取选中的线路，自动按跳合并候选节点。
func (r Rule) Hops(nodes map[string]Node) [][]string {
	if len(r.Stages) > 0 {
		return r.Stages
	}
	chains := r.Chains
	if r.Mode != "auto" {
		chains = nil
		if r.Selected >= 0 && r.Selected < len(r.Chains) {
			chains = r.Chains[r.Selected : r.Selected+1]
		}
	}
	var result [][]string
	seen := []map[string]bool{}
	for _, chain := range chains {
		for i, id := range chain {
			if i == len(result) {
				result = append(result, nil)
				seen = append(seen, map[string]bool{})
			}
			// Imported configurations repeat one server under several tags.
			key := id
			if n, ok := nodes[id]; ok {
				dial := map[string]any{}
				for k, v := range n.Dial {
					if k != "tag" && k != "detour" {
						dial[k] = v
					}
				}
				raw, _ := json.Marshal(dial)
				key = string(raw)
			}
			if !seen[i][key] {
				seen[i][key] = true
				result[i] = append(result[i], id)
			}
		}
	}
	return result
}

// paths expands the hops into complete paths, in the order their outbounds are
// numbered, and reports how many hops each has.
func (r Rule) paths(nodes map[string]Node) ([][]string, int, error) {
	paths := [][]string{{}}
	hops := 0
	for _, stage := range r.Hops(nodes) {
		if len(stage) == 0 {
			continue
		}
		hops++
		for _, nodeID := range stage {
			if nodeID == Direct {
				continue
			}
			if _, ok := nodes[nodeID]; !ok {
				return nil, 0, errors.New("线路含有不存在的节点")
			}
		}
		if len(paths)*len(stage) > maxPlanPaths {
			return nil, 0, fmt.Errorf("节点组合超过 %d 条，请减少某一跳的节点", maxPlanPaths)
		}
		next := make([][]string, 0, len(paths)*len(stage))
		for _, path := range paths {
			for _, nodeID := range stage {
				next = append(next, append(append([]string{}, path...), nodeID))
			}
		}
		paths = next
	}
	return paths, hops, nil
}

// compileRule uses complete paths so that the automatic choice measures end to
// end rather than each hop alone.
func compileRule(id string, rule Rule, nodes map[string]Node, out *[]map[string]any) (string, error) {
	paths, hops, err := rule.paths(nodes)
	if err != nil {
		return "", err
	}
	if hops == 0 {
		return Block, nil
	}
	if hops > 4 {
		return "", errors.New("最多四跳")
	}
	for _, path := range paths {
		for _, nodeID := range path {
			if nodeID == Direct && (hops != 1 || len(paths) != 1) {
				return "", errors.New("直连只能单独使用")
			}
		}
	}
	if paths[0][0] == Direct {
		return Direct, nil
	}
	tags := make([]string, 0, len(paths))
	for i, path := range paths {
		prev := ""
		for j, nodeID := range path {
			n := nodes[nodeID]
			tag := fmt.Sprintf("plan-%s-%d-%d", id, i+1, j+1)
			o := make(map[string]any, len(n.Dial)+2)
			for k, v := range n.Dial {
				if k != "tag" && k != "detour" {
					o[k] = v
				}
			}
			o["tag"] = tag
			if prev != "" {
				o["detour"] = prev
			}
			*out = append(*out, o)
			prev = tag
		}
		tags = append(tags, prev)
	}
	if len(tags) == 1 {
		return tags[0], nil
	}
	tag := "plan-auto-" + id
	// The tolerance keeps the exit address from changing on small latency noise.
	*out = append(*out, map[string]any{"type": "urltest", "tag": tag, "outbounds": tags, "url": "https://1.1.1.1/cdn-cgi/trace", "interval": "45s", "tolerance": 150, "interrupt_exist_connections": true})
	return tag, nil
}
