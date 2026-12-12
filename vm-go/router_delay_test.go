//go:build darwin && arm64

package main

import "testing"

func TestRouterAndItsDelayAreRead(t *testing.T) {
	table := "Destination Gateway Flags Netif\ndefault link#22 UCSg utun4\ndefault 192.168.1.1 UGScIg en0\n127 127.0.0.1 UCS lo0\n"
	if got := defaultRouter(table); got != "192.168.1.1" {
		t.Errorf("router %q", got)
	}
	if defaultRouter("default link#22 UCSg utun4\n") != "" {
		t.Error("a tunnel was taken for a router")
	}
	for output, want := range map[string]int{
		"64 bytes from 192.168.1.1: icmp_seq=0 ttl=64 time=3.612 ms": 4,
		"64 bytes from 192.168.1.1: icmp_seq=0 ttl=64 time=0.201 ms": 1,
		"1 packets transmitted, 0 packets received":                  -1,
	} {
		if got := pingMS(output); got != want {
			t.Errorf("%q: %d", output, got)
		}
	}
}
