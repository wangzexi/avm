//go:build darwin && arm64

package main

import (
	"context"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// routerDelay times one ping to this Mac's router, the way to the local network
// while that route is direct.
func routerDelay() reading {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	router := routerAddress(ctx)
	if router == "" {
		return reading{MS: -1}
	}
	out, err := exec.CommandContext(ctx, "/sbin/ping", "-c", "1", "-t", "2", router).Output()
	if err != nil {
		return reading{MS: -1}
	}
	return reading{MS: pingMS(string(out))}
}

// routerAddress is this Mac's router, empty if it has none. It only reads the
// routing table.
func routerAddress(ctx context.Context) string {
	table, err := exec.CommandContext(ctx, "/usr/sbin/netstat", "-rn", "-f", "inet").Output()
	if err != nil {
		return ""
	}
	return defaultRouter(string(table))
}

// defaultRouter is the first default route with an address for a gateway.
// Those of a VPN tunnel name an interface instead and are passed over.
func defaultRouter(table string) string {
	for _, line := range strings.Split(table, "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "default" {
			if _, err := netip.ParseAddr(fields[1]); err == nil {
				return fields[1]
			}
		}
	}
	return ""
}

func pingMS(output string) int {
	_, after, found := strings.Cut(output, "time=")
	value, _, _ := strings.Cut(after, " ")
	ms, err := strconv.ParseFloat(value, 64)
	if !found || err != nil {
		return -1
	}
	return max(1, int(ms+0.5))
}
