//go:build darwin && arm64

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
