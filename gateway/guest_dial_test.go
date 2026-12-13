package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
)

func TestDialGuestTCPAndUDP(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			g, guest := newRig(t, &fakeExit{fail: true})
			addr := tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom4(guestIP), Port: 43210}
			if network == "tcp" {
				listener, err := gonet.ListenTCP(guest.stack, addr, ipv4.ProtocolNumber)
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				go func() {
					c, err := listener.Accept()
					if err == nil {
						defer c.Close()
						_, _ = io.Copy(c, c)
					}
				}()
			} else {
				listener, err := gonet.DialUDP(guest.stack, &addr, nil, ipv4.ProtocolNumber)
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				go func() {
					b := make([]byte, 32)
					n, peer, err := listener.ReadFrom(b)
					if err == nil {
						_, _ = listener.WriteTo(b[:n], peer)
					}
				}()
			}
			c, err := g.dialGuest(within(t, 5*time.Second), network, addr.Port)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Write([]byte("guest")); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 5)
			if _, err := io.ReadFull(c, b); err != nil || string(b) != "guest" {
				t.Fatalf("reply %q: %v", b, err)
			}
		})
	}
}

func TestDialGuestRejectsInvalidArguments(t *testing.T) {
	g, _ := newRig(t, &fakeExit{fail: true})
	for _, tc := range []struct {
		network string
		port    uint16
	}{{"tcp", 0}, {"unix", 80}} {
		if c, err := g.dialGuest(context.Background(), tc.network, tc.port); err == nil {
			c.Close()
			t.Fatal("unexpected successful dial")
		}
	}
}
