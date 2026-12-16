package plan

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestLayoutRejectsBadGroups(t *testing.T) {
	cases := map[string]Plan{
		"a destination in two groups": {Rules: map[string]Rule{"claude": {Members: []string{"cn"}}, "cn": {}}},
		"a destination listed twice":  {Rules: map[string]Rule{"claude": {Members: []string{"cn", "cn"}}}},
		"other with members":          {Rules: map[string]Rule{"other": {Members: []string{"cn"}}}},
		"other inside a group":        {Rules: map[string]Rule{"claude": {Members: []string{"other"}}}},
	}
	for name, p := range cases {
		if _, err := p.Layout(); err == nil {
			t.Errorf("%s: layout accepted", name)
		}
		if _, err := p.Compile(); err == nil {
			t.Errorf("%s: compile accepted", name)
		}
	}
}

func TestGroupNameCallsTheDefaultAIGroupAI(t *testing.T) {
	if got := GroupName(Plan{}.GroupOf("claude")); got != "AI" {
		t.Fatalf("the default AI group is named %q", got)
	}
	if got := GroupName([]string{"cn", LAN}); got != "中国大陆、本地网络" {
		t.Fatalf("a two-destination group is named %q", got)
	}
	// Without one of the four AI destinations it is named after its members.
	if got := GroupName([]string{"claude", Gemini, Grok}); got != "Claude、Gemini、Grok" {
		t.Fatalf("a partial AI group is named %q", got)
	}
}

func TestLayoutIgnoresDestinationsThatNoLongerExist(t *testing.T) {
	// 「其他 AI」已经删掉，旧布局里留着它也不能让整份线路编不出来。
	p := Plan{Rules: map[string]Rule{"claude": {Members: []string{ChatGPT, "otherai"}}, "otherai": {}}}
	groups, err := p.Layout()
	if err != nil {
		t.Fatal(err)
	}
	if got := GroupName(groups[0].Modules); got != "AI" {
		t.Fatalf("the AI row is %q", got)
	}
	if _, err := p.Compile(); err != nil {
		t.Fatal(err)
	}
}

// The page derives the rows on its own to redraw while editing. tests/ai-split.js
// runs the same cases against it, so what is drawn and what is routed agree.
func TestLayoutCasesSharedWithThePage(t *testing.T) {
	data, err := os.ReadFile("../../../tests/layout-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	type preset struct {
		ID      string `json:"id"`
		Follows string `json:"follows"`
		Extra   bool   `json:"extra"`
	}
	var shared struct {
		Presets []preset `json:"presets"`
		Cases   []struct {
			Name  string          `json:"name"`
			Rules map[string]Rule `json:"rules"`
			Rows  [][]string      `json:"rows"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &shared); err != nil {
		t.Fatal(err)
	}
	var presets []preset
	for _, p := range Presets {
		presets = append(presets, preset{p.ID, p.Follows, p.Extra})
	}
	if !slices.Equal(presets, shared.Presets) {
		t.Fatalf("layout-cases.json has other presets than the code: %v", presets)
	}
	for _, c := range shared.Cases {
		groups, err := Plan{Rules: c.Rules}.Layout()
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		var rows [][]string
		for _, group := range groups {
			rows = append(rows, group.Modules)
		}
		if !slices.EqualFunc(rows, c.Rows, slices.Equal[[]string]) {
			t.Errorf("%s: rows %v, want %v", c.Name, rows, c.Rows)
		}
	}
}
