//go:build with_tailscale

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv6"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/tailscale/net/packet"
	"github.com/sagernet/tailscale/net/tstun"
	"github.com/sagernet/tailscale/types/ipproto"
	"github.com/sagernet/tailscale/types/logger"
	"github.com/sagernet/tailscale/util/eventbus"
	"github.com/sagernet/tailscale/util/usermetric"
	"github.com/sagernet/tailscale/wgengine/filter"
	"go4.org/netipx"
)

var (
	testNode4 = netip.MustParseAddr("100.113.11.10")
	testNode6 = netip.MustParseAddr("fd7a:115c:a1e0::10")
	testHost  = netip.MustParseAddr("203.0.113.10")
)

type tailnetTestPeer struct {
	stack *stack.Stack
	tun   *tstun.Wrapper
}

func newTailnetTestPeer(t *testing.T, g *Gateway) (*tailnetTestPeer, *tailnetStack) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	link := channel.New(256, 1280, "")
	peer := &tailnetTestPeer{stack: stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})}
	if err := peer.stack.CreateNIC(nicID, link); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []netip.Addr{netip.MustParseAddr("100.113.11.11"), netip.MustParseAddr("fd7a:115c:a1e0::11")} {
		if err := peer.stack.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
			Protocol: family(ip), AddressWithPrefix: tcpip.AddressWithPrefix{
				Address: tcpip.AddrFromSlice(ip.AsSlice()), PrefixLen: ip.BitLen(),
			},
		}, stack.AddressProperties{}); err != nil {
			t.Fatal(err)
		}
	}
	peer.stack.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: nicID}, {Destination: header.IPv6EmptySubnet, NIC: nicID},
	})
	bus := eventbus.New()
	peer.tun = tstun.Wrap(logger.Discard, tstun.NewFake(), new(usermetric.Registry), bus)
	peer.tun.SetFilter(filter.NewAllowAllForTest(logger.Discard))
	peer.tun.SetJailedFilter(filter.NewAllowNone(logger.Discard, &netipx.IPSet{}))
	receiver, err := newTailnetStack(ctx, g, peer.tun.InjectOutbound)
	if err != nil {
		t.Fatal(err)
	}
	n := &tailnetNode{gateway: g, stack: receiver}
	receiver.host = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: testHost.AsSlice(), Mask: net.CIDRMask(24, 32)}}, nil
	}
	receiver.serve = n.serve
	receiver.attach(peer.tun)
	peer.tun.Start()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		const offset = tstun.PacketStartOffset
		bufs, sizes := [][]byte{make([]byte, 65536)}, make([]int, 1)
		for {
			n, err := peer.tun.Read(bufs, sizes, offset)
			if err != nil {
				return
			}
			for i := 0; i < n; i++ {
				data := append([]byte(nil), bufs[i][offset:offset+sizes[i]]...)
				proto := ipv4.ProtocolNumber
				if header.IPVersion(data) == 6 {
					proto = ipv6.ProtocolNumber
				}
				pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(data)})
				link.InjectInbound(proto, pkt)
				pkt.DecRef()
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			pkt := link.ReadContext(ctx)
			if pkt == nil {
				return
			}
			v := pkt.ToView()
			_, _ = peer.tun.Write([][]byte{v.AsSlice()}, 0)
			v.Release()
			pkt.DecRef()
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		receiver.close()
		peer.tun.Close()
		<-readDone
		bus.Close()
		peer.stack.Close()
		link.Close()
		peer.stack.Wait()
	})
	return peer, receiver
}

func family(ip netip.Addr) tcpip.NetworkProtocolNumber {
	if ip.Is4() {
		return ipv4.ProtocolNumber
	}
	return ipv6.ProtocolNumber
}

func (p *tailnetTestPeer) dial(t *testing.T, network string, ip netip.Addr, port uint16, timeout time.Duration) (net.Conn, error) {
	t.Helper()
	ctx := within(t, timeout)
	addr := tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFromSlice(ip.AsSlice()), Port: port}
	if network == "udp" {
		return gonet.DialUDP(p.stack, nil, &addr, family(ip))
	}
	return gonet.DialContextTCP(ctx, p.stack, addr, family(ip))
}

func tailnetRequest(t *testing.T, p *tailnetTestPeer, network string, ip netip.Addr, port uint16, request []byte, reply []byte, timeout time.Duration) error {
	t.Helper()
	conn, err := p.dial(t, network, ip, port, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(request); err != nil {
		return err
	}
	if network == "tcp" {
		_, err = io.ReadFull(conn, reply)
		return err
	}
	n, err := conn.Read(reply)
	if err == nil && n != len(reply) {
		return fmt.Errorf("UDP reply length %d, want %d", n, len(reply))
	}
	return err
}

func TestTailnetPortsReachGuestThroughWireGuardHook(t *testing.T) {
	g, guest := newRig(t, deadExit{})
	p, s := newTailnetTestPeer(t, g)
	var hostAddressesUnavailable atomic.Bool
	listHostAddresses := s.host
	s.host = func() ([]net.Addr, error) {
		if hostAddressesUnavailable.Load() {
			return nil, errors.New("interface enumeration failed")
		}
		return listHostAddresses()
	}
	addr := tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom4(guestIP), Port: 15353}
	tcpServer, err := gonet.ListenTCP(guest.stack, addr, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer tcpServer.Close()
	go func() {
		for {
			conn, err := tcpServer.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	udpServer, err := gonet.DialUDP(guest.stack, &addr, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer udpServer.Close()
	go func() {
		buf := make([]byte, 64)
		for {
			n, src, err := udpServer.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = udpServer.WriteTo(buf[:n], src)
		}
	}()

	msg := []byte("guest echo")
	reply := make([]byte, len(msg))
	if err := tailnetRequest(t, p, "tcp", testNode4, addr.Port, msg, reply, time.Second); err == nil {
		t.Fatal("startup admitted a peer before the node had addresses")
	}
	s.updateIdentity(&tailnetIdentity{addresses: []netip.Addr{testNode4, testNode6}})
	for _, ip := range []netip.Addr{testNode4, testNode6} {
		for _, network := range []string{"tcp", "udp"} {
			if err := tailnetRequest(t, p, network, ip, addr.Port, msg, reply, patience); err != nil || !bytes.Equal(reply, msg) {
				t.Fatalf("%s %s reply=%q err=%v", ip, network, reply, err)
			}
		}
	}
	hostAddressesUnavailable.Store(true)
	if err := tailnetRequest(t, p, "tcp", testNode6, addr.Port, msg, reply, time.Second); err == nil {
		t.Fatal("guest forwarding opened without the host address list")
	}
	hostAddressesUnavailable.Store(false)
	p.tun.SetFilter(filter.NewAllowNone(logger.Discard, &netipx.IPSet{}))
	if err := tailnetRequest(t, p, "tcp", testNode4, addr.Port, msg, reply, time.Second); err == nil {
		t.Fatal("guest forwarding bypassed the Tailscale ACL")
	}
}

func TestTailnetExitRunsOnlyTheGuestPolicy(t *testing.T) {
	traffic, names := startSocks(t), startSocks(t)
	traffic.remap = startBackend(t, echo)
	dnsBackendAddr := startBackend(t, dnsBackend)
	dnsHost, dnsPort, _ := net.SplitHostPort(dnsBackendAddr)
	doc := fmt.Sprintf(`{
	  "outbounds":[%s,%s,{"type":"selector","tag":"selected","outbounds":["traffic"]}],
	  "route":{"rules":[{"inbound":["avm-guest"],"source_ip_cidr":["10.77.0.2/32"],"ip_cidr":["203.0.113.9/32","2001:db8::9/128"],"action":"route","outbound":"selected"}]},
	  "dns":{"servers":[{"type":"tcp","tag":"names","server":%q,"server_port":%s,"detour":"dns-proxy"}],
	         "rules":[{"domain_suffix":["example.com"],"action":"route","server":"names"},{"action":"reject"}]}
	}`, planTestSOCKS(t, traffic.addr, "traffic"), planTestSOCKS(t, names.addr, "dns-proxy"), dnsHost, dnsPort)
	cfg, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	g, _ := newRig(t, exit)
	p, s := newTailnetTestPeer(t, g)
	msg, reply := []byte("exit"), make([]byte, 4)
	dst4, dst6 := netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("2001:db8::9")
	s.setExit(true)
	s.updateIdentity(&tailnetIdentity{addresses: []netip.Addr{testNode4, testNode6}})
	if tailnetRequest(t, p, "tcp", dst4, 80, msg, reply, time.Second) == nil {
		t.Fatal("exit traffic passed before approval")
	}
	s.updateIdentity(&tailnetIdentity{addresses: []netip.Addr{testNode4, testNode6}, approved: true})
	if err := tailnetRequest(t, p, "tcp", dst4, 80, msg, reply, patience); err != nil || !bytes.Equal(reply, msg) {
		t.Fatalf("TCP IPv4 route: %q %v", reply, err)
	}
	if conn, err := p.dial(t, "tcp", dst6, 80, time.Second); err == nil {
		conn.Close()
		t.Fatal("IPv6 exit accepted a handshake")
	} else if !strings.Contains(err.Error(), "refused") {
		t.Fatalf("IPv6 exit did not send a RST: %v", err)
	}
	query6, _ := new(dns.Msg).SetQuestion("example.com.", dns.TypeA).Pack()
	udp6, err := p.dial(t, "udp", dst6, 53, patience)
	if err != nil {
		t.Fatal(err)
	}
	_ = udp6.SetDeadline(time.Now().Add(100 * time.Millisecond))
	_, err = udp6.Write(query6)
	if err == nil {
		_, err = udp6.Read(make([]byte, 512))
	}
	udp6.Close()
	if err == nil || len(names.seen()) != 0 {
		t.Fatalf("IPv6 exit admitted UDP DNS: upstream=%v, err=%v", names.seen(), err)
	}
	if got := traffic.seen(); len(got) != 1 || got[0] != "203.0.113.9:80" {
		t.Fatalf("proxy targets = %v", got)
	}
	for _, ip := range []netip.Addr{testHost, netip.MustParseAddr("127.1.2.3"), netip.IPv6Loopback(), netip.MustParseAddr("203.0.113.8")} {
		if err := tailnetRequest(t, p, "tcp", ip, 80, msg, reply, time.Second); err == nil {
			t.Fatalf("blocked exit destination %s succeeded", ip)
		}
	}
	if got := traffic.seen(); len(got) != 1 {
		t.Fatalf("blocked targets reached proxy: %v", got)
	}
	if tailnetRequest(t, p, "udp", dst4, 443, msg, reply, time.Second) == nil {
		t.Fatal("non-DNS UDP left through the exit")
	}
	if got := traffic.seen(); len(got) != 1 {
		t.Fatalf("non-DNS UDP reached the proxy: %v", got)
	}
	for _, network := range []string{"udp", "tcp"} {
		query := new(dns.Msg)
		query.SetQuestion("example.com.", dns.TypeA)
		wire, _ := query.Pack()
		conn, err := p.dial(t, network, dst4, 53, patience)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(patience))
		var size [2]byte
		if network == "tcp" {
			binary.BigEndian.PutUint16(size[:], uint16(len(wire)))
			wire = append(size[:], wire...)
		}
		if _, err := conn.Write(wire); err != nil {
			t.Fatal(err)
		}
		var data []byte
		if network == "tcp" {
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				t.Fatal(err)
			}
			data = make([]byte, binary.BigEndian.Uint16(size[:]))
			_, err = io.ReadFull(conn, data)
		} else {
			data = make([]byte, 4096)
			var n int
			n, err = conn.Read(data)
			data = data[:n]
		}
		_ = conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		answer := new(dns.Msg)
		if err := answer.Unpack(data); err != nil || !answer.Response || answer.Id != query.Id {
			t.Fatalf("%s DNS response was %v (%v)", network, answer, err)
		}
	}
	if got := names.seen(); len(got) != 2 || !strings.HasSuffix(got[0], ":"+dnsPort) {
		t.Fatalf("DNS did not select the configured proxy: %v", got)
	}
	active := s.exitContext()
	s.setExit(false)
	if active.Err() == nil || s.exitContext() != nil {
		t.Fatal("disabling the exit did not cancel active flows")
	}
	s.setExit(true)
	g.SwitchExit(deadExit{})
	if tailnetRequest(t, p, "tcp", dst4, 80, msg, reply, time.Second) == nil {
		t.Fatal("exit traffic passed with no available exit")
	}
}

func TestTailnetDropsICMPBeforeAnyFlow(t *testing.T) {
	g, _ := newRig(t, deadExit{})
	p, s := newTailnetTestPeer(t, g)
	s.updateIdentity(&tailnetIdentity{addresses: []netip.Addr{testNode4, testNode6}, approved: true})
	s.setExit(true)
	for _, h := range []packet.Header{
		&packet.ICMP4Header{IP4Header: packet.IP4Header{
			IPProto: ipproto.ICMPv4, Src: netip.MustParseAddr("100.113.11.11"), Dst: netip.MustParseAddr("203.0.113.9"),
		}, Type: packet.ICMP4EchoRequest},
		&packet.ICMP6Header{IP6Header: packet.IP6Header{
			IPProto: ipproto.ICMPv6, Src: netip.MustParseAddr("fd7a:115c:a1e0::11"), Dst: netip.MustParseAddr("2001:db8::9"),
		}, Type: packet.ICMP6EchoRequest},
	} {
		wire := packet.Generate(h, make([]byte, 12))
		parsed := new(packet.Parsed)
		parsed.Decode(wire)
		if !parsed.IsEchoRequest() {
			t.Fatal("fixture was not an echo request")
		}
		if n, err := p.tun.Write([][]byte{wire}, 0); err != nil || n != 0 {
			t.Fatalf("ICMP passed the ingress interceptor: writes=%d, err=%v", n, err)
		}
	}
	if len(s.slots) != 0 {
		t.Fatal("ICMP created a flow")
	}
}

func TestNeitherIngressCanDialHostAfterDirectRouteRewritesTarget(t *testing.T) {
	host, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	doc := fmt.Sprintf(`{
	  "avm_allow_host_direct":true,
	  "outbounds":[{"type":"direct","tag":"avm-host-direct"}],
	  "route":{"rules":[{"ip_cidr":["203.0.113.9/32"],"action":"route","outbound":"avm-host-direct",
	                     "override_address":"127.0.0.1","override_port":%d}]}
	}`, host.Addr().(*net.TCPAddr).Port)
	cfg, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	_, clients := policyClients(t, exit)
	for name, dial := range clients {
		if err := tcpExchange(t, dial, 80, [][]byte{[]byte("x")}, 0); err == nil {
			t.Fatalf("rewritten %s request succeeded", name)
		}
	}
	_ = host.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := host.Accept(); err == nil {
		conn.Close()
		t.Fatal("explicit direct route dialed host loopback")
	}
}
