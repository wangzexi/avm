package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTraceReportsTheRouteTaken(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer site.Close()
	proxy := startSocks(t)
	proxy.remap = site.Listener.Addr().String()
	start := func(t *testing.T) *SingExit {
		config, err := ParseConfig([]byte(fmt.Sprintf(`{
			"outbounds":[%s],
			"route":{"rules":[{"domain_suffix":["off.example"],"outbound":"avm-block"}],"final":"ordinary"},
			"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}
		}`, planTestSOCKS(t, proxy.addr, "ordinary"))))
		if err != nil {
			t.Fatal(err)
		}
		exit, err := StartExit(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(exit.Close)
		return exit
	}
	through, err := trace(context.Background(), start(t), "http://www.example/")
	if err != nil || !through.Routed || through.Outbound != "ordinary" || through.Rule != "" || through.Code != 200 {
		t.Errorf("the default route: %+v %v", through, err)
	}
	blocked, err := trace(context.Background(), start(t), "http://off.example/")
	if err != nil || blocked.Outbound != "avm-block" || !strings.Contains(blocked.Rule, "off.example") || blocked.Code != 0 {
		t.Errorf("the blocked route: %+v %v", blocked, err)
	}
	private, err := trace(context.Background(), start(t), "http://192.168.1.1/")
	if err != nil || private.Routed || private.Code != 0 {
		t.Errorf("a private address with no LAN route: %+v %v", private, err)
	}
	if seen := proxy.seen(); len(seen) != 1 {
		t.Errorf("only the default route may reach the proxy: %v", seen)
	}
}

func TestTraceUsesTheMemberItReports(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer site.Close()
	dead, alive := startSocks(t), startSocks(t)
	alive.remap = site.Listener.Addr().String()
	if err := dead.listener.Close(); err != nil {
		t.Fatal(err)
	}
	config, err := ParseConfig([]byte(fmt.Sprintf(`{
		"outbounds":[%s,%s,{"type":"urltest","tag":"auto","outbounds":["dead","alive"],"url":"http://probe.example/","interval":"45s"}],
		"route":{"final":"auto"},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}
	}`, planTestSOCKS(t, dead.addr, "dead"), planTestSOCKS(t, alive.addr, "alive"))))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := startTrace(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	got, err := trace(context.Background(), exit, "http://www.example/")
	if err != nil || got.Outbound != "auto" || got.Selected != "alive" || got.Code != http.StatusNoContent {
		t.Errorf("the working member: %+v %v", got, err)
	}
}
