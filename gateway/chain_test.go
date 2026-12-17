package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func listenTestLoopback(t *testing.T, network, address string) net.Listener {
	t.Helper()
	l, err := net.Listen(network, address)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("loopback bind unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// socksServer is a minimal no-auth SOCKS5 test server. It records what each
// client asked for, so a test can see that hop N really went through hop N-1.
type socksServer struct {
	addr     string
	mu       sync.Mutex
	requests []string
	listener net.Listener
	// remap, when set, replaces every requested target. It lets a test run
	// real traffic through the chain without any real destination.
	remap string
	// keep is the one target that is never remapped (the DNS probe).
	keep        string
	serveTarget func(string, net.Conn)
}

func startSocks(t *testing.T) *socksServer {
	t.Helper()
	return startSocksWithTarget(t, nil)
}

func startSocksWithTarget(t *testing.T, serveTarget func(string, net.Conn)) *socksServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &socksServer{addr: l.Addr().String(), listener: l, serveTarget: serveTarget}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *socksServer) serve(c net.Conn) {
	defer c.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(c, head); err != nil || head[0] != 5 {
		return
	}
	if _, err := io.CopyN(io.Discard, c, int64(head[1])); err != nil {
		return
	}
	_, _ = c.Write([]byte{5, 0})
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil {
		return
	}
	var host string
	switch req[3] {
	case 1:
		ip := make([]byte, 4)
		_, _ = io.ReadFull(c, ip)
		host = net.IP(ip).String()
	case 4:
		ip := make([]byte, 16)
		_, _ = io.ReadFull(c, ip)
		host = net.IP(ip).String()
	case 3:
		n := make([]byte, 1)
		_, _ = io.ReadFull(c, n)
		name := make([]byte, n[0])
		_, _ = io.ReadFull(c, name)
		host = string(name)
	default:
		return
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(c, port); err != nil {
		return
	}
	switch req[1] {
	case 3:
		s.serveUDP(c)
		return
	case 1:
	default:
		return
	}
	target := net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port)))
	s.mu.Lock()
	s.requests = append(s.requests, target)
	s.mu.Unlock()
	success := []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	if s.serveTarget != nil {
		_, _ = c.Write(success)
		s.serveTarget(target, c)
		return
	}
	dial := target
	if s.remap != "" && target != s.keep {
		dial = s.remap
	}
	up, err := net.DialTimeout("tcp", dial, 3*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_, _ = c.Write(success)
	go func() {
		_, _ = io.Copy(up, c)
		if tc, ok := up.(*net.TCPConn); ok {
			_ = tc.CloseWrite() // pass the half-close on, like a real proxy
		}
	}()
	_, _ = io.Copy(c, up)
}

// The fake relay echoes a UDP datagram with its original SOCKS address.
func (s *socksServer) serveUDP(control net.Conn) {
	relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer relay.Close()
	port := relay.LocalAddr().(*net.UDPAddr).Port
	if _, err := control.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)}); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(io.Discard, control)
		_ = relay.Close()
	}()
	buf := make([]byte, 65535)
	for {
		n, addr, err := relay.ReadFromUDP(buf)
		if err != nil {
			return
		}
		switch {
		case n >= 10 && buf[3] == 1:
			ip, port := net.IP(buf[4:8]), binary.BigEndian.Uint16(buf[8:10])
			s.mu.Lock()
			s.requests = append(s.requests, net.JoinHostPort(ip.String(), fmt.Sprint(port)))
			s.mu.Unlock()
		case n >= 22 && buf[3] == 4:
			ip, port := net.IP(buf[4:20]), binary.BigEndian.Uint16(buf[20:22])
			s.mu.Lock()
			s.requests = append(s.requests, net.JoinHostPort(ip.String(), fmt.Sprint(port)))
			s.mu.Unlock()
		default:
			continue
		}
		_, _ = relay.WriteToUDP(buf[:n], addr)
	}
}

func (s *socksServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func hop(addr string) json.RawMessage {
	host, port, _ := net.SplitHostPort(addr)
	var p int
	fmt.Sscan(port, &p)
	b, _ := json.Marshal(map[string]any{"type": "socks", "server": host, "server_port": p})
	return b
}

func twoHopConfig(a, b *socksServer, dns string) *Config {
	return &Config{DNS: dns, Active: "main", Chains: map[string][]json.RawMessage{
		"main": {hop(a.addr), hop(b.addr)},
	}}
}

func TestChainGoesThroughEveryHop(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	a, b := startSocks(t), startSocks(t)
	cfg := twoHopConfig(a, b, dns)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	if err := exit.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Hop one is asked for hop two, and hop two is asked for the destination.
	if got := a.seen(); len(got) == 0 || got[0] != b.addr {
		t.Fatalf("first hop was asked for %v, want the second hop %s", got, b.addr)
	}
	if got := b.seen(); len(got) == 0 || got[0] != dns {
		t.Fatalf("second hop was asked for %v, want %s", got, dns)
	}
}

func TestDeadFirstHopFailsClosed(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	a, b := startSocks(t), startSocks(t)
	a.listener.Close()
	exit, err := StartExit(context.Background(), twoHopConfig(a, b, dns))
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	if err := exit.Probe(context.Background()); err == nil {
		t.Fatal("probe succeeded with the first hop down")
	}
	// The destination is reachable directly on loopback; it must not be used.
	if got := b.seen(); len(got) != 0 {
		t.Fatalf("second hop was reached around the first: %v", got)
	}
}

func TestDeadSecondHopFailsClosed(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	a, b := startSocks(t), startSocks(t)
	b.listener.Close()
	exit, err := StartExit(context.Background(), twoHopConfig(a, b, dns))
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	if err := exit.Probe(context.Background()); err == nil {
		t.Fatal("probe succeeded with the second hop down")
	}
}

func TestBoxHasNoDirectOrListeners(t *testing.T) {
	a := startSocks(t)
	cfg := &Config{DNS: "127.0.0.1:53", Active: "one", Chains: map[string][]json.RawMessage{"one": {hop(a.addr)}}}
	exit, err := StartExit(context.Background(), cfg) // audit runs inside
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
}

func TestConfigRejectsEscapes(t *testing.T) {
	base := func(hopJSON string) string {
		return `{"dns":"1.1.1.1:53","active":"a","chains":{"a":[` + hopJSON + `]}}`
	}
	ok := `{"type":"socks","server":"192.0.2.1","server_port":1080}`
	if _, err := ParseConfig([]byte(base(ok))); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := map[string]string{
		"direct outbound": base(`{"type":"direct"}`),
		"selector":        base(`{"type":"selector","outbounds":["a"]}`),
		"block":           base(`{"type":"block"}`),
		"hostname server": base(`{"type":"socks","server":"proxy.example.com","server_port":1080}`),
		"detour":          base(`{"type":"socks","server":"192.0.2.1","server_port":1080,"detour":"direct"}`),
		"bind interface":  base(`{"type":"socks","server":"192.0.2.1","server_port":1080,"bind_interface":"en0"}`),
		"domain resolver": base(`{"type":"socks","server":"192.0.2.1","server_port":1080,"domain_resolver":"local"}`),
		"uppercase field": base(`{"type":"socks","server":"192.0.2.1","server_port":1080,"BIND_INTERFACE":"en0"}`),
		"TLS ECH lookup":  base(`{"type":"trojan","server":"192.0.2.1","server_port":443,"tls":{"enabled":true,"ech":{"enabled":true}}}`),
		"tag":             base(`{"type":"socks","server":"192.0.2.1","server_port":1080,"tag":"exit"}`),
		"dns by name":     `{"dns":"dns.example:53","active":"a","chains":{"a":[` + ok + `]}}`,
		"unknown active":  `{"dns":"1.1.1.1:53","active":"x","chains":{"a":[` + ok + `]}}`,
		"empty chain":     base(``),
		"too many hops":   base(strings.TrimSuffix(strings.Repeat(ok+",", 5), ",")),
		"route section":   `{"dns":"1.1.1.1:53","active":"a","route":{"final":"direct"},"chains":{"a":[` + ok + `]}}`,
		"missing server":  base(`{"type":"socks"}`),
		"bad chain name":  `{"dns":"1.1.1.1:53","active":"A B","chains":{"A B":[` + ok + `]}}`,
	}
	for name, doc := range cases {
		if _, err := ParseConfig([]byte(doc)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestGuestBytesThroughRealChain(t *testing.T) {
	dns := startBackend(t, dnsBackend)
	a, b := startSocks(t), startSocks(t)
	b.remap, b.keep = startBackend(t, echo), dns
	exit, err := StartExit(context.Background(), twoHopConfig(a, b, dns))
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	_, guest := newRig(t, exit)
	c, err := guest.dialTCP(within(t, 5*time.Second), "203.0.113.9:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	payload := strings.Repeat("0123456789", 20000) // 200 kB, larger than any buffer
	go func() {
		_, _ = io.WriteString(c, payload)
		_ = c.(interface{ CloseWrite() error }).CloseWrite()
	}()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	got, err := io.ReadAll(c)
	if err != nil || string(got) != payload {
		t.Fatalf("echo through the chain: %d of %d bytes, err %v", len(got), len(payload), err)
	}
	if got := a.seen(); len(got) == 0 || got[0] != b.addr {
		t.Fatalf("first hop saw %v", got)
	}
	if got := b.seen(); len(got) == 0 || got[len(got)-1] != "203.0.113.9:80" {
		t.Fatalf("second hop saw %v", got)
	}
}

func TestStartupSupportsEveryAllowedType(t *testing.T) {
	hops := map[string]string{
		"hysteria2":   `{"type":"hysteria2","server":"192.0.2.1","server_port":443,"password":"x","tls":{"enabled":true,"server_name":"example.com"}}`,
		"tuic":        `{"type":"tuic","server":"192.0.2.1","server_port":443,"uuid":"b3f3b7a2-0000-4000-8000-000000000000","password":"x","tls":{"enabled":true,"server_name":"example.com"}}`,
		"vless":       `{"type":"vless","server":"192.0.2.1","server_port":443,"uuid":"b3f3b7a2-0000-4000-8000-000000000000","tls":{"enabled":true,"server_name":"example.com"}}`,
		"trojan":      `{"type":"trojan","server":"192.0.2.1","server_port":443,"password":"x","tls":{"enabled":true,"server_name":"example.com"}}`,
		"vmess":       `{"type":"vmess","server":"192.0.2.1","server_port":443,"uuid":"b3f3b7a2-0000-4000-8000-000000000000"}`,
		"shadowsocks": `{"type":"shadowsocks","server":"192.0.2.1","server_port":443,"method":"aes-128-gcm","password":"x"}`,
		"http":        `{"type":"http","server":"192.0.2.1","server_port":8080}`,
		"socks":       `{"type":"socks","server":"192.0.2.1","server_port":1080}`,
	}
	for name, doc := range hops {
		cfg, err := ParseConfig([]byte(`{"dns":"1.1.1.1:53","active":"a","chains":{"a":[` + doc + `]}}`))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		exit, err := StartExit(context.Background(), cfg)
		if err != nil && strings.Contains(err.Error(), "-tags") {
			t.Logf("%s needs a build tag: %v", name, err)
			continue
		}
		if err != nil {
			t.Errorf("%s does not start: %v", name, err)
			continue
		}
		exit.Close()
	}
}
