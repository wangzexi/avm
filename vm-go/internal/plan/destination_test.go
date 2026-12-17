package plan

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCustomDestinationValidation(t *testing.T) {
	valid := Destination{
		ID: "custom-office", Name: "公司内网",
		Suffix: []string{"Corp.Example.com"}, Domain: []string{"Git.Example.org"},
		CIDR: []string{"10.20.3.4/16", "2001:db8::1/32"},
	}
	compile := func(items ...Destination) ([]byte, error) {
		return (Plan{Destinations: items}).Compile()
	}
	data, err := compile(valid)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "singbox.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := saved.Destinations[0]
	if !slices.Equal(got.Suffix, []string{"corp.example.com"}) ||
		!slices.Equal(got.Domain, []string{"git.example.org"}) ||
		!slices.Equal(got.CIDR, []string{"10.20.0.0/16", "2001:db8::/32"}) ||
		valid.Suffix[0] != "Corp.Example.com" {
		t.Fatalf("规范化结果 %v，输入 %v", got, valid)
	}

	for _, domain := range []string{"*.a.example", ".a.example", "a..example", "a.example.", "-a.example",
		"a-.example", "a b.example", "a\t.example", "a'.example", "a\".example", "a.example:80",
		"https://a.example", "公司.example", "192.0.2.1", strings.Repeat("a", 64) + ".example",
		strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("a", 63)} {
		for _, exact := range []bool{false, true} {
			d := valid
			if exact {
				d.Domain = []string{domain}
			} else {
				d.Suffix = []string{domain}
			}
			if _, err := compile(d); err == nil {
				t.Errorf("接受了非法域名 %q（精确匹配 %v）", domain, exact)
			}
		}
	}
	for _, cidr := range []string{"10.20.0.0", "10.20.0.0/33", "bad/16", " 10.20.0.0/16", "0.0.0.0/0", "::/0", "10.0.0.0/7", "2000::/7", "::ffff:192.0.2.1/120"} {
		d := valid
		d.CIDR = []string{cidr}
		if _, err := compile(d); err == nil {
			t.Errorf("接受了非法或过宽的 IP 段 %q", cidr)
		}
	}
	for _, id := range []string{"claude", "other", "custom-", "custom-A", "custom-a--b", "custom-a b", "custom-" + strings.Repeat("a", 33)} {
		d := valid
		d.ID = id
		if _, err := compile(d); err == nil {
			t.Errorf("接受了非法或保留标识 %q", id)
		}
	}
	for _, name := range []string{"", "  ", "公司\n内网", "公司\u007f内网", strings.Repeat("网", 33), "OTHER", "ChatGPT", "本地网络", "custom-office"} {
		d := valid
		d.Name = name
		if _, err := compile(d); err == nil {
			t.Errorf("接受了非法或保留名称 %q", name)
		}
	}
	d := valid
	d.Name = "另一家公司"
	if _, err := compile(valid, d); err == nil {
		t.Fatal("接受了重复标识")
	}
	d = Destination{ID: "custom-other-office", Name: valid.Name, Suffix: valid.Suffix}
	if _, err := compile(valid, d); err == nil {
		t.Fatal("接受了重复名称")
	}
	if _, err := compile(Destination{ID: valid.ID, Name: valid.Name}); err == nil {
		t.Fatal("接受了空匹配条件")
	}
	d.Domain = slices.Repeat([]string{"git.example.org"}, 63)
	if _, err := compile(d); err != nil {
		t.Fatalf("64 条合法条件被拒绝：%v", err)
	}
	d.CIDR = []string{"192.0.2.0/24"}
	if _, err := compile(d); err == nil {
		t.Fatal("接受了 65 条条件")
	}
	var many []Destination
	for ch := 'a'; len(many) < 33; ch++ {
		name := string([]rune{'a' + (ch-'a')/26, 'a' + (ch-'a')%26})
		many = append(many, Destination{ID: "custom-" + name, Name: "测试" + name, CIDR: []string{"192.0.0.0/8"}})
	}
	if _, err := compile(many[:32]...); err != nil {
		t.Fatalf("32 个合法目的地被拒绝：%v", err)
	}
	if _, err := compile(many...); err == nil {
		t.Fatal("接受了 33 个目的地")
	}
	if err := os.WriteFile(path, []byte(`{"avm_layout":{"destinations":[{"id":"custom-all","name":"全部","cidr":["0.0.0.0/0"]}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("读取时接受了非法配置")
	}
}

func TestCustomDestinationCompilesInRowOrderAndBlocks(t *testing.T) {
	const office = "custom-office"
	p := Plan{
		Destinations: []Destination{{ID: office, Name: "公司内网",
			Suffix: []string{"corp.example.com"}, Domain: []string{"git.example.org"}, CIDR: []string{"192.0.2.0/24"}}},
		Nodes: []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1080}}},
		Rules: map[string]Rule{
			"claude": {Row: 1},
			Grok:     {Row: 3},
			"other":  {Stages: [][]string{{Direct}}},
		},
	}
	layout, err := p.EditorLayout()
	if err != nil || !slices.Contains(layout.Library, office) {
		t.Fatalf("目标库 %v：%v", layout, err)
	}
	before, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	without := p
	without.Destinations = nil
	old, err := without.Compile()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "singbox.json")
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	legacy, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := legacy.Compile()
	if err != nil || !bytes.Equal(old, roundTrip) || bytes.Contains(old, []byte(`"destinations"`)) {
		t.Fatalf("旧配置编译结果变更：%v", err)
	}
	for _, field := range []string{"route", "dns", "outbounds"} {
		get := func(data []byte) json.RawMessage {
			t.Helper()
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			return doc[field]
		}
		if !bytes.Equal(get(old), get(before)) {
			t.Fatalf("目标库里的目的地改变了 %s", field)
		}
	}

	rules, _, err := p.EditLayout(LayoutEdit{Op: "split", ID: office, Target: Grok})
	if err != nil || rules[office].Row != 2 || len(rules[office].Stages) != 0 {
		t.Fatalf("分行应位于 Claude 和 Grok 之间且默认阻断：%v，%v", rules, err)
	}
	p.Rules = rules
	for _, tc := range []struct {
		name                     string
		rule                     Rule
		target, action, resolver string
	}{
		{"empty", rules[office], Block, "reject", ""},
		{"proxy", Rule{Row: 2, Stages: [][]string{{"a"}}}, "plan-custom-office-1-1", "route", "plan-dns-custom-office"},
		{"disabled", Rule{Row: 2, Disabled: true, Stages: [][]string{{"a"}}}, Block, "reject", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.Rules[office] = tc.rule
			data, err := p.Compile()
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Route, DNS struct {
					Final   string
					Rules   []map[string]json.RawMessage
					Servers []struct{ Tag, Detour string }
				}
			}
			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatal(err)
			}
			find := func(rules []map[string]json.RawMessage, field, value string) int {
				return slices.IndexFunc(rules, func(rule map[string]json.RawMessage) bool {
					return bytes.Contains(rule[field], []byte(value))
				})
			}
			rows := config.Route.Rules
			domain, ip, grok := find(rows, "domain_suffix", "corp.example.com"), find(rows, "ip_cidr", "192.0.2.0/24"), find(rows, "rule_set", "avm-geosite-xai")
			claude := find(rows, "rule_set", "avm-geosite-anthropic")
			if config.Route.Final != Direct || claude < 0 || domain <= claude || ip <= domain || grok <= ip ||
				string(rows[domain]["outbound"]) != `"`+tc.target+`"` || string(rows[ip]["outbound"]) != `"`+tc.target+`"` ||
				!bytes.Contains(rows[domain]["domain"], []byte("git.example.org")) || rows[ip]["domain"] != nil {
				t.Fatalf("路由顺序、匹配或目标不符：%s", data)
			}
			dns := config.DNS.Rules
			i := find(dns, "domain_suffix", "corp.example.com")
			if i <= find(dns, "rule_set", "avm-geosite-anthropic") || i < 0 || i >= find(dns, "rule_set", "avm-geosite-xai") ||
				string(dns[i]["action"]) != `"`+tc.action+`"` || !bytes.Contains(dns[i]["domain"], []byte("git.example.org")) ||
				find(dns, "ip_cidr", "192.0.2.0/24") >= 0 || (tc.resolver == "" && dns[i]["server"] != nil) ||
				(tc.resolver != "" && (string(dns[i]["server"]) != `"`+tc.resolver+`"` ||
					!slices.ContainsFunc(config.DNS.Servers, func(s struct{ Tag, Detour string }) bool {
						return s.Tag == tc.resolver && s.Detour == tc.target
					}))) {
				t.Fatalf("DNS 顺序、匹配或目标不符：%s", data)
			}
		})
	}
}

func TestCustomDestinationCannotOverrideLocalNetwork(t *testing.T) {
	const office = "custom-office"
	p := Plan{
		Destinations: []Destination{{ID: office, Name: "公司内网", CIDR: []string{"10.20.0.0/16"}}},
		Rules: map[string]Rule{
			LAN:    {Stages: [][]string{{Direct}}},
			office: {},
		},
	}
	if _, err := p.Compile(); err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatalf("网关优先授权的本地网络会绕过空线路：%v", err)
	}
	p.Rules[LAN] = Rule{Stages: [][]string{{Direct}}, Members: []string{office}}
	delete(p.Rules, office)
	if _, err := p.Compile(); err != nil {
		t.Fatalf("本地网段与本地网络同行应保留授权：%v", err)
	}
	p.Rules[LAN] = Rule{Stages: [][]string{{Direct}}}
	p.Rules[office] = Rule{}
	p.Destinations[0].CIDR, p.Destinations[0].Suffix = nil, []string{"office.ts.net"}
	if _, err := p.Compile(); err == nil || !strings.Contains(err.Error(), "Tailscale DNS") {
		t.Fatalf("Tailscale DNS 会绕过空线路：%v", err)
	}
	p.Rules[LAN] = Rule{}
	if _, err := p.Compile(); err != nil {
		t.Fatalf("本地网络阻断时应接受独立的阻断规则：%v", err)
	}
}

func TestCustomDestinationRefusesDanglingLayout(t *testing.T) {
	const deleted = "custom-deleted"
	for _, rules := range []map[string]Rule{
		{deleted: {}},
		{"claude": {Members: []string{deleted}}},
		{"other": {Off: []string{deleted}}},
	} {
		p := Plan{Rules: rules}
		if _, err := p.Compile(); err == nil || !strings.Contains(err.Error(), deleted) {
			t.Fatalf("接受仍引用已删除目的地的草稿 %v：%v", rules, err)
		}
	}
}

func TestPackagedGatewayAcceptsCustomDestinations(t *testing.T) {
	gateway := os.Getenv("AVM_TEST_GATEWAY")
	if gateway == "" {
		t.Skip("由 AVM_TEST_GATEWAY 指定网关程序")
	}
	p := Plan{
		Destinations: []Destination{
			{ID: "custom-office", Name: "公司内网", Suffix: []string{"corp.example.com"},
				Domain: []string{"git.example.org"}, CIDR: []string{"192.0.2.0/24", "2001:db8::/32"}},
			{ID: "custom-blocked", Name: "停用站点", Domain: []string{"blocked.example.org"}},
		},
		Nodes: []Node{{ID: "a", Dial: map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1080}}},
		Rules: map[string]Rule{
			"custom-office":  {Stages: [][]string{{"a"}}},
			"custom-blocked": {},
			"other":          {Stages: [][]string{{Direct}}},
		},
	}
	data, err := p.Compile()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "singbox.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(gateway, "check", path).CombinedOutput(); err != nil {
		t.Fatalf("网关无法加载自定义目的地：%v\n%s", err, output)
	}
}
