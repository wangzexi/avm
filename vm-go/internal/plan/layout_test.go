package plan

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLoadTreatsLegacyConfigAloneAsMissing(t *testing.T) {
	root := t.TempDir()
	legacy := []byte(`{"avm_layout":{"nodes":[],"rules":{"other":{"stages":[["avm-host-direct"]]}}}}`)
	if err := os.WriteFile(filepath.Join(root, "gateway.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"singbox.json", "custom.json"} {
		got, err := Load(filepath.Join(root, name))
		if err != nil || !reflect.DeepEqual(got, Plan{Nodes: []Node{}, Rules: map[string]Rule{}}) {
			t.Fatalf("读取 %s 应得到空布局，得到 %+v，错误 %v", name, got, err)
		}
	}
}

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

func TestGroupNameListsTheMembers(t *testing.T) {
	if got := (Plan{}).GroupName(Plan{}.GroupOf("claude")); got != "Claude、ChatGPT、Gemini、UDP" {
		t.Fatalf("the default AI group is named %q", got)
	}
	if got := (Plan{}).GroupName([]string{"cn", LAN}); got != "中国大陆、本地网络" {
		t.Fatalf("a two-destination group is named %q", got)
	}
	if got := (Plan{}).GroupName([]string{"claude", Gemini, Grok}); got != "Claude、Gemini、Grok" {
		t.Fatalf("a partial AI group is named %q", got)
	}
}

func TestEditorLoadsSavedLayouts(t *testing.T) {
	const defaultRows = "claude+chatgpt+gemini+udp cn+lan other"
	cases := []struct {
		name, rules, rows string
	}{
		{"没有规则", `{}`, defaultRows},
		{"早期 AI 规则", `{"claude":{"mode":"manual","selected":1,"chains":[["b"],["a","b"]]}}`, defaultRows},
		{"独立的本地网络与 Gemini", `{"cn":{},"lan":{"stages":[["b"]]},"gemini":{}}`,
			"claude+chatgpt+udp gemini cn lan other"},
		{"显式成员与行号", `{"claude":{"row":2,"members":["google"]},"cn":{"row":1}}`,
			"cn+lan claude+google+chatgpt+gemini+udp other"},
		{"跟到 Claude 所在的行", `{"cn":{"members":["claude"]}}`,
			"cn+claude+chatgpt+gemini+lan+udp other"},
		{"取下后跟随者各自成行", `{"other":{"off":["claude","lan","other"]}}`,
			"chatgpt gemini cn+lan udp other"},
		{"扩展目的地显式放置", `{"youtube":{"row":1},"other":{"off":["claude"]},"claude":{"members":["grok"]}}`,
			"youtube claude+grok+chatgpt+gemini+udp cn+lan other"},
		{"已删除的预设", `{"claude":{"members":["chatgpt","otherai"]},"otherai":{}}`, defaultRows},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "singbox.json")
			data := []byte(`{"avm_layout":{"nodes":[
				{"id":"a","name":"A","kind":"socks","dial":{"type":"socks","server":"127.0.0.1","server_port":1080}},
				{"id":"b","name":"B","kind":"socks","dial":{"type":"socks","server":"127.0.0.1","server_port":1081}}
			],"rules":` + c.rules + `}}`)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			p, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			layout := editorLayoutFor(t, p)
			checkEditorRows(t, layout, c.rows)
			if c.name == "早期 AI 规则" && !reflect.DeepEqual(layout.Rules["claude"].Stages, [][]string{{"a"}, {"b"}}) {
				t.Fatalf("早期线路的各跳为 %v", layout.Rules["claude"].Stages)
			}
			if _, err := p.Compile(); err != nil {
				t.Fatal(err)
			}
			if loaded, err := os.ReadFile(path); err != nil || string(loaded) != string(data) {
				t.Fatalf("读取布局后文件发生变化，读取错误 %v", err)
			}
		})
	}
}

func TestEditorLayoutEdits(t *testing.T) {
	const defaultRows = "claude+chatgpt+gemini+udp cn+lan other"
	const lanWarning = "本地网络会和这一行走同一条线路。"
	const fixedWarning = "这一条不能从图上拿下去"
	base := Plan{Rules: map[string]Rule{
		"claude": {Stages: [][]string{{"a"}}},
		"other":  {Stages: [][]string{{"b"}}},
	}}
	cases := []struct {
		name, rows, routeLead, node, note string
		edit                              LayoutEdit
		unchanged                         bool
	}{
		{name: "拆出并继承线路", edit: LayoutEdit{"split", Gemini, "other"},
			rows: "claude+chatgpt+udp cn+lan gemini other", routeLead: Gemini, node: "a"},
		{name: "首个成员并入别行", edit: LayoutEdit{"merge", "claude", "cn"},
			rows: "chatgpt+gemini+udp cn+lan+claude other", routeLead: ChatGPT, node: "a"},
		{name: "目的地并入当前行", edit: LayoutEdit{"merge", ChatGPT, "claude"}, unchanged: true},
		{name: "其他不能并入", edit: LayoutEdit{"merge", "other", "cn"}, unchanged: true},
		{name: "其他不能收成员", edit: LayoutEdit{"merge", "cn", "other"}, unchanged: true},
		{name: "其他不能移动", edit: LayoutEdit{"row", "other", "cn"}, unchanged: true},
		{name: "整行上移", edit: LayoutEdit{"row", "cn", "claude"},
			rows: "cn+lan claude+chatgpt+gemini+udp other"},
		{name: "整行下移", edit: LayoutEdit{"row", "claude", "other"},
			rows: "cn+lan claude+chatgpt+gemini+udp other"},
		{name: "整行留在原位", edit: LayoutEdit{"row", "claude", "cn"}, unchanged: true},
		{name: "本地网络随代理线路提示", edit: LayoutEdit{"merge", LAN, "claude"},
			rows: "claude+chatgpt+gemini+udp+lan cn other", note: lanWarning},
		{name: "目标库成行继承其他线路", edit: LayoutEdit{"split", "google", "cn"},
			rows: "claude+chatgpt+gemini+udp google cn+lan other", routeLead: "google", node: "b"},
		{name: "本地网络不能取下", edit: LayoutEdit{"shelve", LAN, ""}, unchanged: true, note: fixedWarning},
		{name: "其他不能取下", edit: LayoutEdit{"shelve", "other", ""}, unchanged: true, note: fixedWarning},
		{name: "目标已经不在图上", edit: LayoutEdit{"shelve", "google", ""}, unchanged: true},
		{name: "已失效的落点", edit: LayoutEdit{"split", Gemini, "google"}, unchanged: true},
		{name: "未知目的地", edit: LayoutEdit{"split", "unknown", "cn"}, unchanged: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next, message, err := base.EditLayout(c.edit)
			if err != nil || message != c.note {
				t.Fatalf("拖拽提示为 %q，错误 %v", message, err)
			}
			if c.unchanged {
				if next != nil {
					t.Fatalf("应保留草稿，得到 %v", next)
				}
				return
			}
			checkEditorRows(t, editorLayoutFor(t, Plan{Rules: next}), c.rows)
			if c.routeLead != "" && !reflect.DeepEqual(next[c.routeLead].Stages, [][]string{{c.node}}) {
				t.Fatalf("继承的线路为 %v", next[c.routeLead])
			}
			for i, row := range strings.Fields(c.rows) {
				members := strings.Split(row, "+")
				rule := next[members[0]]
				if rule.Row != i+1 || !slices.Equal(rule.Members, members[1:]) {
					t.Fatalf("保存的行序或成员有误 %v", rule)
				}
			}
		})
	}
	checkEditorRows(t, editorLayoutFor(t, base), defaultRows)
}

func TestEditorReturnsDestinationsToLibrary(t *testing.T) {
	p := Plan{Rules: map[string]Rule{
		"cn":    {Stages: [][]string{{Direct}}},
		LAN:     {Stages: [][]string{{Direct}}},
		"other": {Stages: [][]string{{"b"}}},
	}}
	edit := func(op, id, target, rows string) EditorLayout {
		t.Helper()
		next, message, err := p.EditLayout(LayoutEdit{op, id, target})
		if err != nil || next == nil || message != "" {
			t.Fatalf("%s %s 提示 %q，错误 %v", op, id, message, err)
		}
		p.Rules = next
		layout := editorLayoutFor(t, p)
		checkEditorRows(t, layout, rows)
		return layout
	}
	edit("merge", LAN, "cn", "claude+chatgpt+gemini+udp cn+lan other")
	edit("merge", "google", "cn", "claude+chatgpt+gemini+udp cn+lan+google other")
	edit("shelve", "google", "", "claude+chatgpt+gemini+udp cn+lan other")
	shelved := edit("shelve", "claude", "", "chatgpt+gemini+udp cn+lan other")
	if !slices.Equal(p.Rules["other"].Off, []string{"claude"}) || !slices.Equal(shelved.Library, []string{
		"claude", "grok", "google", "youtube", "apple", "microsoft", "github", "telegram", "twitter", "netflix",
	}) {
		t.Fatalf("取下后 off 为 %v，目标库为 %v", p.Rules["other"].Off, shelved.Library)
	}
	restored := edit("merge", "claude", ChatGPT, "chatgpt+gemini+udp+claude cn+lan other")
	if len(p.Rules["other"].Off) != 0 || slices.Contains(restored.Library, "claude") {
		t.Fatalf("恢复后 off 为 %v，目标库为 %v", p.Rules["other"].Off, restored.Library)
	}
}

func TestEditorKeepsDefaultAndDisabledRoutes(t *testing.T) {
	p := Plan{Rules: map[string]Rule{
		"other": {Off: []string{"cn"}, Disabled: true, Stages: [][]string{{Direct}}},
	}}
	layout := editorLayoutFor(t, p)
	i := slices.IndexFunc(layout.Rows, func(row LayoutRow) bool { return row.Lead == LAN })
	if i < 0 || !reflect.DeepEqual(layout.Rows[i].DefaultStages, [][]string{{Direct}}) {
		t.Fatalf("本地网络的默认线路丢失 %v", layout.Rows)
	}
	if rule := layout.Rules["other"]; rule.Disabled || len(rule.Stages) > 0 {
		t.Fatalf("页面应把停用线路显示为空，得到 %v", rule)
	}
	p.Rules = layout.Rules
	next, _, err := p.EditLayout(LayoutEdit{"split", Grok, "other"})
	if err != nil || len(next[Grok].Stages) > 0 || !reflect.DeepEqual(next[LAN].Stages, [][]string{{Direct}}) {
		t.Fatalf("拖拽后默认或阻断线路有误 %v，错误 %v", next, err)
	}
}

func editorLayoutFor(t *testing.T, p Plan) EditorLayout {
	t.Helper()
	layout, err := p.EditorLayout()
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func checkEditorRows(t *testing.T, layout EditorLayout, want string) {
	t.Helper()
	var rows []string
	for _, row := range layout.Rows {
		if len(row.Modules) == 0 || row.Lead != row.Modules[0] {
			t.Fatalf("行标识和成员不一致 %v", row)
		}
		rows = append(rows, strings.Join(row.Modules, "+"))
	}
	if got := strings.Join(rows, " "); got != want {
		t.Fatalf("分行为 %q，预期 %q", got, want)
	}
}
