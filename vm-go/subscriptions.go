//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"local.avm/vm/internal/plan"
)

// 设置窗口各自在独立进程里运行，共用刷新时间才能跨窗口节流。
const (
	subscriptionsStamp         = "subscriptions-refreshed"
	subscriptionsEvery         = 24 * time.Hour
	windowSubscriptionsEvery   = 10 * time.Minute
	subscriptionRefreshTimeout = 5 * time.Minute
)

type fetchedNodes struct {
	link  string
	nodes []plan.Node
}

// downloadSubscriptions fetches and reads each link. The problems never repeat
// a link.
func downloadSubscriptions(ctx context.Context, links []string) (downloads []fetchedNodes, problems []string) {
	for _, link := range links {
		if ctx.Err() != nil {
			problems = append(problems, "订阅下载超时或已取消")
			break
		}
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
		downloads = append(downloads, fetchedNodes{link, nodes})
	}
	return downloads, problems
}

// merge is called with w.mu held, inside change.
func (w *routingWindow) merge(downloads []fetchedNodes, drafts map[string]plan.Rule, adding bool) (total plan.Changes) {
	for _, d := range downloads {
		if !adding && w.body.Link(plan.SourceID(d.link)) == "" {
			continue
		}
		changes := w.body.Merge(d.link, d.nodes, w.body.Rules, drafts)
		total.Added += changes.Added
		total.Updated += changes.Updated
		total.Removed += changes.Removed
		total.Kept += changes.Kept
		total.Dropped += changes.Dropped
	}
	return total
}

func (w *routingWindow) refreshSubscriptions(ctx context.Context, interval time.Duration, changed func([]plan.Node)) error {
	stamp := filepath.Join(w.root, subscriptionsStamp)
	if info, err := os.Stat(stamp); err == nil && time.Since(info.ModTime()) < interval {
		return nil
	}
	body, err := plan.Load(w.config)
	if err != nil || len(body.Subscriptions) == 0 {
		return err
	}
	downloads, problems := downloadSubscriptions(ctx, body.Subscriptions)
	if len(downloads) == 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	before := w.body.Nodes
	hash := w.hash
	count := len(downloads)
	original := nodesBySubscription(body.Nodes)
	var sameLinks bool
	if err := w.change(func() {
		sameLinks = slices.Equal(w.body.Subscriptions, body.Subscriptions)
		current := nodesBySubscription(w.body.Nodes)
		// 手动或每日刷新可能已写入同一订阅，晚到的下载不能覆盖它。
		downloads = slices.DeleteFunc(downloads, func(d fetchedNodes) bool {
			id := plan.SourceID(d.link)
			return w.body.Link(id) == "" || nodeHash(current[id]) != nodeHash(original[id])
		})
		w.merge(downloads, nil, false)
	}); err != nil {
		// 网关校验的输出可能包含私有配置。
		return errors.New("没有保存订阅刷新结果")
	}
	if changed != nil && w.hash != hash {
		defer changed(before)
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	if !sameLinks || len(downloads) != count || ctx.Err() != nil {
		return ctx.Err()
	}
	// 两个进程可能下载到相同的节点，并且都无需写入线路配置。
	file, err := os.CreateTemp(w.root, ".subscriptions-refreshed-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), stamp)
}

func nodesBySubscription(nodes []plan.Node) map[string][]plan.Node {
	bySource := make(map[string][]plan.Node)
	for _, n := range nodes {
		bySource[n.Source] = append(bySource[n.Source], n)
	}
	return bySource
}

func (w *routingWindow) refreshAndMeasure(ctx context.Context, log io.Writer) {
	refresh, cancel := context.WithTimeout(ctx, subscriptionRefreshTimeout)
	err := w.refreshSubscriptions(refresh, windowSubscriptionsEvery, w.publishRefreshedNodes)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		fmt.Fprintln(log, "avm-vm-go: subscriptions:", err)
	}
	w.mu.Lock()
	before, hash := w.body.Nodes, w.hash
	if w.reload() == nil && w.hash != hash {
		w.publishRefreshedNodes(before)
	}
	w.mu.Unlock()
	readings := w.detectNodes(ctx, true, false)
	if ctx.Err() != nil || readings == nil {
		return
	}
	// 恢复默认需要有实测可用的代理节点。
	delete(readings.exits, plan.Direct)
	delete(readings.delays, plan.Direct)
	w.mu.Lock()
	w.openingReadings, w.openingMeasured = readings, time.Now()
	w.mu.Unlock()
}

func (w *routingWindow) publishRefreshedNodes(before []plan.Node) {
	known := make(map[string]bool, len(w.body.Nodes))
	for _, n := range w.body.Nodes {
		known[n.ID] = true
	}
	// 草稿保存可能晚于节点库更新，仍要识别页面此前显示的节点。
	w.refreshRemoved = slices.DeleteFunc(append(w.refreshRemoved, before...), func(n plan.Node) bool {
		skip := known[n.ID] || w.body.Link(n.Source) == ""
		known[n.ID] = true
		return skip
	})
	w.publish(actionSubscriptionsRefreshed, "")
}

// keepSubscriptionsFresh runs while the guest does. A failure is tried again
// the next hour.
func keepSubscriptionsFresh(w *routingWindow, done <-chan struct{}) {
	wait := time.NewTimer(2 * time.Minute)
	defer wait.Stop()
	for {
		select {
		case <-done:
			return
		case <-wait.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), subscriptionRefreshTimeout)
		if err := w.refreshSubscriptions(ctx, subscriptionsEvery, nil); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go: subscriptions:", err)
		}
		cancel()
		wait.Reset(time.Hour)
	}
}
