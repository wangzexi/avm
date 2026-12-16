package plan

import "testing"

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
