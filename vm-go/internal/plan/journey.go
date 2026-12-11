package plan

import (
	"net/netip"
	"strconv"
	"strings"
)

// Journey is the way one request took through a layout.
type Journey struct {
	// Rule is the preset that matched, empty if the request was refused before
	// any rule was reached.
	Rule string `json:"rule"`
	// Path is the node used at each hop.
	Path    []string `json:"path"`
	Blocked bool     `json:"blocked"`
}

var tailscale = netip.MustParsePrefix("100.64.0.0/10")

// Follow reads what the gateway's router reports about a request: whether it
// reached an outbound, the matched rule as sing-box prints it (empty for the
// final one), the outbound's tag (for an automatic one, the member used) and
// the address the name resolved to.
func (p Plan) Follow(routed bool, matched, tag, address string) Journey {
	if !routed {
		journey := Journey{Blocked: true}
		if ip, err := netip.ParseAddr(address); err == nil && (ip.IsPrivate() || tailscale.Contains(ip)) {
			journey.Rule = LAN
		}
		return journey
	}
	journey := Journey{Rule: "other"}
	switch {
	case matched == "":
	case strings.Contains(matched, "avm-geosite-ai"):
		journey.Rule = "claude"
	case strings.Contains(matched, "avm-geosite-cn"), strings.Contains(matched, "avm-geoip-cn"):
		journey.Rule = "cn"
	case strings.Contains(matched, "ip_cidr="):
		journey.Rule = LAN
	case strings.Contains(matched, "domain"):
		journey.Rule = "claude"
	}
	if tag == Block {
		journey.Blocked = true
		return journey
	}
	suffix, planned := strings.CutPrefix(tag, "plan-"+journey.Rule+"-")
	if !planned {
		// The only outbounds not named after a rule lead out through the host.
		if !strings.HasPrefix(tag, "plan-") {
			journey.Path = []string{Direct}
		}
		return journey
	}
	number, _, _ := strings.Cut(suffix, "-")
	index, err := strconv.Atoi(number)
	known := map[string]Node{}
	for _, n := range p.Nodes {
		known[n.ID] = n
	}
	paths, _, pathErr := p.Rules[journey.Rule].paths(known)
	if err == nil && pathErr == nil && index >= 1 && index <= len(paths) {
		journey.Path = paths[index-1]
	}
	return journey
}
