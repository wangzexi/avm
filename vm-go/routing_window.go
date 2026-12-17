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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
)

//go:embed network_plan.html
var planHTML string

// pageHTML lets a development build show the page from disk, so editing the
// page only needs the settings window reopened, not a rebuild.
func pageHTML() string {
	if path := os.Getenv("AVM_DEV_PAGE"); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			return string(data)
		}
	}
	return planHTML
}

// routingWindow is the state of the avm-network process: the layout being
// edited and the hash of the saved configuration it was loaded from.
type routingWindow struct {
	root, gateway, config, home string
	// attached means a running VM opened the window.
	attached bool
	// firstRun means there is no guest yet and the window starts by making one.
	firstRun  bool
	creation  creation
	processes windowProcesses

	mu                  sync.Mutex
	body                plan.Plan
	hash                string
	previewDestinations atomic.Pointer[[]plan.Destination]
	// exits maps a node to the country it leaves from; pending are the nodes
	// being looked at.
	exits   map[string]string
	pending map[string]bool
	// delays is how long each node last took to answer, in milliseconds.
	delays          map[string]int
	detection       *nodeDetection
	openingReadings *nodeReadings
	openingMeasured time.Time
	refreshRemoved  []plan.Node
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
	if action == C.avmActionSettings || action == C.avmActionAddShare {
		return w.settingsAction(action, input)
	}
	if action == C.avmActionSave {
		w.editRules(input)
		return nil
	}
	if action == actionReady {
		// After the page has been sent the nodes.
		defer func() {
			w.processes.start(func(ctx context.Context) { w.refreshAndMeasure(ctx, os.Stderr) })
			if w.firstRun {
				go w.show(idle(w.root))
			}
		}()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if action == C.avmActionOpen {
		return w.open()
	}
	w.publish(action, "")
	return nil
}

// probe measures one rule. The page includes its rules when they have not been
// applied yet, and the route they describe is tried instead of the live one.
func (w *routingWindow) probe(input string) {
	var request struct {
		ID    string               `json:"id"`
		Node  string               `json:"node"`
		Rules map[string]plan.Rule `json:"rules"`
	}
	if len(input) > 64<<10 || json.Unmarshal([]byte(input), &request) != nil {
		return
	}
	if request.Node != "" {
		// One node from the list; its result reaches the page like any other.
		w.measureNodes(false, request.Node)
		return
	}
	var result reading
	message := ""
	if request.ID == plan.LAN {
		// The page only asks while that route is direct.
		result = routerDelay()
	} else if request.Rules == nil {
		result = w.probeApplied(request.ID)
	} else if tried, err := w.probeDraft(request.ID, request.Rules); err != nil {
		message = err.Error()
	} else {
		result = tried
	}
	if request.ID != plan.LAN && result.Sites != nil {
		w.mu.Lock()
		layout := w.body
		if request.Rules != nil {
			layout.Rules = request.Rules
		}
		lead := layout.LeadOf(plan.LAN)
		direct := isDirect(layout.Rules[lead])
		w.mu.Unlock()
		// Local network sharing this row is measured with it, last among the sites.
		if lead == request.ID && direct {
			result.Sites = append(result.Sites, routerDelay().MS)
		}
	}
	send(map[string]any{"action": C.avmActionProbe, "probe": request.ID, "ms": result.MS, "sites": result.Sites, "message": message})
}

// savedHash identifies the saved configuration; a missing one hashes as empty
// so that a first save can still detect a concurrent writer.
func savedHash(path string) (string, error) {
	data, err := os.ReadFile(path)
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
	page := C.CString(pageHTML())
	defer C.free(unsafe.Pointer(page))
	C.avmDesktopPlanOpen(page)
	return nil
}

const (
	actionReady                  = C.avmActionReady
	actionLayout                 = 36
	actionRestore                = 37
	actionSubscriptionsRefreshed = 38
	openingMeasurementsMaxAge    = 10 * time.Minute
)

type rulesRequest struct {
	Rules   map[string]plan.Rule `json:"rules"`
	Edit    *plan.LayoutEdit     `json:"edit"`
	Request int                  `json:"request"`
	Default bool                 `json:"default"`
}

func (w *routingWindow) editRules(input string) {
	var request rulesRequest
	message := ""
	switch {
	case len(input) > 64<<10:
		message = "线路配置太长"
	case json.Unmarshal([]byte(input), &request) != nil:
		message = "线路配置无效"
	case request.Edit != nil:
		// 拖拽只用页面带来的草稿，可在网关保存或订阅更新期间照常重画。
		draft := plan.Plan{Rules: request.Rules}
		if destinations := w.previewDestinations.Load(); destinations != nil {
			draft.Destinations = *destinations
		}
		next, note, err := draft.EditLayout(*request.Edit)
		payload := map[string]any{"action": actionLayout, "request": request.Request, "message": note}
		if err == nil && next != nil {
			draft.Rules = next
			var layout plan.EditorLayout
			layout, err = draft.EditorLayout()
			if err == nil {
				payload["layout"] = layout
			}
		}
		if err != nil {
			payload["message"] = err.Error()
		}
		send(payload)
		return
	case request.Default:
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		message := w.restoreDefault(ctx)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.publish(actionRestore, message)
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if message == "" {
		switch {
		case request.Rules == nil:
			message = "线路配置无效"
		default:
			if err := w.change(func() {
				w.body.KeepDraftNodes(w.refreshRemoved, request.Rules)
				w.body.Rules = request.Rules
			}); err != nil {
				message = err.Error()
			} else {
				message = "线路已保存，等待网关加载"
			}
		}
	}
	w.publish(C.avmActionSave, message)
}

func (w *routingWindow) restoreDefault(ctx context.Context) string {
	w.mu.Lock()
	err := w.reload()
	hash := w.hash
	readings := w.openingReadings
	useOpening := readings != nil && len(readings.exits) > 0 && time.Since(w.openingMeasured) < openingMeasurementsMaxAge &&
		readings.nodeHash == nodeHash(w.body.Nodes)
	w.mu.Unlock()
	if err != nil {
		return err.Error()
	}
	if !useOpening {
		readings = w.detectNodes(ctx, true, true)
	}
	if readings == nil || len(readings.exits) == 0 {
		return "节点都没连上，暂时没法恢复默认"
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.reload(); err != nil {
		return err.Error()
	}
	// 订阅更新可能保留节点 ID 却换掉地址，检测期间改过的配置需要重试。
	if w.hash != hash || (!useOpening && readings.hash != hash) {
		return "检测期间线路配置已变更，请重新恢复默认"
	}
	next := plan.Plan{Nodes: w.body.Nodes, Destinations: w.body.Destinations}
	if !next.AutoFill(nil, readings.exits, readings.delays) {
		return "节点都没连上，暂时没法恢复默认"
	}
	before := w.body.Rules
	w.body.Rules = next.Rules
	if err := w.commit(); err != nil {
		w.body.Rules = before
		return err.Error()
	}
	return "线路已保存，等待网关加载"
}

func (w *routingWindow) reload() error {
	current, err := savedHash(w.config)
	if err != nil || current == w.hash {
		return err
	}
	body, err := plan.Load(w.config)
	if err != nil {
		return err
	}
	w.body, w.hash = body, current
	return nil
}

// change edits the plan and saves it, or leaves it as it was. What the node
// list does takes effect at once; w.body.Rules are the applied routes, which
// the page saves shortly after the user stops editing. The file may have moved
// on since it was read, by the daily refresh or the command line, so it is read
// again before editing.
func (w *routingWindow) change(edit func()) error {
	if err := w.reload(); err != nil {
		return err
	}
	before, err := json.Marshal(w.body)
	if err != nil {
		return err
	}
	edit()
	if err := w.commit(); err != nil {
		var body plan.Plan
		if json.Unmarshal(before, &body) == nil {
			w.body = body
		}
		return err
	}
	return nil
}

func (w *routingWindow) commit() error {
	data, err := w.body.Compile()
	if err == nil && profile.Hash(data) == w.hash {
		return nil
	}
	if err == nil {
		err = w.processes.saveProxyIf(w.gateway, w.config, data, &w.hash)
	}
	if err == nil {
		w.hash = profile.Hash(data)
	}
	return err
}

// subscribe adds a new link, updates or removes a saved one by ID, or with
// neither updates them all. The page sends its unsaved rules so that nodes it uses are not deleted.
// Downloading happens outside the lock so the page stays responsive.
func (w *routingWindow) subscribe(input string) {
	var request struct {
		Link   string               `json:"link"`
		ID     string               `json:"id"`
		Remove bool                 `json:"remove"`
		Rename bool                 `json:"rename"`
		Name   string               `json:"name"`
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
		what, removed, blocked := "订阅和", 0, []string(nil)
		err := w.change(func() {
			if w.body.Link(request.ID) != "" {
				removed, blocked = w.body.Unsubscribe(request.ID, request.Rules)
			} else {
				what = ""
				removed, blocked = w.body.Delete(func(n plan.Node) bool { return n.ID == request.ID && w.body.Own(n) }, request.Rules)
			}
		})
		message := fmt.Sprintf("已删除%s %d 个节点。", what, removed)
		if len(blocked) > 0 {
			message += strings.Join(blocked, "、") + " 的线路没有节点了，会阻断。"
		}
		if err != nil {
			message = "没有删除：" + err.Error()
		} else {
			w.refreshRemoved = slices.DeleteFunc(w.refreshRemoved, func(n plan.Node) bool { return n.Source == request.ID })
		}
		w.publish(C.avmActionSubscribe, message)
		return
	}
	if request.Rename {
		w.mu.Lock()
		defer w.mu.Unlock()
		found := false
		message := "已改名。"
		if err := w.change(func() { found = w.body.Rename(request.ID, request.Name) }); err != nil {
			message = "没有改名：" + err.Error()
		} else if !found {
			message = "没有改名：没有这个订阅"
		}
		w.publish(C.avmActionSubscribe, message)
		return
	}
	// Anything but a web address is read as the links of single nodes.
	if typed := strings.TrimSpace(request.Link); typed != "" && !strings.HasPrefix(typed, "http://") && !strings.HasPrefix(typed, "https://") {
		w.addNodes(typed, request.Rules)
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
	downloads, problems := downloadSubscriptions(ctx, links)
	if len(downloads) > 0 {
		w.mu.Lock()
		err := w.change(func() {
			total = w.merge(downloads, request.Rules, strings.TrimSpace(request.Link) != "")
		})
		w.mu.Unlock()
		if err != nil {
			problems = append(problems, "没有保存："+err.Error())
			total = plan.Changes{}
		}
	}
	message := strings.Join(problems, "；")
	changed := total != (plan.Changes{})
	if changed {
		message = fmt.Sprintf("新增 %d，更新 %d，移除 %d 个节点。", total.Added, total.Updated, total.Removed)
		if total.Kept > 0 {
			message += fmt.Sprintf("%d 个在用节点已不在订阅里，暂时保留。", total.Kept)
		}
		if total.Dropped > 0 {
			message += fmt.Sprintf("已达节点上限，省略 %d 个节点。", total.Dropped)
		}
		if len(problems) > 0 {
			message += strings.Join(problems, "；")
		}
	}
	w.mu.Lock()
	w.publish(C.avmActionSubscribe, message)
	w.mu.Unlock()
	if changed {
		w.autoFill(request.Rules, true)
	}
}

// addNodes keeps the nodes written as share links, apart from any subscription.
func (w *routingWindow) addNodes(typed string, drafts map[string]plan.Rule) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	nodes, _ := plan.ParseSubscription(ctx, typed, plan.Resolve)
	w.mu.Lock()
	added := 0
	err := w.change(func() { added = w.body.Add(nodes) })
	message := fmt.Sprintf("新增 %d 个节点。", added)
	if err != nil {
		message, added = "没有保存："+err.Error(), 0
	} else if added == 0 {
		message = "看不懂这个链接。粘贴订阅链接（http 开头）或节点链接（如 ss://）。"
	}
	w.publish(C.avmActionSubscribe, message)
	w.mu.Unlock()
	if added > 0 {
		w.autoFill(drafts, false)
	}
}

// autoFill 让首次导入的节点无需手工分配就能用于线路。
func (w *routingWindow) autoFill(drafts map[string]plan.Rule, all bool) {
	for !w.measureNodes(all) {
		// 恢复默认优先探测，导入仍需完成自己的检测后再分配线路。
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	before := w.body.Rules
	if !w.body.AutoFill(drafts, w.exits, nil) {
		return
	}
	if err := w.commit(); err != nil {
		w.body.Rules = before
		w.publish(C.avmActionSave, "自动分流没有保存成功："+err.Error())
		return
	}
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
		for _, n := range w.body.Nodes {
			nodes = append(nodes, plan.Node{ID: n.ID, Name: n.Name, Kind: n.Kind, Missing: n.Missing, Source: n.Source})
		}
		// 草稿预览独立于保存锁，使用与页面标签同一次发布的目的地。
		destinations := w.body.Destinations
		w.previewDestinations.Store(&destinations)
		payload["nodes"], payload["presets"] = nodes, w.body.Presets()
		if layout, err := w.body.EditorLayout(); err == nil {
			payload["layout"] = layout
		} else if message == "" && action != actionSubscriptionsRefreshed {
			payload["message"] = err.Error()
		}
		payload["exits"], payload["pending"], payload["delays"] = w.exits, w.pending, w.delays
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		payload["router"] = routerAddress(ctx)
		payload["atDefault"] = w.body.IsDefault(w.exits, w.delays)
		// The links themselves never reach the page.
		payload["subscriptions"] = w.body.Listed()
		if action == actionReady && w.body.Outdated(w.config) {
			payload["stale"], payload["message"] = true, "分流名单已更新"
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
