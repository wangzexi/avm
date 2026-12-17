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
)

func TestCommandLineCustomDestination(t *testing.T) {
	root, run := testCLI(t)
	command := func(args ...string) string {
		t.Helper()
		out, err := run(append([]string{"network", "destination"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := command("list", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("空列表：%s", out)
	}
	out := command("add", "公司内网", "--suffix", "Corp.Example.com", "--suffix", "branch.example.net",
		"--domain", "git.example.org", "--cidr", "10.20.1.2/16", "--json")
	var added plan.Destination
	if err := json.Unmarshal([]byte(out), &added); err != nil || added.Name != "公司内网" || !strings.HasPrefix(added.ID, "custom-") ||
		!slices.Equal(added.Suffix, []string{"corp.example.com", "branch.example.net"}) ||
		!slices.Equal(added.Domain, []string{"git.example.org"}) || !slices.Equal(added.CIDR, []string{"10.20.0.0/16"}) {
		t.Fatalf("新增：%s（%v）", out, err)
	}
	out = command("list", "--json")
	var listed []plan.Destination
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 1 || listed[0].ID != added.ID {
		t.Fatalf("列表：%s（%v）", out, err)
	}
	if out = command("list"); !strings.Contains(out, added.ID+" 公司内网") {
		t.Fatalf("文本列表：%s", out)
	}
	if _, err := run("network", "route", "set", added.ID, "direct"); err != nil {
		t.Fatal(err)
	}
	if out, err := run("network", "route", "list"); err != nil || !strings.Contains(out, added.Name) {
		t.Fatalf("线路列表：%s（%v）", out, err)
	}
	path := filepath.Join(root, "singbox.json")
	body, err := plan.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	rule := body.Rules[added.ID]
	rule.Members, rule.Row = []string{plan.Grok}, 2
	body.Rules[added.ID] = rule
	body.Rules["other"] = plan.Rule{Off: []string{added.ID, plan.Gemini}}
	data, err := body.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	out = command("remove", "公司内网", "--json")
	var removed struct {
		ID       string `json:"id"`
		HadRoute bool   `json:"had_route"`
		Message  string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &removed); err != nil || removed.ID != added.ID || !removed.HadRoute ||
		!strings.Contains(removed.Message, "已移除它在线路图上的配置") {
		t.Fatalf("删除提示：%s（%v）", out, err)
	}
	body, err = plan.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Destinations) != 0 || body.Rules[plan.Grok].Row != 2 ||
		!slices.Equal(body.Rules["other"].Off, []string{plan.Gemini}) ||
		len(body.Rules[plan.Grok].Members) != 0 || !slices.EqualFunc(body.Rules[plan.Grok].Stages, [][]string{{plan.Direct}}, slices.Equal[[]string]) {
		t.Fatalf("删除行首后剩余配置：%+v", body)
	}
	if _, exists := body.Rules[added.ID]; exists {
		t.Fatal("保留了已删除目的地的规则")
	}

	out = command("add", "精确匹配", "--domain", "site.example.org", "--json")
	var member plan.Destination
	if err := json.Unmarshal([]byte(out), &member); err != nil {
		t.Fatal(err)
	}
	body, err = plan.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	body.Rules, _, err = body.EditLayout(plan.LayoutEdit{Op: "merge", ID: member.ID, Target: plan.Grok})
	if err != nil {
		t.Fatal(err)
	}
	data, err = body.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if out := command("remove", member.ID); !strings.Contains(out, "已移除它在线路图上的配置") {
		t.Fatalf("删除同行成员缺少提示：%s", out)
	}
	body, err = plan.Load(path)
	if err != nil || len(body.Destinations) != 0 || len(body.Rules[plan.Grok].Members) != 0 ||
		!slices.EqualFunc(body.Rules[plan.Grok].Stages, [][]string{{plan.Direct}}, slices.Equal[[]string]) {
		t.Fatalf("删除同行成员后剩余配置：%+v（%v）", body, err)
	}
}

func TestCommandLineCustomDestinationSaveFailure(t *testing.T) {
	root, run := testCLI(t)
	path := filepath.Join(root, "singbox.json")
	if _, err := run("network", "destination", "add", "示例", "--domain", "site.example.org"); err != nil {
		t.Fatal(err)
	}
	checked := filepath.Join(root, "checked")
	// 检查收到的是候选文件，拒绝时磁盘上仍应是原配置。
	gateway := "#!/bin/sh\n[ \"$1\" = check ] && cp \"$2\" \"" + checked + "\"\nprintf 'fixture rejected'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(root, "gateway"), []byte(gateway), 0700); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "新增", "--cidr", "192.0.2.0/24"}, {"remove", "示例"}} {
		out, err := run(append([]string{"network", "destination"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "fixture rejected") || out != "" {
			t.Fatalf("%v 结果：%q（%v）", args, out, err)
		}
		candidate, err := plan.Load(checked)
		if err != nil {
			t.Fatal(err)
		}
		wantCount := 0
		if args[0] == "add" {
			wantCount = 2
		}
		if len(candidate.Destinations) != wantCount {
			t.Fatalf("网关没有收到 %v 的候选配置：%v", args, candidate.Destinations)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, got) {
			t.Fatalf("失败后磁盘内容变更（%v）", err)
		}
	}
	c := cli{w: &routingWindow{root: root, config: path, gateway: "/usr/bin/true"}, out: &bytes.Buffer{}}
	if err := c.load(); err != nil {
		t.Fatal(err)
	}
	newer := append(slices.Clone(before), '\n')
	if err := os.WriteFile(path, newer, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.destination([]string{"remove", "示例"}); err == nil || !strings.Contains(err.Error(), "配置已被其他操作修改") {
		t.Fatalf("过期写入结果：%v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(newer, got) {
		t.Fatalf("过期写入覆盖了磁盘内容（%v）", err)
	}
}
