package main

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestHostAddressesFailClosed(t *testing.T) {
	for _, list := range []func() ([]net.Addr, error){
		func() ([]net.Addr, error) { return nil, errors.New("unavailable") },
		func() ([]net.Addr, error) { return nil, nil },
		func() ([]net.Addr, error) { return []net.Addr{&net.IPAddr{IP: net.IPv4(192, 0, 2, 1)}}, nil },
	} {
		if _, err := hostAddresses(list); err == nil {
			t.Fatal("incomplete or invalid enumeration was accepted")
		}
	}
	_, subnet, _ := net.ParseCIDR("192.0.2.4/24")
	subnet.IP = net.ParseIP("192.0.2.4")
	got, err := hostAddresses(func() ([]net.Addr, error) { return []net.Addr{subnet}, nil })
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddr("192.0.2.4") {
		t.Fatalf("host addresses = %v, %v", got, err)
	}
}

func TestTailnetDestination(t *testing.T) {
	addr := netip.MustParseAddr
	node := []netip.Addr{addr("100.101.102.103"), addr("fd7a:115c:a1e0::1")}
	host := []netip.Addr{addr("192.0.2.10"), addr("2001:db8::10")}
	for _, tc := range []struct {
		address string
		exit    bool
		want    tailnetDestination
	}{
		{"100.101.102.103", false, tailnetGuest},
		{"fd7a:115c:a1e0::1", false, tailnetGuest},
		{"127.42.1.2", true, tailnetReject},
		{"::1", true, tailnetReject},
		{"::ffff:127.0.0.1", true, tailnetReject},
		{"192.0.2.10", true, tailnetReject},
		{"::ffff:192.0.2.10", true, tailnetReject},
		{"2001:db8::10", true, tailnetReject},
		{"fe80::1%en0", true, tailnetReject},
		{"198.51.100.1", false, tailnetReject},
		{"198.51.100.1", true, tailnetExit},
	} {
		t.Run(tc.address, func(t *testing.T) {
			if got := classifyTailnetDestination(addr(tc.address), node, host, tc.exit); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if got := classifyTailnetDestination(node[0], node, append(host, node[0]), true); got != tailnetReject {
		t.Fatal("host address must take precedence")
	}
}
