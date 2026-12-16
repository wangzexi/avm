package plan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func modules(t *testing.T, p Plan) string {
	t.Helper()
	groups, err := p.Layout()
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, group := range groups {
		rows = append(rows, strings.Join(group.Modules, "+"))
	}
	return strings.Join(rows, " ")
}

// compiled lists the rule sets of the routes, in matching order.
func compiled(t *testing.T, p Plan) string {
	t.Helper()
	data, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Route struct {
			Rules []struct {
				Sets []string `json:"rule_set"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	var sets string
	for _, rule := range document.Route.Rules {
		for _, set := range rule.Sets {
			sets += set + " "
		}
	}
	return sets
}

func TestLibraryRulesStayOutUntilPlaced(t *testing.T) {
	p := Plan{}
	if got := modules(t, p); got != "claude+chatgpt+gemini+grok cn+lan other" {
		t.Fatal(got)
	}
	if routes := compiled(t, p); strings.Contains(routes, "avm-geosite-google") || strings.Contains(routes, "avm-geosite-github") {
		t.Fatal("a rule nobody placed has a route")
	}
}

func TestNarrowerListsAreMatchedFirst(t *testing.T) {
	p := Plan{Rules: map[string]Rule{
		"google":    {Row: 1, Stages: [][]string{{Direct}}},
		"youtube":   {Row: 2},
		"microsoft": {Row: 3},
		"github":    {Row: 4, Stages: [][]string{{Direct}}},
	}}
	routes := compiled(t, p)
	at := func(set string) int { return strings.Index(routes, set+" ") }
	for _, pair := range [][2]string{{"avm-geosite-youtube", "avm-geosite-google"}, {"avm-geosite-gemini", "avm-geosite-google"}, {"avm-geosite-github", "avm-geosite-microsoft"}} {
		if at(pair[0]) < 0 || at(pair[1]) < at(pair[0]) {
			t.Errorf("%s must be routed before %s", pair[0], pair[1])
		}
	}
}

func TestTakenOffDestinationsGoWithTheRest(t *testing.T) {
	p := Plan{Rules: map[string]Rule{"other": {Off: []string{"claude", "cn", LAN, "other"}}}}
	// 本地网络 and 其他 cannot be taken off.
	if got := modules(t, p); got != "chatgpt gemini grok lan other" {
		t.Fatal(got)
	}
	routes := compiled(t, p)
	for _, set := range []string{"avm-geosite-anthropic", "avm-geosite-cn", "avm-geoip-cn"} {
		if strings.Contains(routes, set) {
			t.Errorf("%s still has a route", set)
		}
	}
	// Placing one again wins over the list of those taken off.
	p.Rules["cn"] = Rule{}
	if got := modules(t, p); !slices.Contains(strings.Fields(got), "cn+lan") {
		t.Fatal(got)
	}
}
