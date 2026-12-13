package main

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
)

type tailnetDestination uint8

const (
	tailnetReject tailnetDestination = iota
	tailnetGuest
	tailnetExit
)

// hostAddresses must succeed before accepting tailnet traffic. An incomplete
// list could otherwise allow an exit request to reach a host service.
func hostAddresses(list func() ([]net.Addr, error)) ([]netip.Addr, error) {
	addresses, err := list()
	if err != nil {
		return nil, fmt.Errorf("enumerate host addresses: %w", err)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("enumerate host addresses: empty result")
	}
	result := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		ipnet, ok := address.(*net.IPNet)
		if !ok || ipnet == nil {
			return nil, fmt.Errorf("invalid host interface address type %T", address)
		}
		ip, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			return nil, fmt.Errorf("invalid host interface IP")
		}
		result = append(result, ip.Unmap())
	}
	return result, nil
}

// classifyTailnetDestination needs the original destination, before any
// endpoint rewrites its own addresses to loopback.
func classifyTailnetDestination(destination netip.Addr, node, host []netip.Addr, allowExit bool) tailnetDestination {
	if destination.Zone() != "" {
		return tailnetReject
	}
	destination = destination.Unmap()
	if !destination.IsGlobalUnicast() || slices.Contains(host, destination) {
		return tailnetReject
	}
	if slices.Contains(node, destination) {
		return tailnetGuest
	}
	if allowExit && !guestSubnet.Contains(destination) && !tailnetIPv6.Contains(destination) && !containsIP(reservedHostPrefixes, destination) {
		return tailnetExit
	}
	return tailnetReject
}

var (
	guestSubnet = netip.PrefixFrom(netip.AddrFrom4(gatewayIP), 24).Masked()
	tailnetIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")
	lanPrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		tailnetIPv4,
	}
	reservedHostPrefixes = []netip.Prefix{
		tailnetIPv4,
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
)

func containsIP(networks []netip.Prefix, ip netip.Addr) bool {
	return slices.ContainsFunc(networks, func(network netip.Prefix) bool { return network.Contains(ip) })
}

// Without the LAN opt-in, even the configured proxy only receives public destinations.
func allowedDestination(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !containsIP(reservedHostPrefixes, ip)
}

func admits(exit Exit, ip netip.Addr) bool {
	if routed, ok := exit.(*SingExit); ok && routed.lan && !guestSubnet.Contains(ip) && containsIP(lanPrefixes, ip) {
		return true
	}
	return allowedDestination(ip)
}
