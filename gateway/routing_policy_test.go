//go:build with_tailscale

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/service"
)

var policyTarget = netip.MustParseAddr("203.0.113.9")

type policyClient func(t *testing.T, network string, port uint16) (net.Conn, error)

func policyClients(t *testing.T, exit Exit) (*Gateway, map[string]policyClient) {
	t.Helper()
	return policyClientsFor(t, exit, policyTarget)
}

func policyClientsFor(t *testing.T, exit Exit, target netip.Addr) (*Gateway, map[string]policyClient) {
	t.Helper()
	g, guest := newRig(t, exit)
	peer, stack := newTailnetTestPeer(t, g)
	stack.updateIdentity(&tailnetIdentity{addresses: []netip.Addr{testNode4, testNode6}, approved: true})
	stack.setExit(true)
	return g, map[string]policyClient{
		"guest": func(t *testing.T, network string, port uint16) (net.Conn, error) {
			if network == "udp" {
				dst := &tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom4(target.As4()), Port: port}
				return gonet.DialUDP(guest.stack, nil, dst, ipv4.ProtocolNumber)
			}
			return guest.dialTCP(within(t, patience), netip.AddrPortFrom(target, port).String())
		},
		"tailnet": func(t *testing.T, network string, port uint16) (net.Conn, error) {
			return peer.dial(t, network, target, port, patience)
		},
	}
}

func startPolicy(t *testing.T, doc string) *SingExit {
	t.Helper()
	cfg, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	return exit
}

func TestBothIngressesUseIPAndDefaultWhenWebPrefaceIsUnrecognized(t *testing.T) {
	ipRoute, fallback := startSocksWithTarget(t, func(_ string, conn net.Conn) { echo(conn) }), startSocksWithTarget(t, func(_ string, conn net.Conn) { echo(conn) })
	exit := startPolicy(t, fmt.Sprintf(`{
		"outbounds":[%s,%s],
		"route":{"rules":[{"ip_cidr":["203.0.113.9/32"],"port":[80],"outbound":"ip"}],"final":"default"}
	}`, planTestSOCKS(t, ipRoute.addr, "ip"), planTestSOCKS(t, fallback.addr, "default")))
	_, clients := policyClients(t, exit)
	for name, dial := range clients {
		t.Run(name, func(t *testing.T) {
			if err := tcpExchange(t, dial, 80, [][]byte{[]byte("BINARY payload\r\n")}, 0); err != nil {
				t.Fatal("unknown HTTP preface:", err)
			}
			if err := tcpExchange(t, dial, 443, [][]byte{{22, 0, 0, 0, 0, 1}}, 0); err != nil {
				t.Fatal("unknown TLS preface:", err)
			}
		})
	}
	for proxy, port := range map[*socksServer]uint16{ipRoute: 80, fallback: 443} {
		want := netip.AddrPortFrom(policyTarget, port).String()
		if got := proxy.seen(); len(got) != len(clients) || got[0] != want || got[1] != want {
			t.Fatalf("port %d reached %v", port, got)
		}
	}
}

func tcpExchange(t *testing.T, dial policyClient, port uint16, fragments [][]byte, gap time.Duration) error {
	t.Helper()
	conn, err := dial(t, "tcp", port)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(patience))
	for _, fragment := range fragments {
		time.Sleep(gap)
		if _, err := conn.Write(fragment); err != nil {
			return err
		}
	}
	want := bytes.Join(fragments, nil)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if !bytes.Equal(want, got) {
		return fmt.Errorf("received %x, want %x", got, want)
	}
	return nil
}

func dnsExchange(t *testing.T, dial policyClient, network, domain string, typ uint16, timeout time.Duration) (*dns.Msg, error) {
	t.Helper()
	conn, err := dial(t, network, 53)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	query := new(dns.Msg).SetQuestion(domain, typ)
	wire, err := query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if network == "tcp" {
		wire = append(binary.BigEndian.AppendUint16(nil, uint16(len(wire))), wire...)
	}
	if _, err := conn.Write(wire); err != nil {
		return nil, err
	}
	if network == "tcp" {
		var size [2]byte
		if _, err = io.ReadFull(conn, size[:]); err != nil {
			return nil, err
		}
		wire = make([]byte, binary.BigEndian.Uint16(size[:]))
		_, err = io.ReadFull(conn, wire)
	} else {
		wire = make([]byte, 4096)
		var n int
		n, err = conn.Read(wire)
		wire = wire[:n]
	}
	if err != nil {
		return nil, err
	}
	reply := new(dns.Msg)
	if err := reply.Unpack(wire); err != nil {
		return nil, err
	}
	if !reply.Response || reply.Id != query.Id || len(reply.Question) != 1 || reply.Question[0] != query.Question[0] {
		t.Fatalf("unexpected DNS response: %v", reply)
	}
	return reply, nil
}

func startPolicyDNS(t *testing.T) string {
	t.Helper()
	return startBackend(t, servePolicyDNS)
}

func servePolicyDNS(conn net.Conn) {
	dc := &dns.Conn{Conn: conn}
	query, err := dc.ReadMsg()
	if err != nil {
		return
	}
	reply := new(dns.Msg).SetReply(query)
	name := query.Question[0].Name
	a, _ := dns.NewRR(name + " 600 IN A " + policyTarget.String())
	https, _ := dns.NewRR(name + " 600 IN HTTPS 1 public.example.")
	svcb, _ := dns.NewRR(name + " 600 IN SVCB 1 public.example.")
	reply.Answer = []dns.RR{a}
	if query.Question[0].Qtype != dns.TypeA {
		reply.Answer = append(reply.Answer, https)
		reply.Extra = append(reply.Extra, svcb)
	}
	_ = dc.WriteMsg(reply)
}

func TestBothIngressesKeepDomainTrafficAndDNSOnTheirRule(t *testing.T) {
	dnsAddr := startPolicyDNS(t)
	dnsHost, dnsPort, _ := net.SplitHostPort(dnsAddr)
	serveTarget := func(target string, conn net.Conn) {
		if target == dnsAddr {
			servePolicyDNS(conn)
			return
		}
		echo(conn)
	}
	rule, next, ordinary := startSocksWithTarget(t, serveTarget), startSocksWithTarget(t, serveTarget), startSocksWithTarget(t, serveTarget)
	exit := startPolicy(t, fmt.Sprintf(`{
		"outbounds":[%s,%s,%s],
		"route":{"rules":[{"action":"sniff","sniffer":["tls","http"]},
			{"domain_suffix":"policy.example","outbound":"rule"},
			{"domain":"www.policy.example","outbound":"next"}],"final":"ordinary"},
		"dns":{"servers":[
		    {"type":"tcp","tag":"rule-dns","server":%q,"server_port":%s,"detour":"rule"},
		    {"type":"tcp","tag":"next-dns","server":%q,"server_port":%s,"detour":"next"},
		    {"type":"tcp","tag":"ordinary-dns","server":%q,"server_port":%s,"detour":"ordinary"}],
		    "rules":[{"domain_suffix":"policy.example","server":"rule-dns"},
		             {"domain":"www.policy.example","server":"next-dns"}],"final":"ordinary-dns"}
	}`, planTestSOCKS(t, rule.addr, "rule"), planTestSOCKS(t, next.addr, "next"),
		planTestSOCKS(t, ordinary.addr, "ordinary"), dnsHost, dnsPort, dnsHost, dnsPort, dnsHost, dnsPort))
	_, clients := policyClients(t, exit)
	const domain = "www.policy.example."
	const delay = 400 * time.Millisecond
	hello := splitClientHello(clientHello(t, "www.policy.example"))
	http := [][]byte{[]byte("GET / HTTP/1.1\r\nHo"), []byte("st: WWW.POLICY.EXAMPLE.\r\n\r\n")}
	plain := [][]byte{[]byte("plain TCP payload")}
	for name, dial := range clients {
		t.Run(name+"/healthy", func(t *testing.T) {
			for _, network := range []string{"tcp", "udp"} {
				reply, err := dnsExchange(t, dial, network, domain, dns.TypeA, patience)
				if err != nil || len(reply.Answer) != 1 {
					t.Fatalf("%s DNS through rule: %v, %v", network, reply, err)
				}
				if a, ok := reply.Answer[0].(*dns.A); !ok || a.A.String() != policyTarget.String() {
					t.Fatalf("%s DNS answer for the TCP target: %v", network, reply.Answer[0])
				}
			}
			if err := tcpExchange(t, dial, 22, plain, 0); err != nil {
				t.Fatalf("TCP routed by DNS mapping: %v", err)
			}
			if err := tcpExchange(t, dial, 443, hello, delay); err != nil {
				t.Fatalf("delayed TLS: %v", err)
			}
			if err := tcpExchange(t, dial, 80, http, delay); err != nil {
				t.Fatalf("delayed HTTP: %v", err)
			}
		})
	}
	if got := rule.seen(); len(got) != 7 {
		t.Fatalf("selected node received %v, want 4 web + 2 plain TCP + 1 DNS connection", got)
	}
	if err := rule.listener.Close(); err != nil {
		t.Fatal(err)
	}
	// Exercise the network-change reset without touching host interfaces.
	service.FromContext[adapter.NetworkManager](exit.ctx).ResetNetwork()
	exit.router.ResetNetwork()
	for name, dial := range clients {
		t.Run(name+"/failed", func(t *testing.T) {
			if err := tcpExchange(t, dial, 443, hello, delay); err == nil {
				t.Error("delayed matching TLS escaped")
			}
			if err := tcpExchange(t, dial, 80, http, delay); err == nil {
				t.Error("matching HTTP escaped")
			}
			if err := tcpExchange(t, dial, 22, plain, 0); err == nil {
				t.Error("TCP routed by DNS mapping escaped")
			}
			for _, network := range []string{"tcp", "udp"} {
				if reply, err := dnsExchange(t, dial, network, domain, dns.TypeA, 3*time.Second); err == nil {
					t.Errorf("%s DNS escaped with response %v", network, reply)
				}
			}
		})
	}
	if got := next.seen(); len(got) != 0 {
		t.Errorf("later rule received %v", got)
	}
	if got := ordinary.seen(); len(got) != 0 {
		t.Fatalf("default received %v", got)
	}
	for name, dial := range clients {
		t.Run(name+"/default-is-live", func(t *testing.T) {
			if err := tcpExchange(t, dial, 443, [][]byte{clientHello(t, "ordinary.example")}, 0); err != nil {
				t.Fatalf("SNI must take precedence over the DNS mapping: %v", err)
			}
			if err := tcpExchange(t, dial, 80, [][]byte{[]byte("GET / HTTP/1.1\r\nHost: ordinary.example\r\n\r\n")}, 0); err != nil {
				t.Fatalf("HTTP Host must take precedence over the DNS mapping: %v", err)
			}
		})
	}
	if got := ordinary.seen(); len(got) != 4 {
		t.Fatalf("default should see only the unrelated HTTP and TLS connections: %v", got)
	}
	for name, dial := range clients {
		if reply, err := dnsExchange(t, dial, "tcp", "ordinary.example.", dns.TypeA, patience); err != nil || len(reply.Answer) != 1 {
			t.Fatalf("%s default DNS: %v, %v", name, reply, err)
		}
	}
	if got := ordinary.seen(); len(got) != 5 {
		t.Fatalf("default should also see one DNS cache miss: %v", got)
	}
}

func TestBothIngressesFilterDNSServiceBindings(t *testing.T) {
	dnsAddr := startPolicyDNS(t)
	dnsHost, dnsPort, _ := net.SplitHostPort(dnsAddr)
	for _, mode := range []string{"standard", "chain"} {
		t.Run(mode, func(t *testing.T) {
			upstream := startSocks(t)
			var document string
			if mode == "standard" {
				// Enabling LAN DNS must preserve the original implicit DNS final.
				document = fmt.Sprintf(`{"avm_lan_route":"host","outbounds":[%s],"dns":{"servers":[
					{"type":"tcp","tag":"up","server":%q,"server_port":%s,"detour":"proxy"}]}}`,
					planTestSOCKS(t, upstream.addr, "proxy"), dnsHost, dnsPort)
			} else {
				document = fmt.Sprintf(`{"dns":%q,"active":"proxy","chains":{"proxy":[%s]}}`, dnsAddr, hop(upstream.addr))
			}
			_, clients := policyClients(t, startPolicy(t, document))
			for name, dial := range clients {
				for _, network := range []string{"tcp", "udp"} {
					t.Run(name+"/"+network, func(t *testing.T) {
						domain := name + "-" + network + ".site.example."
						for _, typ := range []uint16{dns.TypeHTTPS, dns.TypeSVCB, dns.TypeANY} {
							reply, err := dnsExchange(t, dial, network, domain, typ, patience)
							if err != nil {
								t.Fatal(err)
							}
							want := 0
							if typ == dns.TypeANY {
								want = 1
							}
							if reply.Rcode != dns.RcodeSuccess || len(reply.Answer) != want ||
								(want == 1 && reply.Answer[0].Header().Rrtype != dns.TypeA) || len(reply.Extra) != 0 {
								t.Fatalf("query type %d: %v", typ, reply)
							}
						}
					})
				}
			}
			if got := upstream.seen(); len(got) != 4 {
				t.Fatalf("proxy should only receive the four ANY queries: %v", got)
			}
		})
	}
}

func TestBothIngressesBlockWhenEveryGroupMemberIsDown(t *testing.T) {
	echoAddr := startBackend(t, echo)
	dnsAddr := startPolicyDNS(t)
	dnsHost, dnsPort, _ := net.SplitHostPort(dnsAddr)
	a, b, ordinary := startSocks(t), startSocks(t), startSocks(t)
	ordinary.remap, ordinary.keep = echoAddr, dnsAddr
	a.listener.Close()
	b.listener.Close()
	for _, group := range []string{
		`{"type":"selector","tag":"group","outbounds":["a","b"]}`,
		`{"type":"urltest","tag":"group","outbounds":["a","b"],"url":"http://127.0.0.1/"}`,
	} {
		exit := startPolicy(t, fmt.Sprintf(`{
			"outbounds":[%s,%s,%s,%s],
			"route":{"rules":[{"domain_suffix":"policy.example","outbound":"group"}],"final":"ordinary"},
			"dns":{"servers":[{"type":"tcp","tag":"group-dns","server":%q,"server_port":%s,"detour":"group"},
			{"type":"tcp","tag":"ordinary-dns","server":%q,"server_port":%s,"detour":"ordinary"}],
			"rules":[{"domain_suffix":"policy.example","server":"group-dns"}],"final":"ordinary-dns"}
		}`, planTestSOCKS(t, a.addr, "a"), planTestSOCKS(t, b.addr, "b"), planTestSOCKS(t, ordinary.addr, "ordinary"),
			group, dnsHost, dnsPort, dnsHost, dnsPort))
		_, clients := policyClients(t, exit)
		for name, dial := range clients {
			if err := tcpExchange(t, dial, 80, [][]byte{[]byte("GET / HTTP/1.1\r\nHost: www.policy.example\r\n\r\n")}, 0); err == nil {
				t.Errorf("%s used another route with %s", name, group)
			}
			if reply, err := dnsExchange(t, dial, "tcp", "www.policy.example.", dns.TypeA, patience); err == nil {
				t.Errorf("%s resolved via another upstream with %s: %v", name, group, reply)
			}
		}
	}
	if got := ordinary.seen(); len(got) != 0 {
		t.Fatalf("default received %v", got)
	}
}

func TestSwitchCancelsPendingWebPrefacesOnBothIngresses(t *testing.T) {
	backend := startBackend(t, echo)
	old, next := startSocks(t), startSocks(t)
	old.remap, next.remap = backend, backend
	makeExit := func(proxy *socksServer) *SingExit {
		return startPolicy(t, fmt.Sprintf(`{"outbounds":[%s],"route":{"final":"proxy"}}`, planTestSOCKS(t, proxy.addr, "proxy")))
	}
	g, clients := policyClients(t, makeExit(old))
	candidate := makeExit(next)
	hello := clientHello(t, "ordinary.example")
	conns := map[string]net.Conn{}
	for name, dial := range clients {
		conn, err := dial(t, "tcp", 443)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetWriteDeadline(time.Now().Add(patience))
		if _, err := conn.Write(hello[:7]); err != nil {
			t.Fatal(err)
		}
		conns[name] = conn
	}
	g.SwitchExit(candidate)
	for name, conn := range conns {
		_ = conn.SetDeadline(time.Now().Add(patience))
		if _, err := conn.Write(hello[7:]); err == nil {
			if _, err := conn.Read(make([]byte, 1)); err == nil {
				t.Fatalf("%s carried a connection from before the switch", name)
			} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Fatalf("%s left the old connection open across the switch", name)
			}
		}
	}
	if len(old.seen()) != 0 || len(next.seen()) != 0 {
		t.Fatalf("partial TLS reached a proxy: old=%v new=%v", old.seen(), next.seen())
	}
	for name, dial := range clients {
		if err := tcpExchange(t, dial, 443, [][]byte{hello}, 0); err != nil {
			t.Fatalf("%s could not reconnect through the new exit: %v", name, err)
		}
	}
}

// 保留无 gVisor 的竞态覆盖；完整双入口路径由下面的端到端测试验证。
func TestDNSChainUsesBothHopsAndFailsClosed(t *testing.T) {
	for _, failed := range []string{"first", "last"} {
		t.Run(failed, func(t *testing.T) {
			first := startSocks(t)
			last := startSocksWithTarget(t, func(_ string, conn net.Conn) { servePolicyDNS(conn) })
			fallback := startSocksWithTarget(t, func(_ string, conn net.Conn) { servePolicyDNS(conn) })
			first.remap = last.addr
			lastNode := strings.TrimSuffix(planTestSOCKS(t, last.addr, "last"), "}") + `,"detour":"first"}`
			exit := startPolicy(t, fmt.Sprintf(`{
		"outbounds":[%s,%s,%s],
		"route":{"final":"ordinary"},
		"dns":{"servers":[
			{"type":"tcp","tag":"chain-dns","server":"127.0.0.1","detour":"last"},
			{"type":"tcp","tag":"default-dns","server":"127.0.0.1","detour":"ordinary"}],
			"rules":[{"domain_suffix":"chain.example","server":"chain-dns"}],"final":"default-dns"}
	}`, planTestSOCKS(t, first.addr, "first"), lastNode, planTestSOCKS(t, fallback.addr, "ordinary")))
			query := func(name string) (*dns.Msg, error) {
				return resolveDNS(context.Background(), exit, "", new(dns.Msg).SetQuestion(name, dns.TypeA))
			}
			if reply, err := query("live.chain.example."); err != nil || len(reply.Answer) != 1 {
				t.Fatalf("双跳 DNS: %v, %v", reply, err)
			}
			if got := first.seen(); !slices.Equal(got, []string{last.addr}) {
				t.Fatalf("第一跳请求 = %v", got)
			}
			if got := last.seen(); !slices.Equal(got, []string{"127.0.0.1:53"}) {
				t.Fatalf("第二跳请求 = %v", got)
			}
			hop := first
			if failed == "last" {
				hop = last
			}
			if err := hop.listener.Close(); err != nil {
				t.Fatal(err)
			}
			if reply, err := query("failed.chain.example."); err == nil {
				t.Fatalf("%s 跳失效后仍得到答复：%v", failed, reply)
			}
			if got := fallback.seen(); len(got) != 0 {
				t.Fatalf("失败的 DNS 请求进入默认线路：%v", got)
			}
			if reply, err := query("ordinary.example."); err != nil || len(reply.Answer) != 1 {
				t.Fatalf("默认线路对照：%v, %v", reply, err)
			}
		})
	}
}

func TestBothIngressesKeepStandardChainOnItsHopsAfterFailure(t *testing.T) {
	_ = listenTestLoopback(t, "tcp4", "127.0.0.1:0")
	const dnsTarget = "127.0.0.1:53"
	const matchedPort = 12345
	payload := [][]byte{[]byte("chain payload")}
	serveTarget := func(target string, conn net.Conn) {
		if target == dnsTarget {
			servePolicyDNS(conn)
		} else {
			echo(conn)
		}
	}
	for _, failed := range []string{"first", "last"} {
		t.Run(failed, func(t *testing.T) {
			first, last, fallback := startSocks(t), startSocksWithTarget(t, serveTarget), startSocksWithTarget(t, serveTarget)
			first.remap = last.addr
			lastNode := strings.TrimSuffix(planTestSOCKS(t, last.addr, "last"), "}") + `,"detour":"first"}`
			exit := startPolicy(t, fmt.Sprintf(`{
				"outbounds":[%s,%s,%s],
				"route":{"rules":[{"port":%d,"outbound":"last"}],"final":"ordinary"},
				"dns":{"servers":[
					{"type":"tcp","tag":"chain-dns","server":"127.0.0.1","detour":"last"},
					{"type":"tcp","tag":"default-dns","server":"127.0.0.1","detour":"ordinary"}],
					"rules":[{"domain_suffix":"chain.example","server":"chain-dns"}],"final":"default-dns"}
			}`, planTestSOCKS(t, first.addr, "first"), lastNode, planTestSOCKS(t, fallback.addr, "ordinary"), matchedPort))
			_, clients := policyClients(t, exit)
			for _, name := range []string{"guest", "tailnet"} {
				dial := clients[name]
				if err := tcpExchange(t, dial, matchedPort, payload, 0); err != nil {
					t.Fatalf("%s TCP through both hops: %v", name, err)
				}
				reply, err := dnsExchange(t, dial, "tcp", name+".live.chain.example.", dns.TypeA, patience)
				if err != nil || len(reply.Answer) != 1 {
					t.Fatalf("%s DNS through both hops: %v, %v", name, reply, err)
				}
			}
			finalTarget := netip.AddrPortFrom(policyTarget, matchedPort).String()
			if got := first.seen(); !slices.Equal(got, []string{last.addr, last.addr, last.addr, last.addr}) {
				t.Fatalf("first hop targets = %v, want only %s", got, last.addr)
			}
			if got := last.seen(); !slices.Equal(got, []string{finalTarget, dnsTarget, finalTarget, dnsTarget}) {
				t.Fatalf("last hop targets = %v", got)
			}
			hop := first
			wantFirst := 4
			if failed == "last" {
				hop = last
				wantFirst += 2 * len(clients)
			}
			if err := hop.listener.Close(); err != nil {
				t.Fatal(err)
			}
			for name, dial := range clients {
				if err := tcpExchange(t, dial, matchedPort, payload, 0); err == nil {
					t.Errorf("%s TCP escaped with the %s hop down", name, failed)
				}
				if reply, err := dnsExchange(t, dial, "tcp", name+".failed.chain.example.", dns.TypeA, patience); err == nil {
					t.Errorf("%s DNS escaped with the %s hop down: %v", name, failed, reply)
				}
			}
			if got := first.seen(); !slices.Equal(got, slices.Repeat([]string{last.addr}, wantFirst)) {
				t.Errorf("first hop targets after failure = %v, want %d requests for %s", got, wantFirst, last.addr)
			}
			if got := last.seen(); len(got) != 4 {
				t.Errorf("last hop targets after failure = %v, want only the four controls", got)
			}
			if got := fallback.seen(); len(got) != 0 {
				t.Errorf("default route received %v", got)
			}
			for name, dial := range clients {
				if err := tcpExchange(t, dial, matchedPort+1, payload, 0); err != nil {
					t.Fatalf("%s default route control: %v", name, err)
				}
				if reply, err := dnsExchange(t, dial, "tcp", name+".ordinary.example.", dns.TypeA, patience); err != nil || len(reply.Answer) != 1 {
					t.Fatalf("%s default DNS control: %v, %v", name, reply, err)
				}
			}
			if got := fallback.seen(); len(got) != 2*len(clients) {
				t.Errorf("default route control requests = %v", got)
			}
		})
	}
}
