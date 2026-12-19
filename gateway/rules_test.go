package main

import (
	"bytes"
	"context"
	"net/netip"
	"strings"
	"testing"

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
	// Each AI service has its own maintained list.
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

func TestStartExitLoadsNestedBundledRuleSets(t *testing.T) {
	config, err := ParseConfig([]byte(`{
		"route":{"rules":[{"type":"logical","mode":"or","rules":[
			{"rule_set":"avm-geosite-gemini"},{"rule_set":["avm-geoip-cn"]}
		],"outbound":"avm-block"}]},
		"dns":{"rules":[{"type":"logical","mode":"or","rules":[
			{"rule_set":["avm-geosite-openai","avm-geosite-anthropic"]}
		],"action":"reject"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	router := exit.instance.Router()
	for tag, domain := range map[string]string{
		"avm-geosite-gemini":    "gemini.google.com",
		"avm-geosite-openai":    "chatgpt.com",
		"avm-geosite-anthropic": "claude.ai",
	} {
		set, found := router.RuleSet(tag)
		if !found || !set.Match(&adapter.InboundContext{Domain: domain}) ||
			set.Match(&adapter.InboundContext{Domain: "unrelated.example"}) {
			t.Errorf("%s did not load the expected list for %s", tag, domain)
		}
	}
	geoIP, found := router.RuleSet("avm-geoip-cn")
	if !found {
		t.Fatal("missing domestic GeoIP rule set")
	}
	for address, want := range map[string]bool{"223.5.5.5": true, "192.0.2.7": false} {
		metadata := adapter.InboundContext{}
		metadata.Destination.Addr = netip.MustParseAddr(address)
		if got := geoIP.Match(&metadata); got != want {
			t.Errorf("GeoIP match for %s = %v, want %v", address, got, want)
		}
	}
}

func TestLegacyAIRuleSetRemainsAvailable(t *testing.T) {
	config, err := ParseConfig([]byte(`{"dns":{"rules":[{"rule_set":["avm-geosite-ai"],"server":"avm-dns"}]},"route":{"rules":[{"rule_set":"avm-geosite-ai","outbound":"avm-block"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	if _, ok := exit.instance.Router().RuleSet("avm-geosite-ai"); !ok {
		t.Fatal("legacy AI rule set is missing")
	}
}

func TestBundledRuleSetLoadingRejectsUnknownAndExternalSets(t *testing.T) {
	const unknown = "avm-geosite-unknown"
	for _, tc := range []struct {
		name, document, want string
		duringStart          bool
	}{
		{"unknown route set", `{"route":{"rules":[{"type":"logical","mode":"or","rules":[
			{"rule_set":"avm-geosite-unknown"}
		],"outbound":"avm-block"}]}}`, unknown, true},
		{"unknown DNS set", `{"dns":{"rules":[{"type":"logical","mode":"or","rules":[
			{"rule_set":["avm-geosite-unknown"]}
		],"action":"reject"}]}}`, unknown, true},
		{"external set", `{"route":{"rule_set":[{"type":"remote","tag":"external","format":"binary",
			"url":"http://127.0.0.1:1/external.srs"}]}}`, "rule_set", false},
		{"nested DNS GeoIP", `{"dns":{"rules":[{"type":"logical","mode":"or","rules":[
			{"rule_set":["avm-geosite-openai","avm-geoip-cn"]}
		],"action":"reject"}]}}`, "avm-geoip-cn", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig([]byte(tc.document))
			if tc.duringStart {
				if err != nil {
					t.Fatalf("ParseConfig: %v", err)
				}
				var exit *SingExit
				exit, err = StartExit(context.Background(), cfg)
				if err == nil {
					exit.Close()
				}
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("loading error = %v, want %q", err, tc.want)
			}
		})
	}
}
