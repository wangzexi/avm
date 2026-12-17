package plan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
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

func TestMergeKeepsFileImportsAndOtherSubscriptionsIndependent(t *testing.T) {
	p := Plan{Nodes: []Node{{ID: "file", Name: "HK", Kind: "trojan"}, {ID: "theirs", Name: "US", Kind: "trojan", Source: "other"}}}
	p.Merge("https://sub.example/a", []Node{{Name: "HK", Kind: "trojan"}})
	if len(p.Nodes) != 3 || p.Nodes[0].ID != "file" || p.Nodes[0].Source != "" || p.Nodes[1].ID != "theirs" || p.Nodes[2].Source != SourceID("https://sub.example/a") {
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

func TestUnsubscribeTakesEveryNodeAndNeverShortensARoute(t *testing.T) {
	p := Plan{}
	node := func(name string) Node {
		return Node{Name: name, Kind: "socks", Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1080}}
	}
	// 固定时钟，让两份订阅的首个节点在同一时刻导入。
	synctest.Test(t, func(t *testing.T) {
		p.Merge("https://a.example/s?token=secret", []Node{node("HK"), node("US")})
		p.Merge("https://b.example/s", []Node{node("JP")})
	})
	list := p.Listed()
	if len(list) != 2 || list[0].Name != "a.example" {
		t.Fatalf("%+v", list)
	}
	hk, jp := p.Nodes[0].ID, p.Nodes[2].ID
	if hk == jp {
		t.Fatalf("两份订阅的节点共用了 ID %q", hk)
	}
	p.Rules = map[string]Rule{
		// Two hops, one of which goes: exiting by the other would be elsewhere.
		"claude": {Stages: [][]string{{jp}, {hk}}},
		// A hop with another node keeps working.
		"other": {Stages: [][]string{{hk, jp}}},
		"cn":    {Stages: [][]string{{Direct}}},
	}
	if _, err := p.Compile(); err != nil {
		t.Fatalf("合并后的线路无法保存：%v", err)
	}
	removed, blocked := p.Unsubscribe(list[0].ID, nil)
	if removed != 2 || len(p.Nodes) != 1 || p.Nodes[0].ID != jp || !slices.Equal(blocked, []string{"Claude、ChatGPT、Gemini、UDP"}) {
		t.Fatalf("%d %v %+v", removed, blocked, p.Nodes)
	}
	if len(p.Rules["claude"].Stages) != 0 || !reflect.DeepEqual(p.Rules["other"].Stages, [][]string{{jp}}) || !reflect.DeepEqual(p.Rules["cn"].Stages, [][]string{{Direct}}) {
		t.Fatalf("%+v", p.Rules)
	}
	if len(p.Subscriptions) != 1 || p.Link(list[0].ID) != "" || p.Link(list[1].ID) != "https://b.example/s" {
		t.Fatalf("%v", p.Subscriptions)
	}
	data, err := p.Compile()
	if err != nil || strings.Contains(string(data), hk) {
		t.Fatalf("deleted node still configured: %v", err)
	}
	p.Merge("https://a.example/s?token=secret", []Node{node("HK"), node("US")})
	if len(p.Nodes) != 3 || p.Nodes[0].ID != jp {
		t.Fatalf("re-added subscription: %+v", p.Nodes)
	}
}

func TestOwnNodesAreThoseOfNoSubscription(t *testing.T) {
	p := Plan{Nodes: []Node{{ID: "typed", Source: ManualSource}, {ID: "imported"}}}
	p.Merge("https://a.example/s", []Node{{Name: "HK", Kind: "socks"}})
	for _, n := range p.Nodes {
		if want := n.ID == "typed" || n.ID == "imported"; p.Own(n) != want {
			t.Fatalf("%+v", n)
		}
	}
	if removed, _ := p.Delete(func(n Node) bool { return n.ID == "imported" && p.Own(n) }, nil); removed != 1 {
		t.Fatal(removed)
	}
}
