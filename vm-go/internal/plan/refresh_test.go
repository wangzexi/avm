package plan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMergeKeepsRoutesWorkingAcrossRefresh(t *testing.T) {
	node := func(name, server string) Node {
		return Node{Name: name, Kind: "trojan", Dial: map[string]any{"type": "trojan", "server": server}}
	}
	const link = "https://sub.example/a"
	p := Plan{}
	p.Merge(link, []Node{node("HK", "192.0.2.1"), node("US", "192.0.2.2"), node("JP", "192.0.2.3")})
	if len(p.Nodes) != 3 || len(p.Subscriptions) != 1 {
		t.Fatalf("first import: %+v", p)
	}
	hk, us := p.Nodes[0].ID, p.Nodes[1].ID
	// HK moved, US and JP are gone, SG is new. Only US is on a route.
	got := p.Merge(link, []Node{node("HK", "192.0.2.9"), node("SG", "192.0.2.4")},
		map[string]Rule{"other": {Stages: [][]string{{us}}}})
	if got != (Changes{Added: 1, Updated: 1, Removed: 1, Kept: 1}) {
		t.Fatalf("changes: %+v", got)
	}
	if p.Nodes[0].ID != hk || p.Nodes[0].Dial["server"] != "192.0.2.9" {
		t.Fatalf("a renamed address lost its identity: %+v", p.Nodes[0])
	}
	if p.Nodes[1].ID != us || !p.Nodes[1].Missing {
		t.Fatalf("a node in use was dropped: %+v", p.Nodes)
	}
	if len(p.Nodes) != 3 || len(p.Subscriptions) != 1 {
		t.Fatalf("after refresh: %+v", p)
	}
}

func TestMergeAdoptsFileImportsAndLeavesOtherSubscriptions(t *testing.T) {
	p := Plan{Nodes: []Node{{ID: "file", Name: "HK", Kind: "trojan"}, {ID: "theirs", Name: "US", Kind: "trojan", Source: "other"}}}
	p.Merge("https://sub.example/a", []Node{{Name: "HK", Kind: "trojan"}})
	if len(p.Nodes) != 2 || p.Nodes[0].ID != "file" || p.Nodes[0].Source == "" || p.Nodes[1].ID != "theirs" {
		t.Fatalf("%+v", p.Nodes)
	}
	before := len(p.Nodes)
	p.Merge("https://sub.example/a", nil)
	if len(p.Nodes) != before {
		t.Fatal("an empty download removed nodes")
	}
}

func TestFetchNeverRepeatsTheLinkInErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "secret" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("body\n"))
	}))
	defer server.Close()
	if got, err := Fetch(context.Background(), server.URL+"/s?token=secret"); err != nil || got != "body" {
		t.Fatalf("%q %v", got, err)
	}
	for _, link := range []string{server.URL + "/s?token=wrong-secret", "http://127.0.0.1:1/s?token=secret", "file:///etc/hosts?token=secret"} {
		_, err := Fetch(context.Background(), link)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", link, err)
		}
	}
}

func TestUnsubscribeKeepsOnlyNodesInUse(t *testing.T) {
	p := Plan{}
	p.Merge("https://a.example/s?token=secret", []Node{{Name: "HK", Kind: "trojan"}, {Name: "US", Kind: "trojan"}})
	p.Merge("https://b.example/s", []Node{{Name: "JP", Kind: "trojan"}})
	list := p.Listed()
	if len(list) != 2 || list[0].Name != "a.example" || list[0].Count != 2 || list[1].Count != 1 {
		t.Fatalf("%+v", list)
	}
	hk := p.Nodes[0].ID
	got := p.Unsubscribe(list[0].ID, map[string]Rule{"other": {Stages: [][]string{{hk}}}})
	if got != (Changes{Removed: 1, Kept: 1}) || len(p.Nodes) != 2 || p.Nodes[0].ID != hk || !p.Nodes[0].Missing {
		t.Fatalf("%+v %+v", got, p.Nodes)
	}
	if len(p.Subscriptions) != 1 || p.Link(list[0].ID) != "" || p.Link(list[1].ID) != "https://b.example/s" {
		t.Fatalf("%v", p.Subscriptions)
	}
}
