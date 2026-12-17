//go:build with_tailscale

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStandardFileReloadSwitchesDataPlaneOnBothIngresses(t *testing.T) {
	_ = listenTestLoopback(t, "tcp4", "127.0.0.1:0")
	first := startSocksWithTarget(t, func(_ string, conn net.Conn) { echo(conn) })
	second := startSocksWithTarget(t, func(_ string, conn net.Conn) { echo(conn) })
	dir := t.TempDir()
	path := filepath.Join(dir, "singbox.json")
	write := func(document string) string {
		t.Helper()
		pending := path + ".tmp"
		if err := os.WriteFile(pending, []byte(document), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(pending, path); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(document)))
	}
	document := func(node *socksServer) string {
		return fmt.Sprintf(`{"outbounds":[%s],"route":{"final":"ordinary"}}`, planTestSOCKS(t, node.addr, "ordinary"))
	}
	initialHash := write(document(first))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &reloader{path: path, ctx: ctx}
	exit, _ := r.initial()
	g, clients := policyClients(t, exit)
	r.gateway = g
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.watch()
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		if r.current != nil {
			r.current.Close()
		}
	})

	var lastRevision uint64
	observe := func(state, reason, hash string) {
		t.Helper()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		timeout := time.NewTimer(patience)
		defer timeout.Stop()
		for {
			var got gatewayStatus
			data, err := os.ReadFile(filepath.Join(dir, "gateway-status.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.Revision > lastRevision {
				if got.State != state || got.Reason != reason || got.AppliedHash != hash {
					t.Fatalf("status = %+v, want state=%s reason=%q hash=%q", got, state, reason, hash)
				}
				lastRevision = got.Revision
				return
			}
			select {
			case <-tick.C:
			case <-timeout.C:
				t.Fatalf("waiting for %s %q %q after revision %d, last status %+v", state, reason, hash, lastRevision, got)
			}
		}
	}

	exchange := func(name string, conn net.Conn) {
		t.Helper()
		_ = conn.SetDeadline(time.Now().Add(patience))
		if _, err := conn.Write([]byte("ping")); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		reply := make([]byte, 4)
		if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != "ping" {
			t.Fatalf("%s: reply = %q, %v", name, reply, err)
		}
	}
	open := func(port uint16) map[string]net.Conn {
		t.Helper()
		conns := make(map[string]net.Conn)
		for name, dial := range clients {
			conn, err := dial(t, "tcp", port)
			if err != nil {
				t.Fatalf("%s open port %d: %v", name, port, err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			exchange(name, conn)
			conns[name] = conn
		}
		return conns
	}
	assertEnded := func(conns map[string]net.Conn) {
		t.Helper()
		for name, conn := range conns {
			_ = conn.SetReadDeadline(time.Now().Add(patience))
			if _, err := conn.Read(make([]byte, 1)); err == nil {
				t.Errorf("%s old flow returned data", name)
			} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				t.Errorf("%s old flow remained open: %v", name, err)
			}
			_ = conn.Close()
		}
	}

	observe("loaded", "", initialHash)
	old := open(12345)
	write(`{"outbounds":`)
	observe("loaded", "configuration_invalid", initialHash)
	if g.currentExit() != exit {
		t.Fatal("invalid candidate replaced the active policy")
	}
	for name, conn := range old {
		exchange(name, conn)
	}
	_ = open(12346)
	equivalentHash := write(document(first) + "\n")
	observe("loaded", "", equivalentHash)
	if g.currentExit() != exit {
		t.Fatal("equivalent configuration replaced the active policy")
	}
	for name, conn := range old {
		exchange(name, conn)
	}
	if a, b := first.seen(), second.seen(); len(a) != 2*len(clients) || len(b) != 0 {
		t.Fatalf("after invalid and equivalent saves: first = %v, second = %v", a, b)
	}
	nextHash := write(document(second))
	observe("loaded", "", nextHash)
	if g.currentExit() == exit {
		t.Fatal("published the candidate without switching the active policy")
	}
	assertEnded(old)
	current := open(12347)
	if a, b := first.seen(), second.seen(); len(a) != 2*len(clients) || len(b) != len(clients) {
		t.Fatalf("after replacement: first = %v, second = %v", a, b)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	observe("blocked", "configuration_removed", "")
	assertEnded(current)
	for name, dial := range clients {
		if err := tcpExchange(t, dial, 12348, [][]byte{[]byte("blocked")}, 0); err == nil {
			t.Errorf("%s escaped after configuration removal", name)
		}
	}
	if a, b := first.seen(), second.seen(); len(a) != 2*len(clients) || len(b) != len(clients) {
		t.Fatalf("after removal: first = %v, second = %v", a, b)
	}
}
