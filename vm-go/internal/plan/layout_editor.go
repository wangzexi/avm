package plan

import (
	"slices"
	"strings"
)

type LayoutRow struct {
	Lead          string     `json:"lead"`
	Modules       []string   `json:"modules"`
	DefaultStages [][]string `json:"defaultStages,omitempty"`
}

type EditorLayout struct {
	Rules   map[string]Rule `json:"rules"`
	Rows    []LayoutRow     `json:"rows"`
	Library []string        `json:"library"`
}

func (p Plan) EditorLayout() (EditorLayout, error) {
	groups, err := p.Layout()
	if err != nil {
		return EditorLayout{}, err
	}
	layout := EditorLayout{
		Rules: make(map[string]Rule, len(p.Rules)), Rows: make([]LayoutRow, 0, len(groups)), Library: []string{},
	}
	nodes := make(map[string]Node, len(p.Nodes))
	for _, n := range p.Nodes {
		nodes[n.ID] = n
	}
	for id, rule := range p.Rules {
		// 页面用空线路表示停用，也只编辑转换后的各跳。
		stages := [][]string(nil)
		if !rule.Disabled {
			stages = rule.Hops(nodes)
		}
		layout.Rules[id] = Rule{Stages: stages, Members: rule.Members, Row: rule.Row, Off: rule.Off}
	}
	shown := map[string]bool{}
	for _, g := range groups {
		row := LayoutRow{Lead: g.Lead, Modules: g.Modules}
		if !g.Saved {
			row.DefaultStages = g.effectiveRule().Stages
		}
		layout.Rows = append(layout.Rows, row)
		for _, id := range g.Modules {
			shown[id] = true
		}
	}
	for _, preset := range p.Presets() {
		if !shown[preset.ID] {
			layout.Library = append(layout.Library, preset.ID)
		}
	}
	return layout, nil
}

type LayoutEdit struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Target string `json:"target"`
}

// 拖拽按落点行的标识提交，页面刷新后仍可用同一落点重算草稿。
func (p Plan) EditLayout(edit LayoutEdit) (map[string]Rule, string, error) {
	groups, err := p.Layout()
	if err != nil {
		return nil, "", err
	}
	leadIndex := func(id string) int {
		return slices.IndexFunc(groups, func(g Group) bool { return g.Lead == id })
	}
	presets := p.Presets()
	id, preset := edit.ID, presetIndex(presets, edit.ID)
	if preset < 0 {
		return nil, "", nil
	}
	if edit.Op == "shelve" && (id == LAN || id == "other") {
		return nil, "这一条不能从图上拿下去", nil
	}
	if id == "other" {
		return nil, "", nil
	}
	from := slices.IndexFunc(groups, func(g Group) bool { return slices.Contains(g.Modules, id) })
	at := leadIndex(edit.Target)
	rest := leadIndex("other")
	off := slices.Clone(groups[rest].Rule.Off)
	message := ""
	switch edit.Op {
	case "row":
		if from < 0 || groups[from].Lead != id || at < 0 || at == from || at == from+1 {
			return nil, "", nil
		}
		row := groups[from]
		groups = slices.Delete(groups, from, from+1)
		if at > from {
			at--
		}
		groups = slices.Insert(groups, at, row)
	case "merge", "split", "shelve":
		if at < 0 && edit.Op != "shelve" ||
			edit.Op == "merge" && (at == from || at == rest) ||
			edit.Op == "shelve" && from < 0 {
			return nil, "", nil
		}
		rule := groups[rest].Rule
		if from < 0 {
			off = slices.DeleteFunc(off, func(member string) bool { return member == id })
		} else {
			source := &groups[from]
			if edit.Op == "split" && len(source.Modules) == 1 && (at == from || at == from+1) {
				return nil, "", nil
			}
			rule = source.effectiveRule()
			source.Modules = slices.DeleteFunc(source.Modules, func(member string) bool { return member == id })
		}
		switch edit.Op {
		case "merge":
			target := &groups[at]
			target.Modules = append(target.Modules, id)
			if from >= 0 && slices.Contains(target.Modules, LAN) &&
				slices.ContainsFunc(target.effectiveRule().Hops(nil), func(stage []string) bool {
					return !slices.Contains(stage, Direct)
				}) {
				message = "本地网络会和这一行走同一条线路。"
			}
		case "split":
			if from < 0 && strings.HasPrefix(id, customPrefix) {
				rule = Rule{}
			}
			groups = slices.Insert(groups, at, Group{Lead: id, Modules: []string{id}, Rule: rule, Saved: true})
		case "shelve":
			if !presets[preset].Extra && !slices.Contains(off, id) {
				off = append(off, id)
			}
		}
	default:
		return nil, "", nil
	}

	rules := make(map[string]Rule, len(groups))
	for _, g := range groups {
		if len(g.Modules) == 0 {
			continue
		}
		rule := g.effectiveRule()
		rule.Members, rule.Row = g.Modules[1:], len(rules)+1
		if g.Lead == "other" {
			rule.Off = off
		} else {
			rule.Off = nil
		}
		rules[g.Modules[0]] = rule
	}
	return rules, message, nil
}
