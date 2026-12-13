package main

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

type testUDPConn struct {
	net.Conn
	remote net.Addr
	writes int
}

func (c *testUDPConn) RemoteAddr() net.Addr        { return c.remote }
func (c *testUDPConn) Write(p []byte) (int, error) { c.writes++; return len(p), nil }

func TestTailnetUDPChecksHostAddressesOnEveryWrite(t *testing.T) {
	server := netip.MustParseAddrPort("192.0.2.53:53")
	raw := &testUDPConn{remote: net.UDPAddrFromAddrPort(server)}
	hostIP := net.ParseIP("192.0.2.1")
	var listErr error
	conn := &guardedUDPConn{Conn: raw, host: func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: hostIP}}, listErr
	}}
	for _, query := range []string{"first", "second"} {
		if _, err := conn.Write([]byte(query)); err != nil {
			t.Fatalf("%s write failed on reused socket: %v", query, err)
		}
	}
	hostIP = server.Addr().AsSlice()
	if _, err := conn.Write([]byte("blocked")); !errors.Is(err, errTailnetHost) {
		t.Fatalf("write to new host address: %v", err)
	}
	listErr = errors.New("unavailable")
	if _, err := conn.Write([]byte("blocked")); !errors.Is(err, listErr) {
		t.Fatalf("write without a host address list: %v", err)
	}
	if raw.writes != 2 {
		t.Fatalf("socket received %d writes, want 2", raw.writes)
	}
}
