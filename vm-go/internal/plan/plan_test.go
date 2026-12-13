package plan

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPlanRoutesUnmatchedAndEmptyAreBlocked(t *testing.T) {
	p := Plan{}
	b, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Allow bool `json:"avm_allow_host_direct"`
		Route struct {
			Final string
			Rules []struct {
				Outbound string
			}
		}
		DNS struct {
			Final          string
			DisableCache   bool `json:"disable_cache"`
			ReverseMapping bool `json:"reverse_mapping"`
			Rules          []struct {
				Action string
			}
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Allow || doc.Route.Final != Block || len(doc.Route.Rules) != 5 ||
		doc.Route.Rules[1].Outbound != Block || doc.Route.Rules[2].Outbound != Block || doc.Route.Rules[3].Outbound != Block || doc.Route.Rules[4].Outbound != Block || doc.DNS.Final != "plan-dns-block" || len(doc.DNS.Rules) != 3 {
		t.Fatalf("an empty plan has an unblocked path: %s", b)
	}
	if doc.DNS.DisableCache || !doc.DNS.ReverseMapping {
		t.Fatalf("plan must enable DNS caching and reverse mapping: %s", b)
	}
	for _, rule := range doc.DNS.Rules {
		if rule.Action != "reject" {
			t.Fatal("empty rule can make a DNS request")
		}
	}
}

func TestPlanBuildsParallelFullChainsAndExplicitHostRoute(t *testing.T) {
	nodes := []Node{
		{ID: "hk1", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}},
		{ID: "hk2", Dial: map[string]any{"type": "socks", "server": "192.0.2.2"}},
		{ID: "eu", Dial: map[string]any{"type": "socks", "server": "192.0.2.3"}},
	}
	p := Plan{Nodes: nodes, Rules: map[string]Rule{
		"claude": {Mode: "auto", Chains: [][]string{{"hk1", "eu"}, {"hk2", "eu"}}},
		"other":  {Mode: "manual", Chains: [][]string{{Direct}}},
	}}
	b, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Outbounds []map[string]any
	}
	if err := json.Unmarshal(b, &config); err != nil {
		t.Fatal(err)
	}
	tags := map[string]map[string]any{}
	for _, outbound := range config.Outbounds {
		tags[outbound["tag"].(string)] = outbound
	}
	member := tags["plan-auto-claude"]["outbounds"].([]any)
	if fmt.Sprint(member) != "[plan-claude-1-2 plan-claude-2-2]" ||
		tags["plan-claude-1-2"]["detour"] != "plan-claude-1-1" ||
		tags["plan-claude-2-2"]["detour"] != "plan-claude-2-1" ||
		tags[Direct]["type"] != "direct" {
		t.Fatalf("unexpected branch wiring: %v", tags)
	}
	p.Rules["claude"] = Rule{Mode: "auto", Chains: [][]string{{Direct}, {"hk1"}}}
	if _, err := p.Compile(); err == nil {
		t.Fatal("direct accepted as a failover route")
	}
	p.Rules["claude"] = Rule{Mode: "manual", Chains: [][]string{{"hk1", Direct}}}
	if _, err := p.Compile(); err == nil {
		t.Fatal("direct accepted as a chain hop")
	}
}

func TestPlanImportsBase64SubscriptionWithoutChangingTLSName(t *testing.T) {
	input := "vless://12345678-1234-4234-9234-123456789012@edge.example:443?type=tcp&security=reality&pbk=test&fp=chrome&sni=tls.example#HK\n" +
		"vless://12345678-1234-4234-9234-123456789012@edge.example:443?type=ws#unsupported"
	result, skipped := ParseSubscription(context.Background(), base64.StdEncoding.EncodeToString([]byte(input)),
		func(_ context.Context, host string) (string, error) {
			if host != "edge.example" {
				t.Fatalf("resolved TLS name instead of endpoint: %s", host)
			}
			return "192.0.2.1", nil
		})
	if len(result) != 1 || skipped != 1 || result[0].Name != "HK" ||
		result[0].Dial["server"] != "192.0.2.1" || result[0].Dial["tls"].(map[string]any)["server_name"] != "tls.example" {
		t.Fatalf("import: %v, skipped %d", result, skipped)
	}
}

func TestPlanKeepsDefaultRouteAndDropsLegacyPaseoPreset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "singbox.json")
	config := []byte(`{
		"outbounds":[{"type":"socks","tag":"regular","server":"192.0.2.1"},
		             {"type":"socks","tag":"anthropic","server":"192.0.2.2"}],
		"route":{"final":"regular","rules":[{"domain_suffix":["anthropic.com"],"outbound":"anthropic"},
			{"domain":["relay.paseo.sh"],"outbound":"anthropic"}]}
	}`)
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"claude": "n2", "other": "n1"} {
		chains := loaded.Rules[id].Chains
		if len(chains) != 1 || len(chains[0]) != 1 || chains[0][0] != want {
			t.Errorf("rule %s imported as %v, wanted %s", id, chains, want)
		}
	}
	if _, exists := loaded.Rules["paseo"]; exists {
		t.Fatal("the legacy Paseo rule should use the default route")
	}
}

func TestPackagedGatewayAcceptsCompiledPlan(t *testing.T) {
	gateway := os.Getenv("AVM_TEST_GATEWAY")
	if gateway == "" {
		t.Skip("set AVM_TEST_GATEWAY to the packaged gateway")
	}
	configurations := []Plan{
		{},
		{Rules: map[string]Rule{"other": {Mode: "manual", Chains: [][]string{{Direct}}}}},
	}
	if path := os.Getenv("AVM_TEST_PLAN_PROFILE"); path != "" {
		p, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		configurations = append(configurations, p)
	}
	for i, p := range configurations {
		b, err := p.Compile()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "singbox.json")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command(gateway, "check", path).CombinedOutput(); err != nil {
			if i < 2 {
				t.Fatalf("the packaged gateway rejected synthetic plan %d: %v\n%s", i, err, output)
			}
			t.Fatalf("the packaged gateway rejected plan %d: %v", i, err)
		}
	}
}

func TestPlanStagesExpandToWholePathsAndConvertOldChains(t *testing.T) {
	nodes := []Node{
		{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}},
		{ID: "b", Dial: map[string]any{"type": "socks", "server": "192.0.2.2"}},
		{ID: "s1", Dial: map[string]any{"type": "socks", "server": "192.0.2.3", "tag": "x"}},
		{ID: "s2", Dial: map[string]any{"type": "socks", "server": "192.0.2.3", "tag": "y"}},
	}
	known := map[string]Node{}
	for _, n := range nodes {
		known[n.ID] = n
	}
	old := Rule{Mode: "auto", Chains: [][]string{{"a", "s1"}, {"b", "s2"}}}
	if got := fmt.Sprint(old.Hops(known)); got != "[[a b] [s1]]" {
		t.Fatalf("converted to %s", got)
	}
	var out []map[string]any
	target, err := compileRule("claude", Rule{Stages: [][]string{{"a", "b"}, {"s1"}}}, known, &out)
	if err != nil || target != "plan-auto-claude" || len(out) != 5 || out[3]["detour"] != "plan-claude-2-1" {
		t.Fatalf("%s %v %v", target, err, out)
	}
	many := []string{"a", "b", "s1"}
	if _, err := compileRule("x", Rule{Stages: [][]string{many, many, many}}, known, &out); err == nil {
		t.Fatal("unbounded combinations accepted")
	}
}

func TestPlanDisabledRuleBlocksWithoutFallingThrough(t *testing.T) {
	host := [][]string{{Direct}}
	p := Plan{Rules: map[string]Rule{
		"cn":    {Disabled: true, Stages: host},
		"other": {Stages: host},
	}}
	b, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route struct {
			Final string
			Rules []map[string]any
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, rule := range doc.Route.Rules {
		if sets, _ := rule["rule_set"].([]any); len(sets) > 0 && (sets[0] == "avm-geosite-cn" || sets[0] == "avm-geoip-cn") {
			matched++
			if rule["outbound"] != Block {
				t.Fatalf("a disabled rule is not blocked: %v", rule)
			}
		}
	}
	if matched != 2 || doc.Route.Final != Direct {
		t.Fatalf("unexpected routes: %s", b)
	}
}

func TestPlanLANDefaultsToHostAndCanBeBlockedOrProxied(t *testing.T) {
	nodes := []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}}}
	route := func(rules map[string]Rule) string {
		t.Helper()
		b, err := Plan{Nodes: nodes, Rules: rules}.Compile()
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			LAN string `json:"avm_lan_route"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.LAN
	}
	if got := route(nil); got != HostLAN {
		t.Fatalf("an untouched LAN rule goes to %q", got)
	}
	// Switched off, or emptied by removing its node, it blocks.
	if route(map[string]Rule{LAN: {Disabled: true, Stages: [][]string{{Direct}}}}) != "" || route(map[string]Rule{LAN: {}}) != "" {
		t.Fatal("private addresses are open although the rule is off")
	}
	if got := route(map[string]Rule{LAN: {Stages: [][]string{{"a"}}}}); got != "plan-lan-1-1" {
		t.Fatalf("a proxied LAN rule goes to %q", got)
	}
}
