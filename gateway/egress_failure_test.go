//go:build with_tailscale

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/service"
)

var errTestUpstream = errors.New("test upstream unavailable")

type egressAttempts struct {
	mu     sync.Mutex
	calls  []string
	notify chan struct{}
}

func newEgressAttempts() *egressAttempts {
	return &egressAttempts{notify: make(chan struct{}, 1)}
}

func (a *egressAttempts) record(network, target string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, network+" "+target)
	select {
	case a.notify <- struct{}{}:
	default:
	}
}

func (a *egressAttempts) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := a.calls
	a.calls = nil
	select {
	case <-a.notify:
	default:
	}
	return calls
}

type memoryOutbound struct {
	outbound.Adapter
	attempts *egressAttempts
	fail     bool
}

func (o *memoryOutbound) DialContext(_ context.Context, network string, target M.Socksaddr) (net.Conn, error) {
	o.attempts.record(network, target.String())
	if o.fail {
		return nil, errTestUpstream
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		if target.Port == 53 && network == "tcp" {
			servePolicyDNS(server)
		} else {
			echo(server)
		}
	}()
	return client, nil
}

func (o *memoryOutbound) ListenPacket(ctx context.Context, target M.Socksaddr) (net.PacketConn, error) {
	conn, err := o.DialContext(ctx, "udp", target)
	if err != nil {
		return nil, err
	}
	return bufio.NewUnbindPacketConnWithAddr(conn, target), nil
}

type failSocketNetwork struct {
	adapter.NetworkManager
	attempts *egressAttempts
}

func (n failSocketNetwork) AutoRedirectOutputMarkFunc() control.Func {
	// 在最终地址守卫之后、内核 connect 或 bind 之前返回错误，避免向合成地址发包。
	return func(network, address string, _ syscall.RawConn) error {
		n.attempts.record(network, address)
		return errTestUpstream
	}
}

type failureOutboundRegistry struct {
	adapter.OutboundRegistry
	direct, lan, fallback *egressAttempts
}

func (r failureOutboundRegistry) CreateOutbound(ctx context.Context, router adapter.Router, logger log.ContextLogger, tag, kind string, options any) (adapter.Outbound, error) {
	switch tag {
	case hostDirect, hostLAN:
		ctx = service.ExtendContext(ctx)
		ctx = service.ContextWith[adapter.NetworkManager](ctx, failSocketNetwork{
			NetworkManager: service.FromContext[adapter.NetworkManager](ctx), attempts: r.direct,
		})
	case "office", "ordinary":
		attempts := r.fallback
		if tag == "office" {
			attempts = r.lan
		}
		return &memoryOutbound{
			Adapter:  outbound.NewAdapter(kind, tag, []string{"tcp", "udp"}, nil),
			attempts: attempts, fail: tag == "office",
		}, nil
	}
	return r.OutboundRegistry.CreateOutbound(ctx, router, logger, tag, kind, options)
}

func startFailurePolicy(t *testing.T, document string) (*SingExit, failureOutboundRegistry) {
	t.Helper()
	cfg, err := ParseConfig([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	ctx := gatewayBoxContext(context.Background())
	registry := failureOutboundRegistry{
		OutboundRegistry: service.FromContext[adapter.OutboundRegistry](ctx),
		direct:           newEgressAttempts(), lan: newEgressAttempts(), fallback: newEgressAttempts(),
	}
	ctx = service.ContextWith[adapter.OutboundRegistry](ctx, registry)
	ctx = service.ContextWith[option.OutboundOptionsRegistry](ctx, registry)
	exit, err := StartExit(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	return exit, registry
}

const ordinaryTestOutbound = `{"type":"socks","tag":"ordinary","server":"127.0.0.1","server_port":1}`

func TestBothIngressesKeepDirectDNSOnItsRuleAfterFailure(t *testing.T) {
	const hostDNSAddress = "192.0.2.53"
	exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
		"avm_allow_host_direct":true,"avm_lan_route":"host",
		"outbounds":[%s,{"type":"direct","tag":"avm-host-direct"}],
		"dns":{"servers":[
			{"type":"tcp","tag":"direct-dns","server":%q,"detour":"avm-host-direct"},
			{"type":"tcp","tag":"default-dns","server":%q,"detour":"ordinary"}],
			"rules":[{"domain_suffix":"direct.example","server":"direct-dns"}],"final":"default-dns"}
	}`, ordinaryTestOutbound, hostDNSAddress, hostDNSAddress))
	_, clients := policyClients(t, exit)
	for _, tc := range []struct {
		name, domain, socket string
	}{
		{"guest", "guest.direct.example.", "tcp4 " + hostDNSAddress + ":53"},
		{"tailnet", "tailnet.direct.example.", "tcp4 " + hostDNSAddress + ":53"},
		{"guest", "guest.ts.net.", "udp4 100.100.100.100:53"},
		{"tailnet", "tailnet.ts.net.", ""},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			if reply, err := dnsExchange(t, clients[tc.name], "tcp", tc.domain, dns.TypeA, patience); err == nil {
				t.Errorf("failed DNS query returned %v", reply)
			}
			calls := attempts.direct.take()
			if tc.socket == "" && len(calls) != 0 || tc.socket != "" && (len(calls) != 1 || calls[0] != tc.socket) {
				t.Errorf("direct DNS attempts = %v, want %q", calls, tc.socket)
			}
			if calls := attempts.fallback.take(); len(calls) != 0 {
				t.Errorf("default DNS received %v", calls)
			}
		})
	}
	for name, dial := range clients {
		reply, err := dnsExchange(t, dial, "tcp", name+".ordinary.example.", dns.TypeA, patience)
		if err != nil || len(reply.Answer) != 1 {
			t.Fatalf("%s default DNS: %v, %v", name, reply, err)
		}
	}
	if calls := attempts.fallback.take(); len(calls) != len(clients) {
		t.Fatalf("default DNS control queries = %v", calls)
	}
}

func TestHostTailscaleDNSIsInstalledOnlyForHostLAN(t *testing.T) {
	for _, route := range []string{"", "ordinary", "host"} {
		t.Run("lan="+route, func(t *testing.T) {
			exit, _ := startFailurePolicy(t, fmt.Sprintf(`{"avm_lan_route":%q,"outbounds":[%s]}`, route, ordinaryTestOutbound))
			manager := service.FromContext[adapter.DNSTransportManager](exit.ctx)
			transport, found := manager.Transport(lanDNS)
			if found != (route == "host") {
				t.Fatalf("LAN route %q installed Tailscale DNS = %v", route, found)
			}
			if found {
				guard, ok := transport.(*guardedDNS)
				if !ok || guard.server != netip.MustParseAddr("100.100.100.100") {
					t.Fatalf("Tailscale DNS transport = %#v", transport)
				}
			}
		})
	}
}

func TestMagicDNSPTRUsesOnlyHostLAN(t *testing.T) {
	for _, route := range []string{"", "ordinary", "host"} {
		t.Run("lan="+route, func(t *testing.T) {
			exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
				"avm_lan_route":%q,"outbounds":[%s],"route":{"final":"ordinary"}
			}`, route, ordinaryTestOutbound))
			if got := discoverMagicDNSSuffix(t.Context(), magicDNSHostAddresses, exit.lanDNS); got != "" {
				t.Errorf("failed upstream returned suffix %q", got)
			}
			var want []string
			if route == "host" {
				want = []string{"udp4 100.100.100.100:53"}
			}
			if calls := attempts.direct.take(); !slices.Equal(calls, want) {
				t.Errorf("host DNS attempts = %v, want %v", calls, want)
			}
			if calls := attempts.fallback.take(); len(calls) != 0 {
				t.Errorf("ordinary upstream received %v", calls)
			}
		})
	}
}

// 不经过虚拟网卡也验证局域网出口失败时不会落到普通线路。
func TestLANRouteFailureDoesNotFallBack(t *testing.T) {
	for _, route := range []string{"office", "host"} {
		t.Run(route, func(t *testing.T) {
			exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
				"avm_lan_route":%q,"outbounds":[%s,{"type":"socks","tag":"office","server":"127.0.0.1","server_port":2}],
				"route":{"rules":[{"ip_cidr":"192.168.50.7/32","outbound":"ordinary"}],"final":"ordinary"}
			}`, route, ordinaryTestOutbound))
			selected := attempts.lan
			want := "tcp 192.168.50.7:12345"
			if route == "host" {
				selected = attempts.direct
				want = "tcp4 192.168.50.7:12345"
			}
			client, server := net.Pipe()
			defer client.Close()
			go exit.route(context.Background(), server, M.ParseSocksaddr("10.77.0.2:1234"), M.ParseSocksaddr("192.168.50.7:12345"))
			_ = client.SetReadDeadline(time.Now().Add(patience))
			if _, err := client.Read(make([]byte, 1)); err == nil {
				t.Error("失败的局域网线路返回了数据")
			} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Fatalf("局域网连接没有关闭：%v", err)
			}
			if got := selected.take(); !slices.Equal(got, []string{want}) {
				t.Errorf("选中线路请求 = %v，想要 %s", got, want)
			}
			if got := attempts.fallback.take(); len(got) != 0 {
				t.Errorf("普通线路收到请求：%v", got)
			}
		})
	}
}

func TestBothIngressesKeepLANOnItsRuleAfterFailure(t *testing.T) {
	for _, route := range []string{"office", "host"} {
		t.Run(route, func(t *testing.T) {
			exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
				"avm_lan_route":%q,"outbounds":[%s,{"type":"socks","tag":"office","server":"127.0.0.1","server_port":2}],
				"route":{"rules":[{"ip_cidr":"192.168.50.7/32","outbound":"ordinary"}],"final":"ordinary"}
			}`, route, ordinaryTestOutbound))
			selected := attempts.lan
			if route == "host" {
				selected = attempts.direct
			}
			checkDataEgressFailure(t, exit, netip.MustParseAddr("192.168.50.7"), selected, attempts.fallback, route == "host")
		})
	}
}

func TestBothIngressesKeepHostDirectOnItsRuleAfterFailure(t *testing.T) {
	exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
		"avm_allow_host_direct":true,
		"outbounds":[%s,{"type":"direct","tag":"avm-host-direct"}],
		"route":{"rules":[{"port":12345,"outbound":"avm-host-direct"}],"final":"ordinary"}
	}`, ordinaryTestOutbound))
	checkDataEgressFailure(t, exit, policyTarget, attempts.direct, attempts.fallback, true)
}

func TestHostDirectFailureDoesNotFallBack(t *testing.T) {
	exit, attempts := startFailurePolicy(t, fmt.Sprintf(`{
		"avm_allow_host_direct":true,
		"outbounds":[%s,{"type":"direct","tag":"avm-host-direct"}],
		"route":{"rules":[{"port":12345,"outbound":"avm-host-direct"}],"final":"ordinary"}
	}`, ordinaryTestOutbound))
	client, server := net.Pipe()
	defer client.Close()
	go exit.route(context.Background(), server, M.ParseSocksaddr("10.77.0.2:1234"), M.ParseSocksaddr("203.0.113.9:12345"))
	_ = client.SetReadDeadline(time.Now().Add(patience))
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Error("失败的直连线路返回了数据")
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatalf("直连线路没有关闭：%v", err)
	}
	if got := attempts.direct.take(); !slices.Equal(got, []string{"tcp4 203.0.113.9:12345"}) {
		t.Errorf("直连线路请求 = %v", got)
	}
	if got := attempts.fallback.take(); len(got) != 0 {
		t.Errorf("普通线路收到请求：%v", got)
	}
}

func checkDataEgressFailure(t *testing.T, exit *SingExit, target netip.Addr, selected, fallback *egressAttempts, direct bool) {
	t.Helper()
	_, clients := policyClientsFor(t, exit, target)
	_, controls := policyClients(t, exit)
	const port = 12345
	for _, name := range []string{"guest", "tailnet"} {
		dial := clients[name]
		t.Run(name+"/tcp", func(t *testing.T) {
			conn, err := dial(t, "tcp", port)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(patience))
			if _, err := conn.Read(make([]byte, 1)); err == nil {
				t.Error("failed TCP route returned data")
			} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Errorf("TCP connection remained open: %v", err)
			}
			want := "tcp " + netip.AddrPortFrom(target, port).String()
			if direct {
				want = "tcp4 " + netip.AddrPortFrom(target, port).String()
			}
			if calls := selected.take(); len(calls) != 1 || calls[0] != want {
				t.Errorf("selected TCP attempts = %v, want %s", calls, want)
			}
			if calls := fallback.take(); len(calls) != 0 {
				t.Errorf("alternate route received %v", calls)
			}
		})
	}
	t.Run("guest/udp", func(t *testing.T) {
		conn, err := clients["guest"](t, "udp", port)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetWriteDeadline(time.Now().Add(patience))
		if _, err := conn.Write([]byte("UDP test")); err != nil {
			t.Fatal(err)
		}
		wait := time.NewTimer(patience)
		defer wait.Stop()
		select {
		case <-selected.notify:
		case <-wait.C:
			t.Error("selected UDP outbound was never attempted")
		}
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if n, err := conn.Read(make([]byte, 64)); err == nil {
			t.Errorf("failed UDP route returned %d bytes", n)
		}
		want := "udp " + netip.AddrPortFrom(target, port).String()
		if direct {
			// UDP 先打开未连接的套接字，再写入已校验的目的地址。
			want = "udp4 :0"
		}
		if calls := selected.take(); len(calls) != 1 || calls[0] != want {
			t.Errorf("selected UDP attempts = %v, want %s", calls, want)
		}
		if calls := fallback.take(); len(calls) != 0 {
			t.Errorf("alternate route received %v", calls)
		}
	})
	for name, dial := range controls {
		if err := tcpExchange(t, dial, port+1, [][]byte{[]byte("default control")}, 0); err != nil {
			t.Fatalf("%s default route: %v", name, err)
		}
	}
	if calls := fallback.take(); len(calls) != len(controls) {
		t.Fatalf("default route control attempts = %v", calls)
	}
}
