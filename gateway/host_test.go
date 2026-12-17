package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestHostNameIsAnsweredLocally(t *testing.T) {
	ask := func(name string, kind uint16) (*dns.Msg, bool) {
		query := new(dns.Msg).SetQuestion(name, kind)
		reply, err := resolveDNS(context.Background(), deadExit{}, "", query)
		return reply, err == nil
	}
	if m, ok := ask("Host.", dns.TypeA); !ok || len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.IP(hostIP[:])) {
		t.Fatalf("A: %v %v", ok, m)
	}
	if m, ok := ask("host.", dns.TypeAAAA); !ok || len(m.Answer) != 0 || m.Rcode != dns.RcodeSuccess {
		t.Fatalf("AAAA: %v %v", ok, m)
	}
	for _, name := range []string{"host.example.", "localhost.", "myhost."} {
		if _, ok := ask(name, dns.TypeA); ok {
			t.Fatalf("answered %s", name)
		}
	}
}

func TestHostRelayStaysOnLoopbackWhenItFails(t *testing.T) {
	v4 := listenTestLoopback(t, "tcp4", "127.0.0.1:0")
	port := strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
	v6 := listenTestLoopback(t, "tcp6", net.JoinHostPort("::1", port))
	udp, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", port))
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("loopback UDP bind unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var ipv4Accepts, ipv6Accepts atomic.Int32
	serve := func(listener net.Listener, marker byte, accepts *atomic.Int32) {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			_ = conn.SetWriteDeadline(time.Now().Add(patience))
			_, _ = conn.Write([]byte{marker})
			_ = conn.Close()
		}
	}
	go serve(v4, '4', &ipv4Accepts)
	go serve(v6, '6', &ipv6Accepts)

	fallback := startSocksWithTarget(t, func(_ string, conn net.Conn) { echo(conn) })
	_, guest := newRig(t, udpPolicy(t, planTestSOCKS(t, fallback.addr, "ordinary"), "", "ordinary"))
	address := net.JoinHostPort(net.IP(hostIP[:]).String(), port)
	checkTCP := func(want byte) {
		t.Helper()
		conn, err := guest.dialTCP(within(t, patience), address)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(patience))
		var marker [1]byte
		if _, err := io.ReadFull(conn, marker[:]); err != nil || marker[0] != want {
			t.Fatalf("host relay reply = %q, %v, want %q", marker[0], err, want)
		}
	}
	checkTCP('4')
	if got := ipv6Accepts.Load(); got != 0 {
		t.Fatalf("IPv6 loopback received %d connections while IPv4 was live", got)
	}
	if err := v4.Close(); err != nil {
		t.Fatal(err)
	}
	checkTCP('6')
	if got := ipv4Accepts.Load(); got != 1 {
		t.Errorf("IPv4 loopback received %d connections", got)
	}
	conn := guestUDP(t, guest, address)
	udpWait := 200 * time.Millisecond
	_ = conn.SetDeadline(time.Now().Add(udpWait))
	if _, err := conn.Write([]byte("host UDP")); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(udpWait))
	if _, _, err := udp.ReadFrom(make([]byte, 64)); err == nil {
		t.Error("non-DNS UDP reached the host loopback")
	} else if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 64)); err == nil {
		t.Error("non-DNS UDP returned data")
	}
	if got := ipv6Accepts.Load(); got != 1 {
		t.Errorf("IPv6 loopback received %d TCP connections", got)
	}
	if err := v6.Close(); err != nil {
		t.Fatal(err)
	}
	if conn, err := guest.dialTCP(within(t, patience), address); err == nil {
		conn.Close()
		t.Error("host connected after both loopback listeners closed")
	} else if !strings.Contains(err.Error(), "refused") {
		t.Errorf("host relay error = %v, want refusal", err)
	}
	if got := fallback.seen(); len(got) != 0 {
		t.Errorf("ordinary route received %v", got)
	}
	dnsConn := &dns.Conn{Conn: guestUDP(t, guest, net.JoinHostPort(net.IP(hostIP[:]).String(), "53"))}
	_ = dnsConn.SetDeadline(time.Now().Add(patience))
	if err := dnsConn.WriteMsg(new(dns.Msg).SetQuestion("host.", dns.TypeA)); err != nil {
		t.Fatal(err)
	}
	reply, err := dnsConn.ReadMsg()
	if err != nil || len(reply.Answer) != 1 {
		t.Fatalf("UDP DNS to host: %v, %v", reply, err)
	}
	if answer, ok := reply.Answer[0].(*dns.A); !ok || !answer.A.Equal(net.IP(hostIP[:])) {
		t.Fatalf("UDP DNS host answer: %v", reply.Answer)
	}
	if got := fallback.seen(); len(got) != 0 {
		t.Errorf("local DNS reached the ordinary route: %v", got)
	}
	control := guestUDP(t, guest, "203.0.113.9:12345")
	if !answered(control, "ordinary UDP", patience) {
		t.Fatal("ordinary route did not answer the control datagram")
	}
	if got := fallback.seen(); len(got) != 1 || got[0] != "203.0.113.9:12345" {
		t.Fatalf("ordinary route targets = %v", got)
	}
}

// The relay reaches the host's loopback and works with the proxy chain down,
// while every other private address stays refused.
func TestHostAddressReachesOnlyLoopback(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_, guest := newRig(t, deadExit{})
	conn, err := guest.dialTCP(within(t, 3*time.Second), net.JoinHostPort(net.IP(hostIP[:]).String(), port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Fatalf("%q %v", got, err)
	}
	for _, other := range []string{"10.77.0.253", "192.168.1.1", "100.100.100.100", "127.0.0.1"} {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		c, err := guest.dialTCP(ctx, net.JoinHostPort(other, port))
		cancel()
		if err == nil {
			c.Close()
			t.Fatalf("guest reached %s", other)
		}
	}
}
