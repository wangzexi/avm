//go:build darwin && arm64

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local.avm/vm/internal/plan"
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
