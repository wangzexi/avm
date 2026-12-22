package plan

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// The sniff rule, then two routes for Claude (domains and its list), one each
	// for ChatGPT and Gemini, and two for China (sites and
	// addresses), and the UDP one. Each destination has its own route now, all of them blocked.
	if doc.Allow || doc.Route.Final != Block || len(doc.Route.Rules) != 8 ||
		doc.DNS.Final != "plan-dns-block" || len(doc.DNS.Rules) != 5 {
		t.Fatalf("an empty plan has an unblocked path: %s", b)
	}
	for _, rule := range doc.Route.Rules[1:] {
		if rule.Outbound != Block {
			t.Fatalf("an empty plan has an unblocked path: %s", b)
		}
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
		"vless://12345678-1234-4234-9234-123456789012@edge.example:443?type=grpc#unsupported\n" +
		"anytls://pw@edge.example:443?type=ws#unsupported\n" +
		"vless://12345678-1234-4234-9234-123456789012@edge.example:443?type=ws&security=tls&path=%2Fabc&host=web.example&sni=web.example#WS"
	result, skipped := ParseSubscription(context.Background(), base64.StdEncoding.EncodeToString([]byte(input)),
		func(_ context.Context, host string) (string, error) {
			if host != "edge.example" {
				t.Fatalf("resolved TLS name instead of endpoint: %s", host)
			}
			return "192.0.2.1", nil
		})
	if len(result) == 2 && result[1].Name == "WS" {
		ws, _ := result[1].Dial["transport"].(map[string]any)
		if ws["type"] != "ws" || ws["path"] != "/abc" || ws["headers"].(map[string]any)["Host"] != "web.example" {
			t.Fatalf("ws transport: %v", result[1].Dial)
		}
		result = result[:1]
	}
	if len(result) != 1 || skipped != 2 || result[0].Name != "HK" ||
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
	// By default the local network shares China's row, so it follows that
	// row's route and blocks while the row has none.
	if got := route(nil); got != "" {
		t.Fatalf("an unrouted LAN goes to %q", got)
	}
	if got := route(map[string]Rule{"cn": {Stages: [][]string{{Direct}}}}); got != HostLAN {
		t.Fatalf("LAN in a direct row goes to %q", got)
	}
	// Switched off, or emptied by removing its node, it blocks.
	if route(map[string]Rule{LAN: {Disabled: true, Stages: [][]string{{Direct}}}}) != "" || route(map[string]Rule{LAN: {}}) != "" {
		t.Fatal("private addresses are open although the rule is off")
	}
	if got := route(map[string]Rule{LAN: {Stages: [][]string{{"a"}}}}); got != "plan-lan-1-1" {
		t.Fatalf("a proxied LAN rule goes to %q", got)
	}
}

type compiledRoutes struct {
	Route struct {
		Final string
		Rules []struct {
			Outbound string
			RuleSet  []string `json:"rule_set"`
		}
	}
}

func compileRoutes(t *testing.T, p Plan) compiledRoutes {
	t.Helper()
	data, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var doc compiledRoutes
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// setOutbound is where the first route using the bundled list sends traffic.
func (c compiledRoutes) setOutbound(set string) (string, bool) {
	for _, rule := range c.Route.Rules {
		if len(rule.RuleSet) == 1 && rule.RuleSet[0] == set {
			return rule.Outbound, true
		}
	}
	return "", false
}

func (c compiledRoutes) position(set string) int {
	for i, rule := range c.Route.Rules {
		if len(rule.RuleSet) == 1 && rule.RuleSet[0] == set {
			return i
		}
	}
	return -1
}

func TestPlanGroupedAIDestinationsShareTheClaudeRoute(t *testing.T) {
	nodes := []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}}}
	merged := compileRoutes(t, Plan{Nodes: nodes, Rules: map[string]Rule{"claude": {Stages: [][]string{{"a"}}}}})
	for _, set := range []string{"avm-geosite-anthropic", "avm-geosite-openai", "avm-geosite-gemini"} {
		if got, found := merged.setOutbound(set); !found || got != "plan-claude-1-1" {
			t.Fatalf("%s goes to %q (found %v), want the claude route", set, got, found)
		}
	}
}

func TestPlanSplitGroupsGetTheirOwnRoute(t *testing.T) {
	nodes := []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}}}
	// Gemini has its own group with a direct route. ChatGPT has its own group
	// but no route, so it blocks rather than falling back to Claude's route.
	split := compileRoutes(t, Plan{Nodes: nodes, Rules: map[string]Rule{
		"claude": {Stages: [][]string{{"a"}}}, ChatGPT: {}, Gemini: {Stages: [][]string{{Direct}}},
		Grok: {Row: 1, Stages: [][]string{{Direct}}},
	}})
	want := map[string]string{
		"avm-geosite-anthropic": "plan-claude-1-1",
		"avm-geosite-openai":    Block,
		"avm-geosite-gemini":    Direct,
		"avm-geosite-xai":       Direct,
	}
	for set, outbound := range want {
		if got, found := split.setOutbound(set); !found || got != outbound {
			t.Fatalf("%s goes to %q (found %v), want %q", set, got, found, outbound)
		}
	}
}

func TestPlanCNAndLANInOneGroupShareARoute(t *testing.T) {
	nodes := []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}}}
	p := Plan{Nodes: nodes, Rules: map[string]Rule{"cn": {Members: []string{LAN}, Stages: [][]string{{"a"}}}}}
	if got := p.LeadOf(LAN); got != "cn" {
		t.Fatalf("LAN is grouped under %q, want cn", got)
	}
	routes := compileRoutes(t, p)
	for _, set := range []string{"avm-geosite-cn", "avm-geoip-cn"} {
		if got, found := routes.setOutbound(set); !found || got != "plan-cn-1-1" {
			t.Fatalf("%s goes to %q (found %v), want the cn group's route", set, got, found)
		}
	}
	data, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		LAN string `json:"avm_lan_route"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.LAN != "plan-cn-1-1" {
		t.Fatalf("private addresses go to %q, want the shared group route", doc.LAN)
	}
}

func TestFollowAttributesSplitOffSitesToTheirOwnRule(t *testing.T) {
	p := Plan{Rules: map[string]Rule{"claude": {}, ChatGPT: {}}}
	own := "match[rule_set=avm-geosite-openai]"
	if got := p.Follow(true, own, Block, "").Rule; got != ChatGPT {
		t.Fatalf("a ChatGPT match is reported as %q", got)
	}
	parent := "match[rule_set=avm-geosite-anthropic]"
	if got := p.Follow(true, parent, Block, "").Rule; got != "claude" {
		t.Fatalf("a match of the parent is reported as %q", got)
	}
	merged := Plan{Rules: map[string]Rule{"claude": {}}}
	if got := merged.Follow(true, parent, Block, "").Rule; got != "claude" {
		t.Fatalf("unsplit ChatGPT traffic is reported as %q", got)
	}
}

// A destination merged into another's group is reported as that group's lead,
// and the journey follows the lead's route.
func TestFollowReportsTheLeadOfAMergedGroup(t *testing.T) {
	nodes := []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}}}
	p := Plan{Nodes: nodes, Rules: map[string]Rule{"cn": {Members: []string{ChatGPT}, Stages: [][]string{{"a"}}}}}
	journey := p.Follow(true, "match[rule_set=avm-geosite-openai]", "plan-cn-1-1", "")
	if journey.Rule != "cn" || journey.Blocked || fmt.Sprint(journey.Path) != "[a]" {
		t.Fatalf("a ChatGPT match in the cn group is reported as %+v", journey)
	}
}

func TestDeleteAndUnsubscribeNameTheGroupsTheyBlock(t *testing.T) {
	// Delete edits the node list in place, so each case gets its own.
	nodes := func() []Node {
		return []Node{
			{ID: "a", Dial: map[string]any{"type": "socks", "server": "192.0.2.1"}},
			{ID: "b", Dial: map[string]any{"type": "socks", "server": "192.0.2.2"}},
		}
	}
	gone := func(n Node) bool { return n.ID == "a" }
	p := Plan{Nodes: nodes(), Rules: map[string]Rule{
		ChatGPT: {Stages: [][]string{{"a"}}},
		// Switched off, a group is not blocked by the removal.
		"cn":    {Disabled: true, Stages: [][]string{{"a"}}},
		"other": {Stages: [][]string{{"a"}}},
	}}
	removed, blocked := p.Delete(gone, nil)
	if removed != 1 || !slices.Equal(blocked, []string{"ChatGPT", "其他"}) || len(p.Nodes) != 1 || len(p.Rules[ChatGPT].Stages) != 0 {
		t.Fatalf("%d %v %+v", removed, blocked, p.Rules)
	}

	// The layout on screen decides, not the saved one.
	drafts := Plan{Nodes: nodes()}
	removed, blocked = drafts.Delete(gone, map[string]Rule{ChatGPT: {Stages: [][]string{{"a"}}}})
	if removed != 1 || !slices.Equal(blocked, []string{"ChatGPT"}) {
		t.Fatalf("drafts: %d %v", removed, blocked)
	}

	var sub Plan
	sub.Merge("https://c.example/s", []Node{{Name: "HK", Kind: "socks", Dial: map[string]any{"type": "socks", "server": "192.0.2.3"}}})
	sub.Rules = map[string]Rule{ChatGPT: {Stages: [][]string{{sub.Nodes[0].ID}}}}
	removed, blocked = sub.Unsubscribe(sub.Listed()[0].ID, nil)
	if removed != 1 || !slices.Equal(blocked, []string{"ChatGPT"}) {
		t.Fatalf("unsubscribe: %d %v", removed, blocked)
	}
}

func TestPlanUDPRowBlocksAndComesAfterTheSiteRules(t *testing.T) {
	// Placed in the first row, so a row-order bug would put it ahead of the sites.
	p := Plan{Rules: map[string]Rule{"udp": {Row: 1}, "other": {Stages: [][]string{{Direct}}}}}
	b, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route struct {
			Final string
			Rules []map[string]any
		}
		DNS struct {
			Rules []map[string]any
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	last := doc.Route.Rules[len(doc.Route.Rules)-1]
	if last["network"] != "udp" || last["outbound"] != Block || doc.Route.Final != Direct {
		t.Fatalf("an empty UDP row must block, after the site rules, not fall to 其他: %s", b)
	}
	for _, rule := range doc.Route.Rules[:len(doc.Route.Rules)-1] {
		if rule["network"] != nil {
			t.Fatalf("the UDP rule is ahead of a site rule: %s", b)
		}
	}
	for _, rule := range doc.DNS.Rules {
		if rule["network"] != nil {
			t.Fatalf("UDP must not write a DNS rule: %s", b)
		}
	}
}
