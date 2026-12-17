package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"
)

func magicDNSHostAddresses() ([]net.Addr, error) {
	return []net.Addr{
		&net.IPNet{IP: net.ParseIP("100.63.0.7")},
		&net.IPNet{IP: net.ParseIP("100.64.0.7")},
		&net.IPNet{IP: net.ParseIP("100.128.0.7")},
	}, nil
}

func magicDNSPTRReply(query *dns.Msg, ptr string) *dns.Msg {
	reply := new(dns.Msg).SetReply(query)
	if ptr != "" {
		question := query.Question[0]
		reply.Answer = []dns.RR{&dns.PTR{
			Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypePTR, Class: dns.ClassINET},
			Ptr: ptr,
		}}
	}
	return reply
}

func TestDiscoverMagicDNSSuffix(t *testing.T) {
	long := strings.Repeat(strings.Repeat("a", 63)+".", 4)
	for _, tc := range []struct {
		name, ptr, want string
	}{
		{name: "valid", ptr: "mac.My-Tailnet.TS.Net.", want: "my-tailnet.ts.net"},
		{name: "empty"},
		{name: "wrong suffix", ptr: "mac.example.net."},
		{name: "missing tailnet", ptr: "mac.ts.net."},
		{name: "illegal character", ptr: "mac.bad_name.ts.net."},
		{name: "empty label", ptr: "mac.bad..ts.net."},
		{name: "illegal hyphen", ptr: "mac.-bad.ts.net."},
		{name: "label exceeds 63", ptr: "mac." + strings.Repeat("a", 64) + ".ts.net."},
		{name: "name exceeds 253", ptr: "mac." + long + "ts.net."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := discoverMagicDNSSuffix(t.Context(), magicDNSHostAddresses, func(_ context.Context, query *dns.Msg) (*dns.Msg, error) {
				calls++
				want := dns.Question{Name: "7.0.64.100.in-addr.arpa.", Qtype: dns.TypePTR, Qclass: dns.ClassINET}
				if len(query.Question) != 1 || query.Question[0] != want {
					t.Fatalf("PTR question = %v, want %v", query.Question, want)
				}
				return magicDNSPTRReply(query, tc.ptr), nil
			})
			if calls != 1 || got != tc.want {
				t.Fatalf("suffix = %q, queries = %d, want %q and one query", got, calls, tc.want)
			}
		})
	}
}

func TestMagicDNSDoesNotQueryWithoutTailnetAddress(t *testing.T) {
	list := func() ([]net.Addr, error) {
		addrs, _ := magicDNSHostAddresses()
		return []net.Addr{addrs[0], addrs[2]}, nil
	}
	calls := 0
	got := discoverMagicDNSSuffix(t.Context(), list, func(_ context.Context, query *dns.Msg) (*dns.Msg, error) {
		calls++
		return magicDNSPTRReply(query, "mac.example.ts.net."), nil
	})
	if calls != 0 || got != "" {
		t.Fatalf("suffix = %q, queries = %d", got, calls)
	}
}

func TestMagicDNSDiscoveryTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		got := discoverMagicDNSSuffix(t.Context(), magicDNSHostAddresses, func(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
			<-ctx.Done()
			return magicDNSPTRReply(query, "mac.example.ts.net."), nil
		})
		if elapsed := time.Since(start); elapsed != 2*time.Second || got != "" {
			t.Fatalf("suffix = %q after %v, want empty after 2s", got, elapsed)
		}
	})
}

func TestMagicDNSRefreshSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		exit := &SingExit{ctx: ctx, cancel: cancel, lanDNS: func(_ context.Context, query *dns.Msg) (*dns.Msg, error) {
			switch calls.Add(1) {
			case 2:
				return magicDNSPTRReply(query, "mac.first.ts.net."), nil
			case 3:
				return magicDNSPTRReply(query, "mac.second.ts.net."), nil
			default:
				return magicDNSPTRReply(query, ""), nil
			}
		}}
		g := &Gateway{ctx: ctx, exit: exit, magicDNSChanged: make(chan struct{})}
		go g.watchMagicDNS(magicDNSHostAddresses)
		check := func(wantCalls int32, wantSuffix string) {
			t.Helper()
			synctest.Wait()
			if got, count := g.magicDNSSearchDomain(), calls.Load(); count != wantCalls || got != wantSuffix {
				t.Fatalf("suffix = %q, queries = %d, want %q and %d", got, count, wantSuffix, wantCalls)
			}
		}
		check(1, "")
		time.Sleep(59 * time.Second)
		check(1, "")
		time.Sleep(time.Second)
		check(2, "first.ts.net")
		time.Sleep(9*time.Minute + 59*time.Second)
		check(2, "first.ts.net")
		time.Sleep(time.Second)
		check(3, "second.ts.net")
		time.Sleep(10 * time.Minute)
		check(4, "")
		time.Sleep(time.Minute)
		check(5, "")
	})
}

func TestMagicDNSReloadClearsDHCPDomain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "singbox.json")
	write := func(document string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(document), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"avm_lan_route":"host"}`)
	r := &reloader{path: path, ctx: t.Context()}
	initial, server := r.initial()
	exit, ok := initial.(*SingExit)
	if !ok {
		t.Fatal("initial policy did not load")
	}
	defer exit.Close()
	if exit.lanDNS == nil {
		t.Fatal("host LAN policy did not install Tailscale DNS")
	}
	started, canceled := make(chan struct{}), make(chan struct{})
	exit.lanDNS = func(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}
	link, client := datagramPair(t)
	g, err := NewGateway(link, testMAC, exit, server)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	r.gateway = g
	g.magicDNSSuffix = "example.ts.net"
	go g.watchMagicDNS(magicDNSHostAddresses)
	select {
	case <-started:
	case <-time.After(patience):
		t.Fatal("no initial PTR query")
	}
	readOffer := func() []byte {
		t.Helper()
		g.ingress(dhcpRequest(1))
		_ = client.SetReadDeadline(time.Now().Add(patience))
		buf := make([]byte, 1500)
		n, err := client.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		return buf[:n]
	}
	if offer := readOffer(); !containsOption(offer[282:], 15, []byte("example.ts.net")) {
		t.Fatal("DHCP did not send the discovered domain")
	}

	write(`{"avm_lan_route":"ordinary","outbounds":[{"type":"socks","tag":"ordinary","server":"127.0.0.1","server_port":1}]}`)
	r.apply()
	if r.current == exit || r.current == nil {
		t.Fatal("replacement policy did not load")
	}
	t.Cleanup(r.current.Close)
	if offer := readOffer(); !bytes.Equal(offer, dhcpReply(dhcpRequest(1), testMAC, "")) {
		t.Fatal("DHCP still sends the search domain after LAN moved to a node")
	}
	select {
	case <-canceled:
	case <-time.After(patience):
		t.Fatal("reload did not cancel the PTR query")
	}
}

func TestMagicDNSDiscardsRetiredPTRReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		exitCtx, retire := context.WithCancel(ctx)
		release := make(chan struct{})
		defer close(release)
		exit := &SingExit{ctx: exitCtx, cancel: retire, lanDNS: func(_ context.Context, query *dns.Msg) (*dns.Msg, error) {
			<-release
			return magicDNSPTRReply(query, "mac.late.ts.net."), nil
		}}
		g := &Gateway{ctx: ctx, exit: exit, magicDNSChanged: make(chan struct{})}
		go g.watchMagicDNS(magicDNSHostAddresses)
		synctest.Wait()
		g.SwitchExit(deadExit{})
		release <- struct{}{}
		synctest.Wait()
		if got := g.magicDNSSearchDomain(); got != "" {
			t.Fatalf("retired DNS returned search domain %q", got)
		}
	})
}

func TestDHCPMagicDNSOptions(t *testing.T) {
	for _, labels := range [][]string{
		{"x", "ts", "net"},
		{"example", "ts", "net"},
		{strings.Repeat("a", 63), strings.Repeat("b", 63), strings.Repeat("c", 63), strings.Repeat("d", 54), "ts", "net"},
	} {
		suffix := strings.Join(labels, ".")
		t.Run(suffix, func(t *testing.T) {
			want := []byte{15, byte(len(suffix))}
			want = append(want, suffix...)
			want = append(want, 119, byte(len(suffix)+2))
			for _, label := range labels {
				want = append(want, byte(len(label)))
				want = append(want, label...)
			}
			want = append(want, 0, 255)
			for len(want) < 342-315 {
				want = append(want, 0)
			}
			for _, request := range [][]byte{dhcpRequest(1), dhcpRequest(3, 50, 4, 10, 77, 0, 2)} {
				frame := dhcpReply(request, testMAC, suffix)
				if len(frame) != 315+len(want) {
					t.Fatalf("DHCP frame length = %d, want %d", len(frame), 315+len(want))
				}
				if !bytes.Equal(frame[315:], want) {
					t.Fatalf("DHCP options = %x, want %x", frame[315:], want)
				}
				if int(binary.BigEndian.Uint16(frame[16:18])) != len(frame)-14 ||
					int(binary.BigEndian.Uint16(frame[38:40])) != len(frame)-34 ||
					ipChecksum(frame[14:34]) != 0 {
					t.Fatal("invalid IP or UDP header lengths or checksum")
				}
			}
		})
	}
}
