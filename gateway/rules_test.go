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
	// The split-off rules come from their own maintained lists, and the AI list
	// contains both, which is why they must be matched first.
	for set, domains := range map[string]map[string]bool{
		"geosite-openai.srs":          {"chatgpt.com": true, "cdn.oaistatic.com": true, "api.openai.com": true, "claude.ai": false, "gemini.google.com": false},
		"geosite-anthropic.srs":       {"claude.ai": true, "api.anthropic.com": true, "chatgpt.com": false, "gemini.google.com": false},
		"geosite-xai.srs":             {"x.ai": true, "grok.com": true, "chatgpt.com": false, "claude.ai": false},
		"geosite-google-deepmind.srs": {"gemini.google.com": true, "aistudio.google.com": true, "generativelanguage.googleapis.com": true, "chatgpt.com": false, "www.google.com": false},
	} {
		for domain, want := range domains {
			if got := match(set, adapter.InboundContext{Domain: domain}); got != want {
				t.Errorf("%s in %s: %v, want %v", domain, set, got, want)
			}
			if want && !match("geosite-category-ai-!cn.srs", adapter.InboundContext{Domain: domain}) {
				t.Errorf("%s is in %s but not in the AI list", domain, set)
			}
		}
	}
	// The rules the user can drag in; each must hold the site it is measured with.
	for set, domain := range map[string]string{"google": "www.google.com", "youtube": "www.youtube.com", "apple": "www.apple.com", "microsoft": "www.microsoft.com", "github": "github.com", "telegram": "telegram.org", "twitter": "x.com", "netflix": "www.netflix.com"} {
		if !match("geosite-"+set+".srs", adapter.InboundContext{Domain: domain}) {
			t.Errorf("%s is not in %s", domain, set)
		}
		if match("geosite-"+set+".srs", adapter.InboundContext{Domain: "claude.ai"}) {
			t.Errorf("claude.ai is in %s", set)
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
