//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"local.avm/vm/internal/plan"
)

// Subscriptions are refreshed once a day, so their nodes do not go stale. The
// stamp's time is when that last worked; it is apart from the configuration so
// that noting it does not touch the gateway.
const (
	subscriptionsStamp = "subscriptions-refreshed"
	subscriptionsEvery = 24 * time.Hour
)

type fetchedNodes struct {
	link  string
	nodes []plan.Node
}

// downloadSubscriptions fetches and reads each link. The problems never repeat
// a link.
func downloadSubscriptions(ctx context.Context, links []string) (downloads []fetchedNodes, problems []string) {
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

// refreshSubscriptions updates every subscription if a day has gone by since
// that last worked. Nodes a route uses stay, as with updating by hand.
func (w *routingWindow) refreshSubscriptions(ctx context.Context) error {
	stamp := filepath.Join(w.root, subscriptionsStamp)
	if info, err := os.Stat(stamp); err == nil && time.Since(info.ModTime()) < subscriptionsEvery {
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
	// change reads the file, as it is now that the downloads are over.
	w.hash = ""
	if err := w.change(func() {
		w.merge(downloads, nil, false)
	}); err != nil {
		return err
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	return replaceFile(stamp, nil)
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		if err := w.refreshSubscriptions(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go: subscriptions:", err)
		}
		cancel()
		wait.Reset(time.Hour)
	}
}
