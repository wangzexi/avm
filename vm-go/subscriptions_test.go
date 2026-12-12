//go:build darwin && arm64

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"local.avm/vm/internal/plan"
)

func TestSubscriptionsAreRefreshedOnceADayAndKeepTheirNames(t *testing.T) {
	list := "trojan://pw@127.0.0.1:443#HK"
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = io.WriteString(out, list)
	}))
	defer server.Close()
	root := t.TempDir()
	config := filepath.Join(root, "singbox.json")
	listen(func(map[string]any) {})
	defer listen(nil)

	window := &routingWindow{root: root, gateway: "/usr/bin/true", config: config}
	var err error
	if window.hash, err = savedHash(config); err != nil {
		t.Fatal(err)
	}
	if err := window.change(func() {
		window.body.Merge(server.URL, []plan.Node{{Name: "old", Kind: "trojan", Dial: map[string]any{"type": "trojan"}}})
		window.body.Rename(plan.SourceID(server.URL), "  家里的 ")
	}); err != nil {
		t.Fatal(err)
	}

	daily := &routingWindow{root: root, gateway: "/usr/bin/true", config: config}
	for range 2 {
		if err := daily.refreshSubscriptions(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := plan.Load(config)
	if err != nil {
		t.Fatal(err)
	}
	if asked != 1 || len(saved.Nodes) != 1 || saved.Nodes[0].Name != "HK" {
		t.Fatalf("asked %d times, nodes %+v", asked, saved.Nodes)
	}
	if listed := saved.Listed(); len(listed) != 1 || listed[0].Name != "家里的" {
		t.Fatalf("%+v", listed)
	}

	// The window read the file before the refresh; renaming must not undo it.
	window.subscribe(`{"rename":true,"id":"` + plan.SourceID(server.URL) + `","name":""}`)
	saved, _ = plan.Load(config)
	if saved.Nodes[0].Name != "HK" || saved.Listed()[0].Name == "家里的" {
		t.Fatalf("%+v %+v", saved.Nodes, saved.Listed())
	}
	if _, err := os.Stat(filepath.Join(root, subscriptionsStamp)); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshDoesNotRestoreDeletedSubscription(t *testing.T) {
	const link = "http://127.0.0.1:1"
	window := &routingWindow{}
	downloads := []fetchedNodes{{link, []plan.Node{{Name: "HK", Kind: "trojan"}}}}
	window.merge(downloads, nil, true)
	window.body.Unsubscribe(plan.SourceID(link), nil)
	if changes := window.merge(downloads, nil, false); changes != (plan.Changes{}) || len(window.body.Subscriptions) != 0 || len(window.body.Nodes) != 0 {
		t.Fatalf("refresh restored deleted subscription: %+v, %+v", changes, window.body)
	}
}

func TestSubscriptionMergeCountsDroppedNodes(t *testing.T) {
	window := &routingWindow{}
	window.body.Add(make([]plan.Node, 300))
	downloads := []fetchedNodes{
		{"http://127.0.0.1:1", []plan.Node{{Name: "HK"}}},
		{"http://127.0.0.1:2", []plan.Node{{Name: "JP"}}},
	}
	if changes := window.merge(downloads, nil, true); changes.Dropped != 2 {
		t.Fatalf("merge changes: %+v", changes)
	}
}

func TestPartialSubscriptionRefreshMergesWithoutStamping(t *testing.T) {
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	http.DefaultClient = &http.Client{Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/failed" {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("trojan://pw@127.0.0.1:443#HK")),
		}, nil
	})}
	root := t.TempDir()
	config := filepath.Join(root, "singbox.json")
	body := plan.Plan{Subscriptions: []string{"http://127.0.0.1/ok", "http://127.0.0.1/failed"}}
	data, err := body.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	window := &routingWindow{root: root, config: config, gateway: "/usr/bin/true"}
	if err := window.refreshSubscriptions(context.Background()); err == nil {
		t.Fatal("refresh reported success despite a failed subscription")
	}
	if _, err := os.Stat(filepath.Join(root, subscriptionsStamp)); !os.IsNotExist(err) {
		t.Fatalf("partial refresh advanced the stamp: %v", err)
	}
	saved, err := plan.Load(config)
	if err != nil || len(saved.Nodes) != 1 || saved.Nodes[0].Name != "HK" {
		t.Fatalf("successful download was not saved: %+v, %v", saved, err)
	}
}
