//go:build darwin && arm64

package main

/*
#include <stdlib.h>
#include "desktop.h"
*/
import "C"

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

//go:embed network_plan.html
var planHTML string

// routingWindow is the state of the avm-network process: the layout being
// edited and the hash of the saved configuration it was loaded from.
type routingWindow struct {
	root, gateway, config, home string
	// attached means a running VM opened the window.
	attached bool
	// firstRun means there is no guest yet and the window starts by making one.
	firstRun bool
	creation creation

	mu   sync.Mutex
	body plan.Plan
	hash string
	// exits maps a node to the country it leaves from; pending are the nodes
	// being looked at. detection lets one round run at a time.
	exits     map[string]string
	pending   map[string]bool
	detection sync.Mutex
}

func (w *routingWindow) handle(action int, input string) error {
	// Measuring waits on the guest, so it must not block editing.
	if action == C.avmActionProbe {
		w.probe(input)
		return nil
	}
	if action == C.avmActionTrace {
		w.follow(input)
		return nil
	}
	if action == C.avmActionSubscribe {
		w.subscribe(input)
		return nil
	}
	if action == C.avmActionSetup {
		return w.setupAction(input)
	}
	if action == C.avmActionImage {
		w.create(input)
		return nil
	}
	if action == C.avmActionSettings || action == C.avmActionAddShare {
		return w.settingsAction(action, input)
	}
	if action == C.avmActionReady {
		// After the page has been sent the nodes.
		defer func() {
			go w.detect(false)
			if w.firstRun {
				go w.show(idle(w.root, false))
			}
		}()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	message := ""
	switch action {
	case C.avmActionOpen:
		return w.open()
	case C.avmActionSave:
		message = w.save(input)
	}
	w.publish(action, message)
	return nil
}

// probe measures one rule. The page includes its rules when they have not been
// applied yet, and the route they describe is tried instead of the live one.
func (w *routingWindow) probe(input string) {
	var request struct {
		ID    string               `json:"id"`
		Rules map[string]plan.Rule `json:"rules"`
	}
	if len(input) > 64<<10 || json.Unmarshal([]byte(input), &request) != nil {
		return
	}
	var result reading
	message := ""
	if request.Rules == nil {
		result = w.measure(request.ID)
	} else if tried, err := w.try(request.ID, request.Rules); err != nil {
		message = err.Error()
	} else {
		result = tried
	}
	send(map[string]any{"action": C.avmActionProbe, "probe": request.ID, "ms": result.MS, "ip": result.IP, "loc": result.Loc, "sites": result.Sites, "message": message})
}

// savedHash identifies the saved configuration; a missing one hashes as empty
// so that a first save can still detect a concurrent writer.
func savedHash(path string) (string, error) {
	data, err := profile.ReadConfig(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return profile.Hash(data), nil
}

func (w *routingWindow) open() error {
	before, err := savedHash(w.config)
	if err != nil {
		return err
	}
	body, err := plan.Load(w.config)
	if err != nil {
		return err
	}
	if after, err := savedHash(w.config); err != nil || before != after {
		return errors.New("线路正在变更，请重新打开")
	}
	w.body, w.hash = body, before
	w.exits = loadExits(w.root)
	page := C.CString(planHTML)
	defer C.free(unsafe.Pointer(page))
	C.avmDesktopPlanOpen(page)
	return nil
}

func (w *routingWindow) save(input string) string {
	if len(input) > 64<<10 {
		return "线路配置太长"
	}
	var rules map[string]plan.Rule
	if json.Unmarshal([]byte(input), &rules) != nil || rules == nil {
		return "线路配置无效"
	}
	w.body.Rules = rules
	data, err := w.body.Compile()
	if err == nil {
		err = saveProxyIf(w.gateway, w.config, data, &w.hash)
	}
	if err != nil {
		return err.Error()
	}
	w.hash = profile.Hash(data)
	return "线路已保存，等待网关加载"
}

// subscribe adds a new link, updates or removes a saved one by ID, or with
// neither updates them all. The page sends its unsaved rules so that nodes it uses are not deleted.
// Downloading happens outside the lock so the page stays responsive.
func (w *routingWindow) subscribe(input string) {
	var request struct {
		Link   string               `json:"link"`
		ID     string               `json:"id"`
		Remove bool                 `json:"remove"`
		Rules  map[string]plan.Rule `json:"rules"`
	}
	if len(input) > 64<<10 || json.Unmarshal([]byte(input), &request) != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.publish(C.avmActionSubscribe, "订阅请求无效")
		return
	}
	if request.Remove {
		w.mu.Lock()
		defer w.mu.Unlock()
		changes := w.body.Unsubscribe(request.ID, w.body.Rules, request.Rules)
		message := fmt.Sprintf("已删除订阅和 %d 个节点。点「应用」生效。", changes.Removed)
		if changes.Kept > 0 {
			message += fmt.Sprintf("%d 个在用节点暂时保留。", changes.Kept)
		}
		w.publish(C.avmActionSubscribe, message)
		return
	}
	links := []string{strings.TrimSpace(request.Link)}
	if links[0] == "" {
		w.mu.Lock()
		if request.ID != "" {
			links = []string{w.body.Link(request.ID)}
		} else {
			links = append([]string(nil), w.body.Subscriptions...)
		}
		w.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var total plan.Changes
	var problems []string
	loaded := false
	for _, link := range links {
		content, err := plan.Fetch(ctx, link)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		nodes, _ := plan.ParseSubscription(ctx, content, plan.Resolve)
		if len(nodes) == 0 {
			problems = append(problems, "订阅里没有可用的节点")
			continue
		}
		loaded = true
		w.mu.Lock()
		changes := w.body.Merge(link, nodes, w.body.Rules, request.Rules)
		w.mu.Unlock()
		total.Added += changes.Added
		total.Updated += changes.Updated
		total.Removed += changes.Removed
		total.Kept += changes.Kept
	}
	message := strings.Join(problems, "；")
	changed := total != (plan.Changes{})
	if changed {
		message = fmt.Sprintf("新增 %d，更新 %d，移除 %d 个节点。点「应用」生效。", total.Added, total.Updated, total.Removed)
		if total.Kept > 0 {
			message += fmt.Sprintf("%d 个在用节点已不在订阅里，暂时保留。", total.Kept)
		}
		if len(problems) > 0 {
			message += strings.Join(problems, "；")
		}
	}
	w.mu.Lock()
	w.publish(C.avmActionSubscribe, message)
	w.mu.Unlock()
	if loaded {
		w.detect(true)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.autoFill(request.Rules)
	}
}

// autoFill routes and applies a first subscription, so pasting the link is all
// it takes to get online.
func (w *routingWindow) autoFill(drafts map[string]plan.Rule) {
	before := w.body.Rules
	if !w.body.AutoFill(drafts, w.exits) {
		return
	}
	data, err := w.body.Compile()
	if err == nil {
		err = saveProxyIf(w.gateway, w.config, data, &w.hash)
	}
	if err != nil {
		w.body.Rules = before
		w.publish(C.avmActionSave, "自动分流没有保存成功："+err.Error())
		return
	}
	w.hash = profile.Hash(data)
	w.publish(C.avmActionSave, "线路已保存，已经按节点自动分好")
}

// publish sends the page the gateway state and, except for the periodic status
// poll, the nodes and rules. Node credentials never reach the page.
func (w *routingWindow) publish(action int, message string) {
	state := "网关状态未知"
	var selected map[string]string
	applied := false
	if gateway, err := profile.ReadStatus(filepath.Dir(w.config)); err == nil {
		switch {
		case gateway.State == "blocked":
			state = "网关已阻断"
		case !configMatches(w.config, gateway.AppliedHash):
			state = "等待网关应用配置"
		default:
			state = "网关已加载当前配置"
			applied, selected = true, gateway.Selected
		}
	}
	payload := map[string]any{"action": action, "message": message, "state": state, "applied": applied, "selected": selected}
	if action != C.avmActionStatus {
		nodes := []plan.Node{{ID: plan.Direct, Name: "直连", Kind: "direct"}}
		known := map[string]plan.Node{}
		for _, n := range w.body.Nodes {
			nodes = append(nodes, plan.Node{ID: n.ID, Name: n.Name, Kind: n.Kind, Missing: n.Missing})
			known[n.ID] = n
		}
		rules := map[string]plan.Rule{}
		for id, rule := range w.body.Rules {
			rules[id] = plan.Rule{Stages: rule.Hops(known), Disabled: rule.Disabled}
		}
		payload["nodes"], payload["rules"], payload["presets"] = nodes, rules, plan.Presets
		payload["exits"], payload["pending"] = w.exits, w.pending
		// The links themselves never reach the page.
		payload["subscriptions"] = w.body.Listed()
		if action == C.avmActionReady && w.body.Outdated(w.config) {
			payload["stale"], payload["message"] = true, "分流名单已更新，点「应用」生效。"
		}
	}
	send(payload)
}

var listening struct {
	sync.Mutex
	to func(map[string]any)
}

// listen takes what would go to the page, for the command line, which has none.
func listen(to func(map[string]any)) {
	listening.Lock()
	defer listening.Unlock()
	listening.to = to
}

func send(payload map[string]any) {
	listening.Lock()
	defer listening.Unlock()
	if listening.to != nil {
		listening.to(payload)
		return
	}
	data, _ := json.Marshal(payload)
	value := C.CString(string(data))
	defer C.free(unsafe.Pointer(value))
	C.avmDesktopPlanUpdate(value)
}
