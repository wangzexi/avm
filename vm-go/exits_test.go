//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"local.avm/vm/internal/plan"
)

func TestExitCountriesComeOnlyFromTheNodeItself(t *testing.T) {
	root := t.TempDir()
	// Stands in for the gateway: only the node on port 1111 answers, and a
	// trial that could reach any other way out is rejected.
	gateway := filepath.Join(root, "gateway")
	script := `#!/bin/sh
grep -q '"direct"' "$2" && exit 1
grep -q 1111 "$2" && grep -q 2222 "$2" && exit 1
grep -q 1111 "$2" || exit 1
printf '[{"code":200,"seconds":0.1,"body":"ip=192.0.2.1\\nloc=JP\\n"}]'
`
	if err := os.WriteFile(gateway, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	node := func(id string, port int) plan.Node {
		return plan.Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": port}}
	}
	w := &routingWindow{root: root, gateway: gateway, config: filepath.Join(root, "singbox.json"),
		body:  plan.Plan{Nodes: []plan.Node{node("up", 1111), node("down", 2222)}},
		exits: map[string]string{"down": "US"}}
	var defaultChecks int
	listen(func(payload map[string]any) {
		if _, present := payload["atDefault"]; present {
			defaultChecks++
		}
	})
	t.Cleanup(func() { listen(nil) })
	w.measureNodes(true)
	if defaultChecks != 1 {
		t.Errorf("整轮节点检测应只更新一次默认状态，实际 %d 次", defaultChecks)
	}
	if w.exits["up"] != "JP" {
		t.Errorf("reachable node: %q", w.exits["up"])
	}
	if w.delays["up"] != 100 || len(w.delays) != 1 {
		t.Errorf("delays %v", w.delays)
	}
	if country, ok := w.exits["down"]; ok {
		t.Errorf("a node that does not answer is shown in %q", country)
	}
	if saved := loadExits(root); saved["up"] != "JP" || len(saved) != 1 {
		t.Errorf("saved %v", saved)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "trial-*")); len(left) != 0 {
		t.Errorf("node credentials left behind: %v", left)
	}
	delete(w.exits, "up")
	w.measureNodes(false, "down")
	if _, ok := w.exits["up"]; ok {
		t.Error("asking about one node tried another")
	}
	if defaultChecks != 1 {
		t.Error("单个节点的检测更新了默认状态")
	}
}

func TestRestoreDefault(t *testing.T) {
	root := t.TempDir()
	gateway := filepath.Join(root, "gateway")
	script := `#!/bin/sh
[ "$1" = check ] && exit 0
[ -f "${0%/*}/online" ] || exit 1
if grep -q '"server_port":[[:space:]]*2222' "$2"; then seconds=0.02
elif grep -q '"server_port":[[:space:]]*3333' "$2"; then seconds=0.04
elif grep -q '"server_port":[[:space:]]*4444' "$2"; then seconds=0.09
else exit 1
fi
printf '[{"code":200,"seconds":%s,"body":"loc=JP\\n"}]' "$seconds"
`
	if err := os.WriteFile(gateway, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const custom = "custom-office"
	mine := map[string]plan.Rule{"cn": {}, plan.LAN: {}, "claude": {Stages: [][]string{{"dead"}}, Members: []string{custom}}, plan.Gemini: {}}
	w := &routingWindow{root: root, gateway: gateway, config: filepath.Join(root, "singbox.json"),
		body:  plan.Plan{Rules: mine, Destinations: []plan.Destination{{ID: custom, Name: "办公室", Suffix: []string{"office.example"}}}},
		exits: map[string]string{"dead": "JP", "slow": "JP"}, delays: map[string]int{"dead": 1, "slow": 2}}
	for id, port := range map[string]int{"dead": 1111, "new": 2222, "second": 3333, "slow": 4444} {
		w.body.Nodes = append(w.body.Nodes, plan.Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": port}})
	}
	w.hash, _ = savedHash(w.config)
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	start, err := os.ReadFile(w.config)
	if err != nil {
		t.Fatal(err)
	}
	var reply map[string]any
	listen(func(payload map[string]any) {
		if payload["action"] == actionRestore {
			reply = payload
		}
	})
	t.Cleanup(func() { listen(nil) })
	restore := func() map[string]any {
		t.Helper()
		reply = nil
		if err := w.handle(25, `{"default":true}`); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if result := restore(); result["message"] != "节点都没连上，暂时没法恢复默认" {
		t.Errorf("全失败时的响应：%v", result)
	}
	if after, err := os.ReadFile(w.config); err != nil || !bytes.Equal(start, after) || !reflect.DeepEqual(w.body.Rules, mine) {
		t.Fatalf("全失败时改动了线路：%v，读取错误 %v", w.body.Rules, err)
	}
	w.exits = map[string]string{"dead": "JP", "slow": "JP"}
	w.delays = map[string]int{"dead": 1, "slow": 2}
	if err := os.WriteFile(filepath.Join(root, "online"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if result := restore(); result["message"] != "线路已保存，等待网关加载" || result["atDefault"] != true {
		t.Fatalf("恢复后的响应：%v", result)
	}
	saved, err := plan.Load(w.config)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"claude", "other"} {
		if got := saved.Rules[id].Stages; len(got) != 1 || !slices.Equal(got[0], []string{"new", "second"}) {
			t.Errorf("%s 没有使用本轮最快的节点：%v", id, got)
		}
	}
	if !isDirect(saved.Rules["cn"]) || saved.LeadOf(plan.LAN) != "cn" || saved.LeadOf(plan.Gemini) != "claude" {
		t.Errorf("默认分行或直连未恢复：%v", saved.Rules)
	}
	layout, err := saved.EditorLayout()
	if err != nil || !reflect.DeepEqual(saved.Destinations, w.body.Destinations) ||
		len(saved.Destinations) != 1 || !slices.Contains(layout.Library, custom) || !slices.Contains(layout.Library, plan.Grok) {
		t.Fatalf("自定义目的地或目标库丢失：%v，%v，%v", saved.Destinations, layout.Library, err)
	}
}

func TestRestoreDefaultUsesCompletedProbesAtDeadline(t *testing.T) {
	root := t.TempDir()
	gateway := filepath.Join(root, "gateway")
	script := `#!/bin/sh
[ "$1" = check ] && exit 0
if grep -q '"server_port":[[:space:]]*2222' "$2"; then
  printf '[{"code":200,"seconds":0.02,"body":"loc=JP\\n"}]'
else
  exec /bin/sleep 30
fi
`
	if err := os.WriteFile(gateway, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	w := &routingWindow{gateway: gateway, config: filepath.Join(root, "singbox.json"),
		exits: map[string]string{"slow": "JP"}, delays: map[string]int{"slow": 1}}
	for id, port := range map[string]int{"slow": 1111, "fast": 2222} {
		w.body.Nodes = append(w.body.Nodes, plan.Node{ID: id, Name: id, Kind: "socks",
			Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": port}})
	}
	w.hash, _ = savedHash(w.config)
	started := make(chan struct{}, 1)
	listen(func(payload map[string]any) {
		if pending, ok := payload["pending"].(map[string]bool); ok && pending[plan.Direct] {
			select {
			case started <- struct{}{}:
			default:
			}
		}
	})
	t.Cleanup(func() { listen(nil) })
	t.Cleanup(w.processes.stop)
	background := make(chan bool, 1)
	go func() { background <- w.measureNodes(true) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("后台节点检测未启动")
	}
	// 快节点要起一个子进程，检查在满载时也得留足时间，慢节点则一直等到截止。
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if message := w.restoreDefault(ctx); message != "线路已保存，等待网关加载" {
		t.Fatal(message)
	}
	select {
	case completed := <-background:
		if completed {
			t.Error("后台检测未让出恢复默认的探测时段")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("后台检测未取消")
	}
	if got := w.body.Rules["other"].Stages; len(got) != 1 || !slices.Equal(got[0], []string{"fast"}) || len(w.pending) != 0 {
		t.Fatalf("超时时未保留已完成的检测结果，线路 %v，待检测 %v", got, w.pending)
	}
}
