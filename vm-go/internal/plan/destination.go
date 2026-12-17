package plan

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxDestinations         = 32
	maxMatches              = 64
	maxDestinationNameRunes = 32
	customPrefix            = "custom-"
)

var (
	customID = regexp.MustCompile(`^custom-[a-z0-9]+(-[a-z0-9]+)*$`)
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Destination struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Suffix []string `json:"suffix,omitempty"`
	Domain []string `json:"domain,omitempty"`
	CIDR   []string `json:"cidr,omitempty"`
}

func (p Plan) Presets() []Preset {
	presets := slices.Clone(Presets)
	for _, d := range p.Destinations {
		presets = append(presets, Preset{ID: d.ID, Name: d.Name, Suffix: d.Suffix, Exact: d.Domain, CIDR: d.CIDR, Extra: true})
	}
	return presets
}

func normalizeDestinations(items []Destination) ([]Destination, error) {
	if len(items) > maxDestinations {
		return nil, fmt.Errorf("最多添加 %d 个自定义目的地", maxDestinations)
	}
	normalized := slices.Clone(items)
	for i, d := range normalized {
		item, err := normalizeDestination(d, normalized[:i])
		if err != nil {
			return nil, fmt.Errorf("自定义目的地 %q：%w", d.Name, err)
		}
		normalized[i] = item
	}
	return normalized, nil
}

func normalizeDestination(d Destination, previous []Destination) (Destination, error) {
	if len(d.ID) > len(customPrefix)+32 || !customID.MatchString(d.ID) || presetIndex(Presets, d.ID) >= 0 {
		return Destination{}, fmt.Errorf("标识 %q 无效或已保留", d.ID)
	}
	if d.Name == "" || d.Name != strings.TrimSpace(d.Name) || !utf8.ValidString(d.Name) ||
		utf8.RuneCountInString(d.Name) > maxDestinationNameRunes || strings.ContainsFunc(d.Name, unicode.IsControl) {
		return Destination{}, fmt.Errorf("名称须为 1–%d 个字符，且不能含控制字符或首尾空白", maxDestinationNameRunes)
	}
	if strings.HasPrefix(strings.ToLower(d.Name), customPrefix) || slices.ContainsFunc(Presets, func(p Preset) bool {
		return strings.EqualFold(d.Name, p.ID) || strings.EqualFold(d.Name, p.Name)
	}) {
		return Destination{}, errors.New("名称与保留标识或内置目的地冲突")
	}
	if slices.ContainsFunc(previous, func(other Destination) bool {
		return other.ID == d.ID || strings.EqualFold(other.Name, d.Name)
	}) {
		return Destination{}, errors.New("标识或名称已存在")
	}
	if n := len(d.Suffix) + len(d.Domain) + len(d.CIDR); n == 0 || n > maxMatches {
		return Destination{}, fmt.Errorf("域名与 IP 段合计须为 1–%d 条", maxMatches)
	}

	d.Suffix, d.Domain, d.CIDR = slices.Clone(d.Suffix), slices.Clone(d.Domain), slices.Clone(d.CIDR)
	for _, domains := range [][]string{d.Suffix, d.Domain} {
		for i, raw := range domains {
			name := strings.ToLower(raw)
			if len(name) > 253 || strings.ContainsFunc(raw, func(r rune) bool { return r > unicode.MaxASCII }) {
				return Destination{}, fmt.Errorf("域名 %q 无效", raw)
			}
			if _, err := netip.ParseAddr(name); err == nil {
				return Destination{}, fmt.Errorf("IP 地址 %q 请用 CIDR 配置", raw)
			}
			for label := range strings.SplitSeq(name, ".") {
				if !dnsLabel.MatchString(label) {
					return Destination{}, fmt.Errorf("域名 %q 无效", raw)
				}
			}
			domains[i] = name
		}
	}
	for i, raw := range d.CIDR {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Bits() < 8 || prefix.Addr().Is4In6() {
			return Destination{}, fmt.Errorf("IP 段 %q 无效，须使用前缀至少 8 位的 IPv4 或 IPv6 CIDR", raw)
		}
		d.CIDR[i] = prefix.Masked().String()
	}
	return d, nil
}

func (p *Plan) AddDestination(d Destination) (Destination, error) {
	if len(p.Destinations) >= maxDestinations {
		return Destination{}, fmt.Errorf("最多添加 %d 个自定义目的地", maxDestinations)
	}
	d, err := normalizeDestination(d, p.Destinations)
	if err != nil {
		return Destination{}, err
	}
	p.Destinations = append(p.Destinations, d)
	return d, nil
}

func (p *Plan) RemoveDestination(id string) (hadRoute bool, err error) {
	groups, err := p.Layout()
	if err != nil {
		return false, err
	}
	var nextLead string
	for _, g := range groups {
		if slices.Contains(g.Modules, id) {
			hadRoute = len(g.effectiveRule().Hops(nil)) > 0
			if g.Lead == id && len(g.Modules) > 1 {
				nextLead = g.Modules[1]
			}
			break
		}
	}
	removed := func(member string) bool { return member == id }
	for lead, rule := range p.Rules {
		rule.Members = slices.DeleteFunc(rule.Members, removed)
		rule.Off = slices.DeleteFunc(rule.Off, removed)
		p.Rules[lead] = rule
	}
	if nextLead != "" {
		// 其余成员继续使用这条线路，避免删掉首个标签就改变它们的出口。
		rule := p.Rules[id]
		rule.Members = slices.DeleteFunc(rule.Members, func(member string) bool { return member == nextLead })
		p.Rules[nextLead] = rule
	}
	delete(p.Rules, id)
	p.Destinations = slices.DeleteFunc(p.Destinations, func(d Destination) bool { return d.ID == id })
	return hadRoute, nil
}

// 网关先处理已授权的本地网络和对应的 Tailscale DNS。拒绝会被该授权覆盖的独立线路。
func (p Plan) checkLocalNetworkOverlap(lead map[string]string, lan string) error {
	if lan == "" {
		return nil
	}
	tsName := func(name string) bool { return name == "ts.net" || strings.HasSuffix(name, ".ts.net") }
	for _, d := range p.Destinations {
		if lead[d.ID] == "" || lead[d.ID] == lead[LAN] {
			continue
		}
		for _, raw := range d.CIDR {
			prefix := netip.MustParsePrefix(raw)
			for _, local := range localNetworkPrefixes {
				if prefix.Overlaps(local) {
					return fmt.Errorf("%s：IP 段 %s 与已启用的「本地网络」重叠，请放在同一行或先清空本地网络线路", d.Name, raw)
				}
			}
		}
		if lan == HostLAN && (slices.ContainsFunc(d.Domain, tsName) || slices.ContainsFunc(d.Suffix, func(name string) bool {
			return tsName(name) || strings.HasSuffix("ts.net", "."+name)
		})) {
			return fmt.Errorf("%s：域名与「本地网络」直连使用的 Tailscale DNS 重叠，请放在同一行或调整本地网络线路", d.Name)
		}
	}
	return nil
}

// 与网关的本地网络授权范围一致，避免线路图保存会被覆盖的规则。
var localNetworkPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
}
