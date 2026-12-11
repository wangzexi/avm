package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMeasureFollowsRulesAndNeverFallsBack(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ip=203.0.113.7") }))
	defer site.Close()
	dead, ordinary := startSocks(t), startSocks(t)
	dead.remap, ordinary.remap = site.Listener.Addr().String(), site.Listener.Addr().String()
	if err := dead.listener.Close(); err != nil {
		t.Fatal(err)
	}
	config, err := ParseConfig([]byte(fmt.Sprintf(`{
		"outbounds":[%s,%s],
		"route":{"rules":[{"domain_suffix":["ai.example"],"outbound":"ai"},
			{"domain_suffix":["off.example"],"outbound":"avm-block"}],"final":"ordinary"},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}
	}`, planTestSOCKS(t, dead.addr, "ai"), planTestSOCKS(t, ordinary.addr, "ordinary"))))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	got := measureSites(context.Background(), exit, []string{"http://www.example/", "http://ai.example/", "http://off.example/"})
	if got[0].Code != 200 || got[0].Body != "ip=203.0.113.7" || got[0].Seconds <= 0 {
		t.Errorf("the working route: %+v", got[0])
	}
	if got[1].Code != 0 || got[2].Code != 0 {
		t.Errorf("a dead or blocked route answered: %+v", got[1:])
	}
	if seen := ordinary.seen(); len(seen) != 1 || seen[0] != "www.example:80" {
		t.Errorf("default exit saw %v", seen)
	}
}
