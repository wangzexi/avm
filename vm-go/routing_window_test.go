//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

func TestRoutingWindowPreviewsLayoutBeforeSaving(t *testing.T) {
	path := filepath.Join(t.TempDir(), "singbox.json")
	start := []byte(`{"avm_layout":{"nodes":[
		{"id":"a","name":"A","kind":"socks","dial":{"type":"socks","server":"127.0.0.1","server_port":1080}},
		{"id":"b","name":"B","kind":"socks","dial":{"type":"socks","server":"127.0.0.1","server_port":1081}}
	],"rules":{"claude":{"stages":[["a"]]}}}}`)
	if err := os.WriteFile(path, start, 0600); err != nil {
		t.Fatal(err)
	}
	body, err := plan.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	w := routingWindow{config: path, body: body, gateway: "/usr/bin/true"}
	if w.hash, err = savedHash(path); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Action  int               `json:"action"`
		Request int               `json:"request"`
		Layout  plan.EditorLayout `json:"layout"`
		Message string            `json:"message"`
	}
	listen(func(payload map[string]any) {
		reply.Action, reply.Request, reply.Layout, reply.Message = 0, 0, plan.EditorLayout{}, ""
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"dial"`) {
			t.Fatal("节点连接参数出现在页面数据里")
		}
	})
	t.Cleanup(func() { listen(nil) })

	const save = 25
	w.publish(23, "")
	if len(reply.Layout.Rows) != 3 || !slices.Equal(reply.Layout.Rows[0].Modules, []string{"claude", plan.ChatGPT, plan.Gemini, "udp"}) {
		t.Fatalf("页面初始分行 %v", reply.Layout.Rows)
	}
	if err := w.handle(save, `{"request":7,"edit":{"op":"split","id":"gemini","target":"cn"},"rules":{"claude":{"stages":[["b"]]}}}`); err != nil {
		t.Fatal(err)
	}
	if reply.Action != actionLayout || reply.Request != 7 || len(reply.Layout.Rows) != 4 ||
		reply.Layout.Rows[1].Lead != plan.Gemini || !slices.EqualFunc(reply.Layout.Rules[plan.Gemini].Stages, [][]string{{"b"}}, slices.Equal[[]string]) {
		t.Fatalf("页面拖拽响应 %+v", reply)
	}
	if current, err := os.ReadFile(path); err != nil || string(current) != string(start) || w.body.LeadOf(plan.Gemini) != "claude" {
		t.Fatalf("拖拽预览改动了已保存配置，读取错误 %v", err)
	}

	draft, err := json.Marshal(rulesRequest{Rules: reply.Layout.Rules})
	if err != nil {
		t.Fatal(err)
	}
	w.gateway = "/usr/bin/false"
	if err := w.handle(save, string(draft)); err != nil {
		t.Fatal(err)
	}
	if reply.Action != save || !strings.Contains(reply.Message, "检查失败") || len(reply.Layout.Rows) != 3 {
		t.Fatalf("保存失败后没有发回生效布局 %+v", reply)
	}

	w.gateway = "/usr/bin/true"
	if err := w.handle(save, string(draft)); err != nil {
		t.Fatal(err)
	}
	saved, err := plan.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Action != save || len(reply.Layout.Rows) != 4 || !strings.HasPrefix(reply.Message, "线路已保存") ||
		saved.LeadOf(plan.Gemini) != plan.Gemini || !slices.EqualFunc(saved.Rules[plan.Gemini].Stages, [][]string{{"b"}}, slices.Equal[[]string]) {
		t.Fatalf("保存后的页面响应 %+v，规则 %v", reply, saved.Rules)
	}
}

func TestRoutingWindowSavesDraggedRowsWithSameTrafficPolicy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits []plan.LayoutEdit
		lan   bool
	}{
		{
			name: "split-blocked",
			edits: []plan.LayoutEdit{
				{Op: "split", ID: plan.Gemini, Target: "cn"},
				{Op: "split", ID: "udp", Target: "claude"},
			},
		},
		{
			name:  "move-local-network",
			edits: []plan.LayoutEdit{{Op: "row", ID: plan.LAN, Target: "claude"}},
			lan:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := plan.Plan{
				Nodes: []plan.Node{{ID: "a", Kind: "socks", Dial: map[string]any{
					"type": "socks", "server": "127.0.0.1", "server_port": 1080,
				}}},
				Rules: map[string]plan.Rule{
					"claude": {Disabled: true, Stages: [][]string{{plan.Direct}}},
					"other":  {Stages: [][]string{{"a"}}},
				},
			}
			if tc.lan {
				body.Rules[plan.LAN] = plan.Rule{Stages: [][]string{{plan.Direct}}}
			}
			start, err := body.Compile()
			if err != nil {
				t.Fatal(err)
			}
			w := routingWindow{
				config: filepath.Join(t.TempDir(), "singbox.json"), body: body,
				hash: profile.Hash(start), gateway: "/usr/bin/true",
			}
			if err := os.WriteFile(w.config, start, 0600); err != nil {
				t.Fatal(err)
			}
			layout, err := body.EditorLayout()
			if err != nil {
				t.Fatal(err)
			}
			var reply map[string]any
			listen(func(payload map[string]any) { reply = payload })
			t.Cleanup(func() { listen(nil) })
			const save = 25
			handle := func(request rulesRequest) {
				t.Helper()
				data, err := json.Marshal(request)
				if err != nil {
					t.Fatal(err)
				}
				reply = nil
				if err := w.handle(save, string(data)); err != nil {
					t.Fatal(err)
				}
			}
			for i, edit := range tc.edits {
				handle(rulesRequest{Request: i + 1, Edit: &edit, Rules: layout.Rules})
				var ok bool
				layout, ok = reply["layout"].(plan.EditorLayout)
				if reply["action"] != actionLayout || reply["request"] != i+1 || !ok {
					t.Fatalf("拖拽预览失败：%v", reply)
				}
			}
			handle(rulesRequest{Rules: layout.Rules})
			if message, _ := reply["message"].(string); !strings.HasPrefix(message, "线路已保存") {
				t.Fatalf("保存拖拽结果失败：%v", reply)
			}
			saved, err := plan.Load(w.config)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := saved.Layout()
			if err != nil {
				t.Fatal(err)
			}
			if !tc.lan {
				if saved.LeadOf(plan.Gemini) != plan.Gemini || saved.LeadOf("udp") != "udp" {
					t.Fatalf("目的地没有拆出：%v", rows)
				}
			} else if rows[0].Lead != plan.LAN {
				t.Fatalf("本地网络行没有移动：%v", rows)
			}
			data, err := os.ReadFile(w.config)
			if err != nil {
				t.Fatal(err)
			}
			var before, after map[string]json.RawMessage
			if err := json.Unmarshal(start, &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &after); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"route", "dns", "outbounds", "avm_lan_route", "avm_allow_host_direct"} {
				if !bytes.Equal(before[field], after[field]) {
					t.Errorf("拖拽改变了 %s：%s → %s", field, before[field], after[field])
				}
			}
			if string(after["avm_allow_host_direct"]) != "false" ||
				!tc.lan && after["avm_lan_route"] != nil ||
				tc.lan && string(after["avm_lan_route"]) != `"host"` {
				t.Fatalf("拖拽后的直连授权有误：%s", data)
			}
		})
	}
}
