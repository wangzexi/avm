//go:build darwin && arm64

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

func TestExportNetworkPageFixtures(t *testing.T) {
	output := os.Getenv("AVM_PAGE_FIXTURE_OUTPUT")
	if output == "" {
		t.Skip("由 scripts/check-page.sh 调用")
	}

	const link = "http://127.0.0.1:1/subscription"
	source := plan.SourceID(link)
	node := func(id, name, source string, port int) plan.Node {
		return plan.Node{ID: id, Name: name, Source: source, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": port}}
	}
	configured := routingWindow{
		config: filepath.Join(t.TempDir(), "singbox.json"),
		body: plan.Plan{
			Nodes: []plan.Node{
				node("manual", "手动节点", "", 1080),
				node("demo-a", "示例 A", source, 1081),
				node("demo-b", "示例 B", source, 1082),
			},
			Rules: map[string]plan.Rule{
				"claude": {Stages: [][]string{{"demo-a", "demo-b"}, {"manual"}}},
				"cn":     {Stages: [][]string{{plan.Direct}}},
				"other":  {},
			},
			Subscriptions: []string{link},
			Names:         map[string]string{source: "示例订阅"},
		},
		exits:  map[string]string{"manual": "US", "demo-a": "JP", "demo-b": "SG"},
		delays: map[string]int{"manual": 95, "demo-a": 28, "demo-b": 46},
	}
	config, err := configured.body.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configured.config, config, 0600); err != nil {
		t.Fatal(err)
	}
	writeJSON := func(path string, value any) {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(filepath.Join(filepath.Dir(configured.config), "gateway-status.json"), profile.Status{
		State: "loaded", AppliedHash: profile.Hash(config), Updated: time.Now().Unix(),
		Instance: "page-fixture", Revision: 1, Selected: map[string]string{"plan-auto-claude": "plan-claude-1-2"},
	})
	empty := routingWindow{config: filepath.Join(t.TempDir(), "singbox.json")}
	const customID = "custom-office"
	custom := routingWindow{
		config: filepath.Join(t.TempDir(), "singbox.json"),
		body: plan.Plan{Destinations: []plan.Destination{
			{ID: customID, Name: "公司内网", Suffix: []string{"corp.example.com"}, CIDR: []string{"10.20.0.0/16"}},
		}},
	}

	// 走页面实际的发布路径，连同最外层字段一起检查格式。
	fixtures := make(map[string]map[string]any)
	defer listen(nil)
	for name, window := range map[string]*routingWindow{"configured": &configured, "empty": &empty, "custom": &custom} {
		listen(func(payload map[string]any) { fixtures[name] = payload })
		window.publish(actionReady, "")
	}
	// 使用真实拖拽处理器导出 WebKit 桥接回复。
	listen(func(payload map[string]any) { fixtures["custom-drop"] = payload })
	input, err := json.Marshal(rulesRequest{
		Rules: map[string]plan.Rule{}, Request: 1,
		Edit: &plan.LayoutEdit{Op: "split", ID: customID, Target: "other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	custom.editRules(string(input))
	reply := fixtures["custom-drop"]
	layout, ok := reply["layout"].(plan.EditorLayout)
	if !ok || len(layout.Rows) < 2 || layout.Rows[len(layout.Rows)-2].Lead != customID {
		t.Fatalf("自定义目的地拖放回复：%v", reply)
	}

	originalPermissions := hostPermissions
	t.Cleanup(func() { hostPermissions = originalPermissions })
	controls := make(map[string]any)
	for _, tc := range []struct {
		name   string
		prefs  preferences
		ssh    bool
		grants permissions
	}{
		{name: "off"},
		{name: "ssh-missing", prefs: preferences{HostControl: true, GuestShell: true}},
		{name: "screen-missing", prefs: preferences{GuestScreen: true}},
		{name: "mixed", prefs: preferences{HostScreen: true, GuestScreen: true}, grants: permissions{Screen: true}},
		{name: "granted", prefs: preferences{HostControl: true, HostScreen: true, GuestShell: true, GuestScreen: true},
			ssh: true, grants: permissions{Screen: true, Input: true}},
	} {
		w := routingWindow{root: t.TempDir(), home: t.TempDir()}
		hostPermissions = func() permissions { return tc.grants }
		if err := profile.SaveSettings(w.root, tc.prefs); err != nil {
			t.Fatal(err)
		}
		if tc.ssh {
			if err := setPreference(w.root, w.home, "hostControl", true); err != nil {
				t.Fatal(err)
			}
		}
		listen(func(payload map[string]any) { controls[tc.name] = payload })
		if err := w.handle(29, `{"op":"get"}`); err != nil {
			t.Fatal(err)
		}
	}
	fixtures["link-settings"] = controls
	writeJSON(output, fixtures)
}
