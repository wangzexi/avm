//go:build with_tailscale

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"

	"github.com/sagernet/tailscale/net/tsaddr"
	"github.com/sagernet/tailscale/tailcfg"
	"github.com/sagernet/tailscale/types/netmap"
)

func TestTailnetAdvertisesOnlyDNSAndGatesItOnApproval(t *testing.T) {
	info := &tailcfg.Hostinfo{
		Services:    []tailcfg.Service{{Proto: tailcfg.TCP, Port: 9900}},
		RoutableIPs: tsaddr.ExitRoutes(),
	}
	dns := tailnetDNSHostinfo(info)
	if len(dns.Services) != 3 || dns.Services[0].Proto != tailcfg.PeerAPI4 ||
		dns.Services[1].Proto != tailcfg.PeerAPI6 || dns.Services[2].Proto != tailcfg.PeerAPIDNS ||
		len(info.Services) != 1 {
		t.Fatalf("advertised services = %+v", dns.Services)
	}
	info.RoutableIPs = nil
	if got := tailnetDNSHostinfo(info); len(got.Services) != 0 {
		t.Fatalf("advertised DNS with exit disabled: %+v", got.Services)
	}
	g, _ := newRig(t, deadExit{})
	_, s := newTailnetTestPeer(t, g)
	s.setExit(true)
	own := netip.PrefixFrom(testNode4, 32)
	node := &tailcfg.Node{Addresses: []netip.Prefix{own}, AllowedIPs: []netip.Prefix{own, tsaddr.AllIPv4()}}
	s.UpdateNetstackIPs(&netmap.NetworkMap{SelfNode: node.View()})
	if s.exitContext() != nil {
		t.Fatal("allowed exit before both default routes were approved")
	}
	node.AllowedIPs = append(node.AllowedIPs, tsaddr.AllIPv6())
	s.UpdateNetstackIPs(&netmap.NetworkMap{SelfNode: node.View()})
	active := s.exitContext()
	if active == nil {
		t.Fatal("did not allow a fully approved exit")
	}
	s.UpdateNetstackIPs(nil)
	if active.Err() == nil || s.exitContext() != nil {
		t.Fatal("lost control map did not cancel exit flows")
	}
}

func TestTailnetPeerDNSKeepsNonDNSStreamForGuest(t *testing.T) {
	target := netip.AddrPortFrom(testNode4, tailnetPeerDNSPort)
	body := bytes.Repeat([]byte{5}, 9000)
	for _, tc := range []struct {
		agent string
		want  bool
	}{
		{"tailscaled/test", true},
		{"guest-client", false},
	} {
		a, b := net.Pipe()
		request := append([]byte(fmt.Sprintf("POST /dns-query HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nAccept: %s\r\nUser-Agent: %s\r\nContent-Length: %d\r\n\r\n",
			target, tailnetDNSMediaType, tailnetDNSMediaType, tc.agent, len(body))), body...)
		go func() {
			defer a.Close()
			_, _ = a.Write(request)
		}()
		req, raw := readTailnetDNSRequest(b, target)
		if (req != nil) != tc.want {
			b.Close()
			t.Fatalf("agent %s handled = %v", tc.agent, req != nil)
		}
		want, reader := request, raw
		if req != nil {
			want, reader = body, req.Body
		}
		got, err := io.ReadAll(reader)
		_ = b.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("agent %s got %d of %d bytes (%v)", tc.agent, len(got), len(want), err)
		}
	}
}
