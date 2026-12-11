package main

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestHostNameIsAnsweredLocally(t *testing.T) {
	ask := func(name string, kind uint16) (*dns.Msg, bool) {
		var q dns.Msg
		q.SetQuestion(name, kind)
		wire, err := q.Pack()
		if err != nil {
			t.Fatal(err)
		}
		reply, ok := answerHost(wire)
		if !ok {
			return nil, false
		}
		var m dns.Msg
		if err := m.Unpack(reply); err != nil {
			t.Fatal(err)
		}
		return &m, true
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
