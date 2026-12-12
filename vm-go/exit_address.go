//go:build darwin && arm64

package main

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"strings"

	"local.avm/vm/internal/plan"
)

// Where traffic appears from: the services asked and how their answers read.
// How long anything takes is measured apart from this.

// exitAddress is what a lookup service saw.
type exitAddress struct {
	IP  string
	Loc string
}

// domesticLookup answers with the address it sees and where that is. The
// gateway reaches it by the domestic rule.
const domesticLookup = "https://myip.ipip.net/json"

// domesticPing is what the delay of this Mac's own line is measured against.
const domesticPing = "https://www.baidu.com/favicon.ico"

// exitTargets answer with the address they see, one per measurable rule.
var exitTargets = map[string]string{
	"claude": "https://claude.ai/cdn-cgi/trace",
	"cn":     domesticLookup,
	"other":  "https://www.cloudflare.com/cdn-cgi/trace",
}

func isDirect(rule plan.Rule) bool {
	return !rule.Disabled && len(rule.Stages) == 1 && len(rule.Stages[0]) == 1 && rule.Stages[0][0] == plan.Direct
}

// exitTarget is where to ask for a rule's exit address. A direct route is this
// Mac's own line, which a home router may split, sending foreign sites out
// elsewhere; a domestic service tells which line this is. It only measures the
// rule while the domestic one is direct too.
func exitTarget(id string, rules map[string]plan.Rule) (string, bool) {
	target, ok := exitTargets[id]
	if ok && isDirect(rules[id]) && isDirect(rules["cn"]) {
		target = domesticLookup
	}
	return target, ok
}

// parseAddress accepts a Cloudflare trace, the domestic lookup's answer or a
// bare address.
func parseAddress(body string) exitAddress {
	if address, place, ok := parseDomestic(body); ok {
		return exitAddress{IP: address, Loc: place}
	}
	var result exitAddress
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "loc="); ok {
			if len(value) == 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] >= 'A' && value[1] <= 'Z' {
				result.Loc = value
			}
			continue
		}
		if address, err := netip.ParseAddr(strings.TrimPrefix(line, "ip=")); err == nil {
			result.IP = address.String()
		}
	}
	return result
}

// placeCodes are the codes of the places the domestic lookup names, for those
// where an exit is likely to be. Others are shown without a flag.
var placeCodes = map[string]string{
	"香港": "HK", "澳门": "MO", "台湾": "TW", "日本": "JP", "韩国": "KR", "新加坡": "SG", "美国": "US", "加拿大": "CA",
	"英国": "GB", "德国": "DE", "法国": "FR", "荷兰": "NL", "比利时": "BE", "卢森堡": "LU", "爱尔兰": "IE", "瑞士": "CH",
	"奥地利": "AT", "意大利": "IT", "西班牙": "ES", "葡萄牙": "PT", "瑞典": "SE", "挪威": "NO", "丹麦": "DK", "芬兰": "FI",
	"波兰": "PL", "俄罗斯": "RU", "乌克兰": "UA", "土耳其": "TR", "以色列": "IL", "阿联酋": "AE", "印度": "IN", "泰国": "TH",
	"越南": "VN", "马来西亚": "MY", "印度尼西亚": "ID", "菲律宾": "PH", "澳大利亚": "AU", "新西兰": "NZ", "巴西": "BR",
	"阿根廷": "AR", "墨西哥": "MX", "南非": "ZA",
}

// parseDomestic reads {"data":{"ip":…,"location":[country, province, …]}},
// naming places in Chinese. Hong Kong, Macau and Taiwan come under China.
func parseDomestic(body string) (address, place string, ok bool) {
	var answer struct {
		Data struct {
			IP       string   `json:"ip"`
			Location []string `json:"location"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(body), &answer) != nil {
		return "", "", false
	}
	parsed, err := netip.ParseAddr(answer.Data.IP)
	if err != nil {
		return "", "", false
	}
	if l := answer.Data.Location; len(l) > 1 && l[0] == "中国" {
		place = cmp.Or(placeCodes[l[1]], "CN")
	} else if len(l) > 0 {
		place = placeCodes[l[0]]
	}
	return parsed.String(), place, true
}
