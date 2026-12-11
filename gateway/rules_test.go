package main

import (
	"net/netip"
	"testing"

	"bytes"
	"context"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/srs"
	"github.com/sagernet/sing-box/route/rule"
)

func TestBundledRuleSetsCoverDomesticTraffic(t *testing.T) {
	match := func(file string, metadata adapter.InboundContext) bool {
		data, err := ruleFiles.ReadFile("rules/" + file)
		if err != nil {
			t.Fatal(err)
		}
		set, err := srs.Read(bytes.NewReader(data), false)
		if err != nil {
			t.Fatal(err)
		}
		plain := set.Options
		for _, options := range plain.Rules {
			headless, err := rule.NewHeadlessRule(context.Background(), options)
			if err != nil {
				t.Fatal(err)
			}
			current := metadata
			if headless.Match(&current) {
				return true
			}
		}
		return false
	}
	for domain, want := range map[string]bool{"www.qq.com": true, "i0.hdslb.com": true, "img.alicdn.com": true, "www.zhihu.com": true, "example.cn": true, "api.anthropic.com": false, "www.google.com": false} {
		if got := match("geosite-cn.srs", adapter.InboundContext{Domain: domain}); got != want {
			t.Errorf("%s: domestic=%v, want %v", domain, got, want)
		}
	}
	// The routing page samples these sites to show each rule's route.
	for _, domain := range []string{"www.baidu.com", "www.bilibili.com", "www.taobao.com"} {
		if !match("geosite-cn.srs", adapter.InboundContext{Domain: domain}) {
			t.Errorf("%s: not domestic", domain)
		}
	}
	for domain, want := range map[string]bool{"chatgpt.com": true, "gemini.google.com": true, "www.google.com": false, "github.com": false, "www.youtube.com": false} {
		if got := match("geosite-category-ai-!cn.srs", adapter.InboundContext{Domain: domain}); got != want {
			t.Errorf("%s: ai=%v, want %v", domain, got, want)
		}
	}
	for address, want := range map[string]bool{"223.5.5.5": true, "1.1.1.1": false, "192.168.1.1": false} {
		metadata := adapter.InboundContext{}
		metadata.Destination.Addr = netip.MustParseAddr(address)
		if got := match("geoip-cn.srs", metadata); got != want {
			t.Errorf("%s: domestic=%v, want %v", address, got, want)
		}
	}
}
