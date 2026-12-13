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
	if !destination.IsValid() || destination.Zone() != "" {
		return tailnetReject
	}
	destination = destination.Unmap()
	if !destination.IsGlobalUnicast() || destination.IsLoopback() || slices.Contains(host, destination) {
		return tailnetReject
	}
	for _, address := range node {
		if address.IsValid() && address.Unmap() == destination {
			return tailnetGuest
		}
	}
	if allowExit && !slices.ContainsFunc(tailnetForbidden, func(p netip.Prefix) bool { return p.Contains(destination) }) {
		return tailnetExit
	}
	return tailnetReject
}

var tailnetForbidden = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.77.0.0/24"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}
