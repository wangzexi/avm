package plan

import (
	"errors"
	"fmt"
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

func (g Group) effectiveRule() Rule {
	if g.Lead == LAN && !g.Saved {
		return Rule{Stages: [][]string{{Direct}}}
	}
	return g.Rule
}

func presetIndex(presets []Preset, id string) int {
	return slices.IndexFunc(presets, func(p Preset) bool { return p.ID == id })
}

// Layout 按页面顺序返回各行，同行目的地共用首个目的地的规则。
// 未显式放置的目的地随默认行或单独成行。扩展目的地和被移出的目的地留在目标库。
// 「本地网络」始终在图上，「其他」始终单独放在末行。
func (p Plan) Layout() ([]Group, error) {
	presets := p.Presets()
	placed := map[string]string{}
	var leads []string
	for id, rule := range p.Rules {
		for _, refs := range [][]string{{id}, rule.Members, rule.Off} {
			for _, ref := range refs {
				if strings.HasPrefix(ref, customPrefix) && presetIndex(presets, ref) < 0 {
					return nil, fmt.Errorf("自定义目的地 %q 已不存在，请重新打开网络线路", ref)
				}
			}
		}
		if presetIndex(presets, id) >= 0 {
			leads = append(leads, id)
			placed[id] = id
		}
	}
	slices.SortFunc(leads, func(a, b string) int { return presetIndex(presets, a) - presetIndex(presets, b) })
	members := map[string][]string{}
	for _, lead := range leads {
		for _, id := range p.Rules[lead].Members {
			// 以后删掉的目的地（比如「其他 AI」）可能还留在旧布局里，直接忽略。
			if presetIndex(presets, id) < 0 {
				continue
			}
			if placed[id] != "" {
				return nil, errors.New("同一行有重复的目的地")
			}
			placed[id] = lead
			members[lead] = append(members[lead], id)
		}
	}
	for _, preset := range presets {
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
		return 1000 + presetIndex(presets, g.Lead)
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

// GroupName is how a group is called in messages: by its members.
func (p Plan) GroupName(modules []string) string {
	presets := p.Presets()
	var names []string
	for _, id := range modules {
		if i := presetIndex(presets, id); i >= 0 {
			names = append(names, presets[i].Name)
		}
	}
	return strings.Join(names, "、")
}
