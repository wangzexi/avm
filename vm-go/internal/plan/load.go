package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

func Load(path string) (Plan, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Plan{Nodes: []Node{}, Rules: map[string]Rule{}}, nil
	}
	if err != nil {
		return Plan{}, err
	}
	var config struct {
		Layout    *Plan            `json:"avm_layout"`
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Final string           `json:"final"`
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return Plan{}, errors.New("无法读取当前线路配置")
	}
	if config.Layout != nil {
		config.Layout.Destinations, err = normalizeDestinations(config.Layout.Destinations)
		if err != nil {
			return Plan{}, err
		}
		delete(config.Layout.Rules, "paseo")
		return *config.Layout, nil
	}
	p := Plan{Nodes: []Node{}, Rules: map[string]Rule{}}
	byTag := map[string]map[string]any{}
	ids := map[string]string{}
	for _, o := range config.Outbounds {
		tag, _ := o["tag"].(string)
		kind, _ := o["type"].(string)
		byTag[tag] = o
		if tag == "" || !importableProtocol(kind) {
			continue
		}
		n := Node{ID: fmt.Sprintf("n%d", len(p.Nodes)+1), Name: tag, Kind: kind, Dial: o}
		p.Nodes = append(p.Nodes, n)
		ids[tag] = n.ID
	}
	var makeChain func(string, int) []string
	makeChain = func(tag string, depth int) []string {
		if depth >= 4 || ids[tag] == "" {
			return nil
		}
		previous, _ := byTag[tag]["detour"].(string)
		if previous == "" {
			return []string{ids[tag]}
		}
		chain := makeChain(previous, depth+1)
		if len(chain) == 0 {
			return nil
		}
		return append(chain, ids[tag])
	}
	add := func(id, tag string) {
		rule := Rule{Mode: "manual"}
		if byTag[tag]["type"] == "urltest" {
			rule.Mode = "auto"
			members, _ := byTag[tag]["outbounds"].([]any)
			for _, member := range members {
				if name, ok := member.(string); ok {
					if chain := makeChain(name, 0); len(chain) > 0 {
						rule.Chains = append(rule.Chains, chain)
					}
				}
			}
		} else if chain := makeChain(tag, 0); len(chain) > 0 {
			rule.Chains = append(rule.Chains, chain)
		}
		p.Rules[id] = rule
	}
	for _, preset := range Presets {
		// Private addresses keep their own default, not the imported route.
		if preset.ID != LAN && preset.Follows == "" && !preset.Extra {
			add(preset.ID, config.Route.Final)
		}
	}
	for _, rule := range config.Route.Rules {
		tag, _ := rule["outbound"].(string)
		for _, field := range []string{"domain", "domain_suffix"} {
			values, _ := rule[field].([]any)
			for _, value := range values {
				switch value {
				case "anthropic.com", "claude.ai", "api.anthropic.com":
					add("claude", tag)
				}
			}
		}
	}
	return p, nil
}

func importableProtocol(kind string) bool {
	switch kind {
	case "socks", "http", "shadowsocks", "vmess", "vless", "anytls", "trojan", "hysteria2", "tuic":
		return true
	}
	return false
}

// Outdated reports a saved editor layout whose generated rules differ from
// what the current presets produce.
func (p Plan) Outdated(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var saved map[string]any
	if json.Unmarshal(data, &saved) != nil || saved["avm_layout"] == nil {
		return false
	}
	compiled, err := p.Compile()
	if err != nil {
		return false
	}
	var next map[string]any
	if json.Unmarshal(compiled, &next) != nil {
		return false
	}
	old, _ := json.Marshal([]any{saved["route"], saved["dns"], saved["avm_lan_route"]})
	new, _ := json.Marshal([]any{next["route"], next["dns"], next["avm_lan_route"]})
	return string(old) != string(new)
}
