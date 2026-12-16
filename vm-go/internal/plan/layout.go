package plan

import (
	"errors"
	"slices"
	"strings"
)

// A Group is what the page shows as one row: destinations that share a route.
// The rule is stored under the first destination, the lead.
type Group struct {
	Lead    string
	Modules []string
	Rule    Rule
	Saved   bool
}

func presetIndex(id string) int {
	return slices.IndexFunc(Presets, func(p Preset) bool { return p.ID == id })
}

// Layout returns the groups in page order. A preset is in one group or, if it
// waits in the library, in none. Those the saved rules do not place join the
// preset they follow, or stand alone, which is what layouts from before
// grouping amount to; extra ones and those taken off stay out. 本地网络 and
// 其他 are always on the page.
func (p Plan) Layout() ([]Group, error) {
	placed := map[string]string{}
	var leads []string
	for id := range p.Rules {
		if presetIndex(id) >= 0 {
			leads = append(leads, id)
			placed[id] = id
		}
	}
	slices.SortFunc(leads, func(a, b string) int { return presetIndex(a) - presetIndex(b) })
	members := map[string][]string{}
	for _, lead := range leads {
		for _, id := range p.Rules[lead].Members {
			// 以后删掉的目的地（比如「其他 AI」）可能还留在旧布局里，直接忽略。
			if presetIndex(id) < 0 {
				continue
			}
			if placed[id] != "" {
				return nil, errors.New("分组里有重复的目的地")
			}
			placed[id] = lead
			members[lead] = append(members[lead], id)
		}
	}
	for _, preset := range Presets {
		if placed[preset.ID] != "" {
			continue
		}
		if preset.Extra || preset.ID != LAN && preset.ID != "other" && slices.Contains(p.Rules["other"].Off, preset.ID) {
			continue
		}
		if lead := placed[preset.Follows]; preset.Follows != "" && lead != "" {
			placed[preset.ID] = lead
			members[lead] = append(members[lead], preset.ID)
			continue
		}
		placed[preset.ID] = preset.ID
		leads = append(leads, preset.ID)
	}
	if lead := placed["other"]; lead != "other" || len(members["other"]) > 0 {
		return nil, errors.New("「其他」只能自己一组")
	}
	var groups []Group
	for _, lead := range leads {
		rule, saved := p.Rules[lead]
		groups = append(groups, Group{Lead: lead, Modules: append([]string{lead}, members[lead]...), Rule: rule, Saved: saved})
	}
	rank := func(g Group) int {
		switch {
		case g.Lead == "other":
			return 1 << 30
		case g.Rule.Row > 0:
			return g.Rule.Row
		}
		return 1000 + presetIndex(g.Lead)
	}
	slices.SortStableFunc(groups, func(a, b Group) int { return rank(a) - rank(b) })
	return groups, nil
}

// LeadOf is the key of the rule that routes a destination.
func (p Plan) LeadOf(id string) string {
	groups, err := p.Layout()
	if err != nil {
		return id
	}
	for _, group := range groups {
		if slices.Contains(group.Modules, id) {
			return group.Lead
		}
	}
	return id
}

// GroupOf lists the destinations that share a rule's route.
func (p Plan) GroupOf(lead string) []string {
	groups, err := p.Layout()
	if err == nil {
		for _, group := range groups {
			if group.Lead == lead {
				return group.Modules
			}
		}
	}
	return []string{lead}
}

// GroupName is how a group is called in messages.
func GroupName(modules []string) string {
	ai := []string{"claude", ChatGPT, Gemini, Grok}
	if len(modules) == len(ai) && !slices.ContainsFunc(ai, func(id string) bool { return !slices.Contains(modules, id) }) {
		return "AI"
	}
	var names []string
	for _, id := range modules {
		names = append(names, Presets[presetIndex(id)].Name)
	}
	return strings.Join(names, "、")
}
