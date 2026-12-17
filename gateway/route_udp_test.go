package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/quic-go"
	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
)

func udpPolicy(t *testing.T, outbounds, rules, final string) *SingExit {
	t.Helper()
	// The settings page's rules begin with this one.
	if rules != "" {
		rules = "," + rules
	}
	rules = `{"action":"sniff","sniffer":["tls","http"]}` + rules
	config, err := ParseConfig([]byte(fmt.Sprintf(`{"outbounds":[%s],"route":{"rules":[%s],"final":%q},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}}`, outbounds, rules, final)))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	return exit
}

func guestUDP(t *testing.T, g *guest, address string) net.Conn {
	t.Helper()
	to := netip.MustParseAddrPort(address)
	conn, err := gonet.DialUDP(g.stack, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(to.Addr().As4()), Port: to.Port()}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func answered(conn net.Conn, payload string, wait time.Duration) bool {
	_, _ = conn.Write([]byte(payload))
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	reply := make([]byte, 2048)
	n, err := conn.Read(reply)
	return err == nil && string(reply[:n]) == payload
}

func TestUDPGoesThroughTheRoutedExit(t *testing.T) {
	node := startSocks(t)
	_, guest := newRig(t, udpPolicy(t, planTestSOCKS(t, node.addr, "node"), "", "node"))
	conn := guestUDP(t, guest, "93.184.216.34:123")
	if !answered(conn, "first", patience) || !answered(conn, "second", patience) {
		t.Fatalf("no reply through the node, which saw %v", node.seen())
	}
	if got := node.seen(); !slices.Equal(got, []string{"93.184.216.34:123", "93.184.216.34:123"}) {
		t.Fatalf("node saw %v", got)
	}
}

// Whatever cannot carry the datagram, it must not leave by any other way.
func TestUDPThatCannotBeCarriedIsDropped(t *testing.T) {
	other, dead := startSocks(t), startSocks(t)
	dead.listener.Close()
	proxy := startConnectProxy(t)
	httpOnly := func(tag string) string {
		_, port, _ := net.SplitHostPort(proxy)
		return fmt.Sprintf(`{"type":"http","tag":%q,"server":"127.0.0.1","server_port":%s}`, tag, port)
	}
	behindHTTP := startSocks(t)
	chained := planTestSOCKS(t, behindHTTP.addr, "chained")
	chained = chained[:len(chained)-1] + `,"detour":"lower"}`
	for name, c := range map[string]struct{ outbounds, rule string }{
		"an HTTP node":           {httpOnly("node"), `{"ip_cidr":["93.184.216.0/24"],"outbound":"node"}`},
		"a chain over HTTP":      {chained + "," + httpOnly("lower"), `{"ip_cidr":["93.184.216.0/24"],"outbound":"chained"}`},
		"a node that is down":    {planTestSOCKS(t, dead.addr, "node"), `{"ip_cidr":["93.184.216.0/24"],"outbound":"node"}`},
		"a rule that rejects it": {planTestSOCKS(t, dead.addr, "node"), `{"ip_cidr":["93.184.216.0/24"],"action":"reject"}`},
	} {
		exit := udpPolicy(t, c.outbounds+","+planTestSOCKS(t, other.addr, "other"), c.rule, "other")
		_, guest := newRig(t, exit)
		if answered(guestUDP(t, guest, "93.184.216.34:123"), "ntp", time.Second) {
			t.Errorf("%s: got a reply", name)
		}
	}
	if got := append(other.seen(), behindHTTP.seen()...); len(got) != 0 {
		t.Fatalf("datagrams went another way: %v", got)
	}
}

// startConnectProxy is a working HTTP proxy, which can carry TCP and no UDP.
func startConnectProxy(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream, err := net.Dial("tcp", r.Host)
		if err != nil || r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		_, _ = io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
		relayTCP(context.Background(), client, upstream)
	}))
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

// quicHello returns the datagrams a real client opens a connection with.
func quicHello(t *testing.T, name string) []string {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go quic.DialAddr(ctx, server.LocalAddr().String(), &tls.Config{ServerName: name, NextProtos: []string{"h3"}, InsecureSkipVerify: true}, nil)
	var datagrams []string
	buffer := make([]byte, 2048)
	_ = server.SetReadDeadline(time.Now().Add(patience))
	for {
		n, err := server.Read(buffer)
		if err != nil {
			break
		}
		datagrams = append(datagrams, string(buffer[:n]))
		// Only the first flight, not what is sent again for want of an answer.
		_ = server.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	}
	if len(datagrams) == 0 {
		t.Fatal("no QUIC datagrams")
	}
	return datagrams
}

func TestQUICIsRoutedByServerName(t *testing.T) {
	claude, ordinary := startSocks(t), startSocks(t)
	exit := udpPolicy(t, planTestSOCKS(t, claude.addr, "claude")+","+planTestSOCKS(t, ordinary.addr, "ordinary"),
		`{"domain_suffix":["anthropic.example"],"outbound":"claude"}`, "ordinary")
	_, guest := newRig(t, exit)
	conn := guestUDP(t, guest, "93.184.216.34:443")
	hello := quicHello(t, "api.anthropic.example")
	for _, datagram := range hello {
		_, _ = conn.Write([]byte(datagram))
	}
	deadline := time.Now().Add(patience)
	for len(claude.seen()) < len(hello) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := claude.seen(); len(got) != len(hello) {
		t.Fatalf("the named exit saw %d of %d datagrams", len(got), len(hello))
	}
	// Without a readable name there is nothing to choose a route by.
	if answered(guestUDP(t, guest, "93.184.216.35:443"), "not QUIC", time.Second) {
		t.Error("carried a datagram without a server name")
	}
	if got := ordinary.seen(); len(got) != 0 {
		t.Fatalf("the default exit saw %v", got)
	}
}

func TestUDPToPrivateAddressesNeedsTheLANOptIn(t *testing.T) {
	node := startSocks(t)
	_, guest := newRig(t, udpPolicy(t, planTestSOCKS(t, node.addr, "node"), "", "node"))
	for _, address := range []string{"192.168.1.1:123", "100.100.100.100:123", "10.77.0.9:123", "224.0.0.251:5353"} {
		if answered(guestUDP(t, guest, address), "x", 200*time.Millisecond) {
			t.Errorf("%s answered", address)
		}
	}
	if got := node.seen(); len(got) != 0 {
		t.Fatalf("node saw %v", got)
	}
}

func TestSwitchingExitsEndsUDPFlows(t *testing.T) {
	node := startSocks(t)
	gateway, guest := newRig(t, udpPolicy(t, planTestSOCKS(t, node.addr, "node"), "", "node"))
	conn := guestUDP(t, guest, "93.184.216.34:123")
	if !answered(conn, "before", patience) {
		t.Fatal("no reply before the switch")
	}
	gateway.SwitchExit(deadExit{})
	if answered(conn, "after", time.Second) || len(node.seen()) != 1 {
		t.Fatalf("the old exit still carried it: %v", node.seen())
	}
}

func TestHostDirectUDPRefusesTheHostAndItsNetworks(t *testing.T) {
	config, err := ParseConfig([]byte(`{"avm_allow_host_direct":true,
		"outbounds":[{"type":"direct","tag":"avm-host-direct"}],"route":{"final":"avm-host-direct"},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	out, _ := exit.instance.Outbound().Outbound(hostDirect)
	ctx := adapter.WithContext(within(t, patience), &adapter.InboundContext{Inbound: guestInbound, Network: "udp"})
	for _, address := range []string{"127.0.0.1:9", "192.168.1.1:9", "100.100.100.100:53"} {
		if conn, err := out.ListenPacket(ctx, M.ParseSocksaddr(address)); err == nil {
			conn.Close()
			t.Errorf("opened a socket for %s", address)
		}
		if conn, err := out.DialContext(ctx, "udp", M.ParseSocksaddr(address)); err == nil {
			conn.Close()
			t.Errorf("connected to %s", address)
		}
	}
	conn, err := out.ListenPacket(ctx, M.ParseSocksaddr("93.184.216.34:9"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The socket is not tied to that address, so later datagrams are checked too.
	if _, err := conn.WriteTo([]byte("x"), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:9"))); err == nil {
		t.Error("sent to the host")
	}
}
