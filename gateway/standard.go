package main

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

const (
	guestInbound = "avm-guest"
	blockExit    = "avm-block"
	defaultDNS   = "avm-dns"
	hostDirect   = "avm-host-direct"
	hostLAN      = "avm-host-lan"
	lanDNS       = "avm-lan-dns"
)

type boxObject = map[string]json.RawMessage

// lanViaHost is the avm_lan_route value that leaves through the host; any other
// value names a configured outbound.
const lanViaHost = "host"

// lanPrefixes are what the LAN route opens: RFC 1918 and Tailscale. Loopback,
// link-local and the guest's own subnet stay refused.
var lanPrefixes = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"}

var reservedHostPrefixes = []string{"100.64.0.0/10", "198.18.0.0/15", "0.0.0.0/8", "240.0.0.0/4"}

func readField[T any](obj boxObject, key string) (T, error) {
	var value T
	if raw, ok := obj[key]; ok {
		if err := json.Unmarshal(raw, &value); err != nil {
			return value, fmt.Errorf("%s: %w", key, err)
		}
	}
	return value, nil
}

func useFields(obj boxObject, keys ...string) error {
	for key := range obj {
		allowed := false
		for _, name := range keys {
			allowed = allowed || key == name
		}
		if !allowed {
			return fmt.Errorf("%s is controlled by avm or unsupported", key)
		}
	}
	return nil
}

func setField(obj boxObject, key string, value any) {
	obj[key], _ = json.Marshal(value) // All values here are JSON primitives or decoded JSON.
}

func standardConfig(doc boxObject) ([]byte, error) {
	if err := useFields(doc, "$schema", "inbounds", "outbounds", "route", "dns", "log", "avm_layout", "avm_allow_host_direct", "avm_lan_route"); err != nil {
		return nil, err
	}
	directAllowed, err := readField[bool](doc, "avm_allow_host_direct")
	if err != nil {
		return nil, err
	}
	lanRoute, err := readField[string](doc, "avm_lan_route")
	if err != nil {
		return nil, err
	}
	delete(doc, "avm_layout")
	delete(doc, "avm_allow_host_direct")
	delete(doc, "avm_lan_route")
	inbounds, err := readField[[]boxObject](doc, "inbounds")
	if err != nil || len(inbounds) != 0 {
		return nil, fmt.Errorf("inbounds must be empty: avm provides %q", guestInbound)
	}
	delete(doc, "inbounds")
	// Keep logging under avm control, including output paths.
	setField(doc, "log", map[string]string{"level": "warn"})

	outbounds, err := readField[[]boxObject](doc, "outbounds")
	if err != nil {
		return nil, err
	}
	graph := map[string][]string{blockExit: nil}
	for i, outbound := range outbounds {
		tag, err := validateOutbound(outbound, graph)
		if err != nil {
			return nil, fmt.Errorf("outbounds[%d] %q: %w", i, tag, err)
		}
	}
	if _, exists := graph[hostDirect]; exists {
		if !directAllowed {
			return nil, fmt.Errorf("host direct requires an explicit avm opt-in")
		}
		for _, dependencies := range graph {
			for _, dependency := range dependencies {
				if dependency == hostDirect {
					return nil, fmt.Errorf("host direct cannot be a chain hop or an automatic fallback")
				}
			}
		}
	}
	if err := validateGraph(graph); err != nil {
		return nil, err
	}
	outbounds = append(outbounds, boxObject{"type": json.RawMessage(`"block"`), "tag": json.RawMessage(`"avm-block"`)})
	setField(doc, "outbounds", outbounds)

	route, err := readField[boxObject](doc, "route")
	if err != nil {
		return nil, err
	}
	if route == nil {
		route = boxObject{}
	}
	if err := useFields(route, "rules", "final"); err != nil {
		return nil, fmt.Errorf("route: %w", err)
	}
	final, err := readField[string](route, "final")
	if err != nil {
		return nil, err
	}
	if final == "" {
		final = blockExit
	}
	if _, ok := graph[final]; !ok {
		return nil, fmt.Errorf("route.final: unknown outbound %q", final)
	}
	if err := validateRules(route, "outbound", func(tag string) bool { _, ok := graph[tag]; return ok }); err != nil {
		return nil, fmt.Errorf("route: %w", err)
	}
	if _, exists := graph[hostDirect]; exists {
		rules, err := readField[[]boxObject](route, "rules")
		if err != nil {
			return nil, err
		}
		privateGuard := boxObject{}
		setField(privateGuard, "ip_is_private", true)
		setField(privateGuard, "action", "reject")
		reservedGuard := boxObject{}
		setField(reservedGuard, "ip_cidr", reservedHostPrefixes)
		setField(reservedGuard, "action", "reject")
		setField(route, "rules", append([]boxObject{privateGuard, reservedGuard}, rules...))
	}
	setField(route, "final", final)
	setField(doc, "route", route)

	if err := configureDNS(doc, graph, final); err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	dns, err := readField[boxObject](doc, "dns")
	if err != nil {
		return nil, err
	}
	if err := addRuleSets(route, route, dns); err != nil {
		return nil, err
	}
	if lanRoute != "" {
		if _, ok := graph[lanRoute]; lanRoute != lanViaHost && (!ok || lanRoute == hostDirect) {
			return nil, fmt.Errorf("avm_lan_route: unknown outbound %q", lanRoute)
		}
		if err := openLAN(doc, route, dns, lanRoute); err != nil {
			return nil, err
		}
	}
	setField(doc, "route", route)
	return json.Marshal(doc)
}

// openLAN routes private destinations to target. It runs after validation and
// generates every object itself, so a configuration can neither name the host
// outbound nor widen what reaches it. Via the host, tailnet names are resolved
// by the host's Tailscale resolver.
func openLAN(doc, route, dns boxObject, target string) error {
	object := func(fields map[string]any) boxObject {
		o := boxObject{}
		for key, value := range fields {
			setField(o, key, value)
		}
		return o
	}
	prepend := func(section boxObject, key string, first boxObject) error {
		list, err := readField[[]boxObject](section, key)
		if err != nil {
			return err
		}
		setField(section, key, append([]boxObject{first}, list...))
		return nil
	}
	viaHost := target == lanViaHost
	if viaHost {
		target = hostLAN
		if err := prepend(doc, "outbounds", object(map[string]any{"type": "direct", "tag": hostLAN, "connect_timeout": "8s"})); err != nil {
			return err
		}
	}
	if err := prepend(route, "rules", object(map[string]any{"ip_cidr": lanPrefixes, "action": "route", "outbound": target})); err != nil {
		return err
	}
	if !viaHost {
		return nil
	}
	if err := prepend(dns, "servers", object(map[string]any{"type": "udp", "tag": lanDNS, "server": "100.100.100.100", "detour": hostLAN})); err != nil {
		return err
	}
	if err := prepend(dns, "rules", object(map[string]any{"domain_suffix": []string{"ts.net"}, "action": "route", "server": lanDNS})); err != nil {
		return err
	}
	setField(doc, "dns", dns)
	return nil
}

func validateOutbound(outbound boxObject, graph map[string][]string) (string, error) {
	tag, err := readField[string](outbound, "tag")
	if err != nil || tag == "" {
		return tag, fmt.Errorf("a unique tag is required")
	}
	if _, exists := graph[tag]; exists || tag == hostLAN {
		return tag, fmt.Errorf("duplicate or reserved tag")
	}
	kind, err := readField[string](outbound, "type")
	if err != nil {
		return tag, err
	}
	switch kind {
	case "direct":
		if tag != hostDirect {
			return tag, fmt.Errorf("direct is reserved for the explicit host-network option")
		}
		if err := useFields(outbound, "type", "tag"); err != nil {
			return tag, err
		}
		// sing-box rejects explicit DNS detours to a direct outbound with no dial options.
		setField(outbound, "connect_timeout", "8s")
		graph[tag] = nil
	case "block":
		if err := useFields(outbound, "type", "tag"); err != nil {
			return tag, err
		}
		graph[tag] = nil
	case "selector", "urltest":
		if err := useFields(outbound, "type", "tag", "outbounds", "default", "url", "interval", "tolerance", "idle_timeout", "interrupt_exist_connections"); err != nil {
			return tag, err
		}
		members, err := readField[[]string](outbound, "outbounds")
		if err != nil || len(members) == 0 {
			return tag, fmt.Errorf("outbounds must contain at least one tag")
		}
		graph[tag] = members
	default:
		if !allowedTypes[kind] {
			return tag, fmt.Errorf("outbound type %q is not allowed", kind)
		}
		if err := validateRemote(outbound); err != nil {
			return tag, err
		}
		detour, err := readField[string](outbound, "detour")
		if err != nil {
			return tag, err
		}
		graph[tag] = nil
		if detour != "" {
			graph[tag] = []string{detour}
		}
	}
	return tag, nil
}

func validateRemote(obj boxObject) error {
	for key := range obj {
		if key != strings.ToLower(key) {
			return fmt.Errorf("field %q must be lowercase", key)
		}
	}
	for _, field := range forbiddenFields {
		if _, exists := obj[field]; exists && field != "tag" && field != "detour" {
			return fmt.Errorf("field %q is not allowed", field)
		}
	}
	if _, exists := obj["plugin"]; exists {
		return fmt.Errorf("external plugin configuration is unsupported")
	}
	server, err := readField[string](obj, "server")
	ip, ipErr := netip.ParseAddr(server)
	if err != nil || ipErr != nil || ip.Zone() != "" {
		return fmt.Errorf("server must be an IP address")
	}
	if tls, err := readField[boxObject](obj, "tls"); err != nil {
		return err
	} else if tls != nil {
		// ECH lookups and external key material aren't part of the proxy path.
		if err := useFields(tls, "enabled", "server_name", "insecure", "alpn", "min_version", "max_version", "cipher_suites", "curve_preferences", "certificate", "certificate_public_key_sha256", "utls", "reality", "disable_sni"); err != nil {
			return fmt.Errorf("tls: %w", err)
		}
	}
	return nil
}

func validateGraph(graph map[string][]string) error {
	visiting := make(map[string]bool)
	done := make(map[string]bool)
	var visit func(string) error
	visit = func(tag string) error {
		if visiting[tag] {
			return fmt.Errorf("outbound cycle at %q", tag)
		}
		children, ok := graph[tag]
		if !ok {
			return fmt.Errorf("unknown outbound %q", tag)
		}
		if done[tag] {
			return nil
		}
		visiting[tag] = true
		for _, child := range children {
			if err := visit(child); err != nil {
				return fmt.Errorf("outbound %q: %w", tag, err)
			}
		}
		delete(visiting, tag)
		done[tag] = true
		return nil
	}
	for tag := range graph {
		if err := visit(tag); err != nil {
			return err
		}
	}
	return nil
}

func configureDNS(doc boxObject, graph map[string][]string, final string) error {
	dns, err := readField[boxObject](doc, "dns")
	if err != nil {
		return err
	}
	if dns == nil {
		dns = boxObject{}
	}
	if err := useFields(dns, "servers", "rules", "final", "strategy", "reverse_mapping", "disable_cache", "disable_expire", "independent_cache", "cache_capacity", "client_subnet", "optimistic"); err != nil {
		return err
	}
	servers, err := readField[[]boxObject](dns, "servers")
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		fallback := boxObject{}
		setField(fallback, "type", "tcp")
		setField(fallback, "tag", defaultDNS)
		setField(fallback, "server", "1.1.1.1")
		setField(fallback, "detour", final)
		servers = append(servers, fallback)
		setField(dns, "servers", servers)
	}
	tags := make(map[string]bool, len(servers))
	for i, server := range servers {
		kind, kindErr := readField[string](server, "type")
		tag, tagErr := readField[string](server, "tag")
		detour, detourErr := readField[string](server, "detour")
		if kindErr != nil || tagErr != nil || tag == "" || tag == lanDNS || tags[tag] {
			return fmt.Errorf("servers[%d]: unique tag and type required", i)
		}
		switch kind {
		case "tcp", "udp", "tls", "https", "quic", "h3":
		default:
			return fmt.Errorf("servers[%d]: remote DNS required", i)
		}
		if _, ok := graph[detour]; detourErr != nil || !ok {
			return fmt.Errorf("servers[%d]: detour must name a configured outbound", i)
		}
		if err := validateRemote(server); err != nil {
			return fmt.Errorf("servers[%d]: %w", i, err)
		}
		if detour == hostDirect {
			host, _ := readField[string](server, "server")
			ip, _ := netip.ParseAddr(host)
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() {
				return fmt.Errorf("servers[%d]: host direct DNS requires a public endpoint", i)
			}
			for _, prefix := range reservedHostPrefixes {
				if netip.MustParsePrefix(prefix).Contains(ip) {
					return fmt.Errorf("servers[%d]: host direct DNS requires a public endpoint", i)
				}
			}
		}
		tags[tag] = true
	}
	dnsFinal, err := readField[string](dns, "final")
	if err != nil || (dnsFinal != "" && !tags[dnsFinal]) {
		return fmt.Errorf("final must name a configured DNS server")
	}
	if dnsFinal == "" {
		dnsFinal, _ = readField[string](servers[0], "tag")
	}
	setField(dns, "final", dnsFinal)
	if _, configured := dns["reverse_mapping"]; !configured {
		setField(dns, "reverse_mapping", true)
	}
	if err := validateRules(dns, "server", func(tag string) bool { return tags[tag] }); err != nil {
		return err
	}
	setField(doc, "dns", dns)
	return nil
}

func validateRules(section boxObject, target string, exists func(string) bool) error {
	rules, err := readField[[]boxObject](section, "rules")
	if err != nil {
		return err
	}
	for i, rule := range rules {
		err := walkRule(rule, func(match boxObject) error {
			for key := range match {
				if key != strings.ToLower(key) {
					return fmt.Errorf("field %q must be lowercase", key)
				}
			}
			if target == "server" {
				return validateDNSMatch(match)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("rules[%d]: %w", i, err)
		}
		action, err := readField[string](rule, "action")
		if err != nil {
			return err
		}
		switch {
		case action == "" || action == "route":
			tag, err := readField[string](rule, target)
			if err != nil || !exists(tag) {
				return fmt.Errorf("rules[%d]: %s must name a configured tag", i, target)
			}
		case action == "reject":
		case action == "sniff" && target == "outbound":
		default:
			return fmt.Errorf("rules[%d]: action %q is unsupported", i, action)
		}
	}
	return nil
}

// sing-box retries later DNS rules when an address limit rejects the answer.
func validateDNSMatch(rule boxObject) error {
	for key := range rule {
		switch key {
		case "ip_cidr", "ip_is_private", "ip_accept_any", "geoip", "rule_set_ip_cidr_accept_empty":
			return fmt.Errorf("%s is unsupported in DNS rules with no upstream fallback", key)
		}
	}
	tags, err := ruleSetTags(rule)
	if err != nil {
		return err
	}
	if slices.Contains(tags, "avm-geoip-cn") {
		return fmt.Errorf("avm-geoip-cn is unsupported in DNS rules with no upstream fallback")
	}
	return nil
}

func walkRule(rule boxObject, visit func(boxObject) error) error {
	if err := visit(rule); err != nil {
		return err
	}
	children, err := readField[[]boxObject](rule, "rules")
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := walkRule(child, visit); err != nil {
			return err
		}
	}
	return nil
}

func ruleSetTags(rule boxObject) ([]string, error) {
	if raw, ok := rule["rule_set"]; ok && len(raw) > 0 && raw[0] == '"' {
		tag, err := readField[string](rule, "rule_set")
		return []string{tag}, err
	}
	return readField[[]string](rule, "rule_set")
}
