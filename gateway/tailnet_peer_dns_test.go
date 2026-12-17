//go:build with_tailscale

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/tailscale/ipn/ipnlocal"
	"github.com/sagernet/tailscale/ipn/store/mem"
	"github.com/sagernet/tailscale/net/netmon"
	"github.com/sagernet/tailscale/net/tsaddr"
	"github.com/sagernet/tailscale/net/tsdial"
	"github.com/sagernet/tailscale/tailcfg"
	"github.com/sagernet/tailscale/tsd"
	"github.com/sagernet/tailscale/types/ipproto"
	"github.com/sagernet/tailscale/types/logger"
	"github.com/sagernet/tailscale/types/logid"
	"github.com/sagernet/tailscale/types/netmap"
	"github.com/sagernet/tailscale/types/views"
	"github.com/sagernet/tailscale/util/syspolicy/policyclient"
	"github.com/sagernet/tailscale/wgengine"
	"github.com/sagernet/tailscale/wgengine/filter"
	"github.com/sagernet/tailscale/wgengine/magicsock"
	"go4.org/netipx"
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

type peerDNSTestEngine struct {
	wgengine.Engine
	acl atomic.Pointer[filter.Filter]
}

func (e *peerDNSTestEngine) GetFilter() *filter.Filter               { return e.acl.Load() }
func (e *peerDNSTestEngine) SetFilter(acl *filter.Filter)            { e.acl.Store(acl) }
func (*peerDNSTestEngine) SetJailedFilter(*filter.Filter)            {}
func (*peerDNSTestEngine) SetStatusCallback(wgengine.StatusCallback) {}
func (*peerDNSTestEngine) Close()                                    {}
func (*peerDNSTestEngine) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func offlinePeerDNSNode(t *testing.T, g *Gateway, s *tailnetStack) (*tailnetNode, *peerDNSTestEngine) {
	t.Helper()
	sys := tsd.NewSystem()
	t.Cleanup(sys.Bus.Get().Close)
	sys.Set(policyclient.Client(policyclient.NoPolicyClient{}))
	state, err := mem.New(logger.Discard, "")
	if err != nil {
		t.Fatal(err)
	}
	sys.Set(state)
	monitor := netmon.NewStatic()
	dialer := new(tsdial.Dialer)
	dialer.SetNetMon(monitor)
	t.Cleanup(func() { _ = dialer.Close() })
	sys.Set(monitor)
	sys.Set(dialer)
	// LocalBackend 只登记 NetInfo 回调即可读取内存网络图，无需启动 WireGuard 或控制面。
	sys.Set(new(magicsock.Conn))
	engine := new(peerDNSTestEngine)
	sys.Engine.Set(engine)
	backend, err := ipnlocal.NewLocalBackend(logger.Discard, logid.PublicID{}, sys, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Shutdown)
	return &tailnetNode{gateway: g, stack: s, sys: sys, backend: backend}, engine
}

func TestTailnetExitPeerDNSSeparatesDNSAndGuestGrants(t *testing.T) {
	exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
		"outbounds":[%s],"dns":{"servers":[
			{"type":"tcp","tag":"peer","server":"192.0.2.53","detour":"ordinary"},
			{"type":"tcp","tag":"blocked","server":"192.0.2.53","detour":"avm-block"}],
			"rules":[{"domain_suffix":"peer.example","server":"peer"}],"final":"blocked"}
	}`, ordinaryTestOutbound))
	for _, tc := range []struct {
		name                                  string
		dnsGrant, guestGrant, known, approved bool
	}{
		{"exit-only", true, false, true, true},
		{"guest-only", false, true, true, true},
		{"neither", false, false, true, true},
		{"unknown", true, true, false, true},
		{"approval-revoked", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, guest := newRig(t, exit)
			p, s := newTailnetTestPeer(t, g)
			node, engine := offlinePeerDNSNode(t, g, s)
			s.serve = node.serve
			self := netip.PrefixFrom(testNode4, 32)
			source := netip.MustParsePrefix("100.113.11.11/32")
			nm := &netmap.NetworkMap{SelfNode: (&tailcfg.Node{
				ID: 1, Addresses: []netip.Prefix{self}, AllowedIPs: append([]netip.Prefix{self}, tsaddr.ExitRoutes()...),
			}).View()}
			if tc.known {
				nm.Peers = []tailcfg.NodeView{(&tailcfg.Node{ID: 2, User: 2, Addresses: []netip.Prefix{source}}).View()}
				nm.UserProfiles = map[tailcfg.UserID]tailcfg.UserProfileView{2: (&tailcfg.UserProfile{ID: 2}).View()}
			}
			node.backend.NodeBackend().(interface{ SetNetMap(*netmap.NetworkMap) }).SetNetMap(nm)
			s.setExit(true)
			s.UpdateNetstackIPs(nm)
			p.tun.PeerAPIPort = func(addr netip.Addr) (uint16, bool) {
				return tailnetPeerDNSPort, addr == testNode4 && s.exitContext() != nil
			}
			var destinations []filter.NetPortRange
			if tc.dnsGrant {
				destinations = append(destinations, filter.NetPortRange{
					Net: netip.MustParsePrefix("0.0.0.0/0"), Ports: filter.PortRange{First: 53, Last: 53},
				})
			}
			if tc.guestGrant {
				destinations = append(destinations, filter.NetPortRange{
					Net: self, Ports: filter.PortRange{First: tailnetPeerDNSPort, Last: tailnetPeerDNSPort},
				})
			}
			var locals netipx.IPSetBuilder
			locals.AddPrefix(netip.MustParsePrefix("0.0.0.0/0"))
			localSet, err := locals.IPSet()
			if err != nil {
				t.Fatal(err)
			}
			acl := filter.New([]filter.Match{{
				IPProto: views.SliceOf([]ipproto.Proto{ipproto.TCP}), Srcs: []netip.Prefix{source}, Dsts: destinations,
			}}, nil, localSet, nil, nil, logger.Discard)
			engine.SetFilter(acl)
			p.tun.SetFilter(acl)

			addr := tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom4(guestIP), Port: tailnetPeerDNSPort}
			listener, err := gonet.ListenTCP(guest.stack, addr, ipv4.ProtocolNumber)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var guestDials atomic.Int32
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					guestDials.Add(1)
					go func() { defer conn.Close(); echo(conn) }()
				}
			}()

			if !tc.approved {
				active := s.exitContext()
				if active == nil {
					t.Fatal("missing initial approval")
				}
				exercisePeerDNSGrants(t, p, "before-revocation", true, false)
				if calls := attempts.fallback.take(); len(calls) != 1 {
					t.Fatalf("approved DNS upstream requests = %v, want one", calls)
				}
				s.UpdateNetstackIPs(&netmap.NetworkMap{SelfNode: (&tailcfg.Node{
					Addresses: []netip.Prefix{self}, AllowedIPs: []netip.Prefix{self, tsaddr.AllIPv4()},
				}).View()})
				if active.Err() == nil || s.exitContext() != nil {
					t.Fatal("revocation did not cancel exit")
				}
			}
			exercisePeerDNSGrants(t, p, tc.name, tc.dnsGrant && tc.known && tc.approved, tc.guestGrant && tc.known)
			wantDNS, wantGuest := 0, int32(0)
			if tc.dnsGrant && tc.known && tc.approved {
				wantDNS = 1
			}
			if tc.guestGrant && tc.known {
				wantGuest = 2
			}
			if calls := attempts.fallback.take(); len(calls) != wantDNS {
				t.Errorf("DNS upstream requests = %v, want %d", calls, wantDNS)
			}
			if got := guestDials.Load(); got != wantGuest {
				t.Errorf("guest service dials = %d, want %d", got, wantGuest)
			}
		})
	}
}

func exercisePeerDNSGrants(t *testing.T, peer *tailnetTestPeer, name string, wantDNS, wantGuest bool) {
	t.Helper()
	dial := func(t *testing.T, network string, port uint16) (net.Conn, error) {
		return peer.dial(t, network, testNode4, port, time.Second)
	}
	domain := name + ".peer.example."
	query := new(dns.Msg).SetQuestion(domain, dns.TypeA)
	body, err := query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	target := netip.AddrPortFrom(testNode4, tailnetPeerDNSPort)
	request := append([]byte(fmt.Sprintf("POST /dns-query HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nAccept: %s\r\nUser-Agent: tailscaled/test\r\nContent-Length: %d\r\n\r\n",
		target, tailnetDNSMediaType, tailnetDNSMediaType, len(body))), body...)
	if wantGuest {
		if err := tcpExchange(t, dial, tailnetPeerDNSPort, [][]byte{request}, 0); err != nil {
			t.Errorf("guest service did not receive the original DNS-shaped bytes: %v", err)
		}
	} else {
		conn, err := dial(t, "tcp", tailnetPeerDNSPort)
		if err != nil {
			if wantDNS {
				t.Fatalf("Peer DNS handshake: %v", err)
			}
		} else {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(patience))
			_, err = conn.Write(request)
			var response *http.Response
			if err == nil {
				response, err = http.ReadResponse(bufio.NewReader(conn), nil)
			}
			if err == nil {
				defer response.Body.Close()
			}
			if wantDNS {
				if err != nil || response.StatusCode != http.StatusOK {
					t.Fatalf("Peer DNS response = %v, %v", response, err)
				}
				wire, err := io.ReadAll(response.Body)
				var reply dns.Msg
				if err != nil || reply.Unpack(wire) != nil || reply.Id != query.Id || reply.Rcode != dns.RcodeSuccess ||
					len(reply.Answer) != 1 || len(reply.Question) != 1 || reply.Question[0] != query.Question[0] {
					t.Fatalf("Peer DNS answer = %v, %v", &reply, err)
				}
			} else if err == nil {
				t.Errorf("unauthorized Peer DNS returned status %d", response.StatusCode)
			}
		}
	}
	if err := tcpExchange(t, dial, tailnetPeerDNSPort, [][]byte{[]byte("guest byte stream")}, 0); (err == nil) != wantGuest {
		t.Errorf("guest byte stream success = %v, want %v (%v)", err == nil, wantGuest, err)
	}
}
