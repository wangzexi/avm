package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/link/ethernet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/arp"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
)

var testMAC = [6]byte{2, 0, 0, 77, 0, 2}

func datagramPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	var conns [2]net.Conn
	for i, fd := range fds {
		// Same buffers as vm-go gives the real NIC socketpair.
		for _, option := range []int{syscall.SO_RCVBUF, syscall.SO_SNDBUF} {
			if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, option, 256*1024); err != nil {
				t.Fatal(err)
			}
		}
		f := os.NewFile(uintptr(fd), "pair")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = c
		t.Cleanup(func() { c.Close() })
	}
	return conns[0], conns[1]
}

// fakeExit stands in for the proxy chain: every dial is recorded and sent to a
// local backend, so tests never touch a real network.
type fakeExit struct {
	mu      sync.Mutex
	dialed  []string
	backend string
	fail    bool
}

func (e *fakeExit) DialContext(ctx context.Context, address string) (net.Conn, error) {
	e.mu.Lock()
	e.dialed = append(e.dialed, address)
	fail, backend := e.fail, e.backend
	e.mu.Unlock()
	if fail {
		return nil, errors.New("chain down")
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", backend)
}

func (e *fakeExit) dials() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.dialed...)
}

func startBackend(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); handle(c) }()
		}
	}()
	return l.Addr().String()
}

func echo(c net.Conn) { _, _ = io.Copy(c, c) }

func dnsBackend(c net.Conn) {
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return
	}
	query := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, query); err != nil {
		return
	}
	query[2] |= 0x80
	_, _ = c.Write(append(size[:], query...))
}

type guest struct {
	stack *stack.Stack
}

func newGuest(t *testing.T, conn net.Conn) *guest {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ch := channel.New(256, 1500, tcpip.LinkAddress(testMAC[:]))
	if err := s.CreateNIC(1, ethernet.New(ch)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4(guestIP), PrefixLen: 24},
	}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, Gateway: tcpip.AddrFrom4(gatewayIP), NIC: 1}})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); s.Close() })
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), buf[:n]...))})
			ch.InjectInbound(0, pkt)
			pkt.DecRef()
		}
	}()
	go func() {
		for {
			pkt := ch.ReadContext(ctx)
			if pkt == nil {
				return
			}
			view := pkt.ToView()
			_, _ = conn.Write(view.AsSlice())
			view.Release()
			pkt.DecRef()
		}
	}()
	return &guest{stack: s}
}

func (g *guest) dialTCP(ctx context.Context, address string) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(address)
	ip := net.ParseIP(host).To4()
	var p uint16
	for _, c := range port {
		p = p*10 + uint16(c-'0')
	}
	return gonet.DialContextTCP(ctx, g.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(ip), Port: p}, ipv4.ProtocolNumber)
}

func newRig(t *testing.T, exit Exit) (*Gateway, *guest) {
	t.Helper()
	a, b := datagramPair(t)
	g, err := NewGateway(a, testMAC, exit, "9.9.9.9:53")
	if err != nil {
		t.Fatal(err)
	}
	go g.Run()
	t.Cleanup(g.Close)
	return g, newGuest(t, b)
}

func within(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestTCPThroughExit(t *testing.T) {
	exit := &fakeExit{backend: startBackend(t, echo)}
	_, guest := newRig(t, exit)
	c, err := guest.dialTCP(within(t, 5*time.Second), "93.184.216.34:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "hello" {
		t.Fatalf("echo = %q, %v", got, err)
	}
	if d := exit.dials(); len(d) != 1 || d[0] != "93.184.216.34:80" {
		t.Fatalf("exit dialed %v", d)
	}
}

func TestChainDownIsSilent(t *testing.T) {
	exit := &fakeExit{backend: "127.0.0.1:1", fail: true}
	_, guest := newRig(t, exit)
	_, err := guest.dialTCP(within(t, 3*time.Second), "93.184.216.34:80")
	if err == nil {
		t.Fatal("connected with the chain down")
	}
	// A refusal would mean the gateway sent a RST; silence ends in a timeout.
	if strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "reset") {
		t.Fatalf("guest saw %v, want silence", err)
	}
}

func TestSwitchResetsAndUsesNewExit(t *testing.T) {
	oldExit := &fakeExit{backend: startBackend(t, echo)}
	newExit := &fakeExit{backend: startBackend(t, echo)}
	g, guest := newRig(t, oldExit)
	c, err := guest.dialTCP(within(t, 5*time.Second), "93.184.216.34:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	g.SwitchExit(newExit)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err = c.Read(make([]byte, 1))
	if err == nil || !strings.Contains(err.Error(), "reset") {
		t.Fatalf("old connection ended with %v, want a reset", err)
	}
	c2, err := guest.dialTCP(within(t, 5*time.Second), "93.184.216.34:443")
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	if d := newExit.dials(); len(d) != 1 || d[0] != "93.184.216.34:443" {
		t.Fatalf("new exit dialed %v", d)
	}
	if d := oldExit.dials(); len(d) != 1 {
		t.Fatalf("old exit dialed again: %v", d)
	}
}

func TestDNSUsesConfiguredResolver(t *testing.T) {
	exit := &fakeExit{backend: startBackend(t, dnsBackend)}
	_, guest := newRig(t, exit)
	conn, err := gonet.DialUDP(guest.stack, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(gatewayIP), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	query := append([]byte{0x12, 0x34, 0x01, 0, 0, 1, 0, 0, 0, 0, 0, 0}, 3, 'f', 'o', 'o', 0, 0, 1, 0, 1)
	if _, err := conn.Write(query); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, 512)
	n, err := conn.Read(reply)
	if err != nil {
		t.Fatal(err)
	}
	if reply[0] != 0x12 || reply[1] != 0x34 || reply[2]&0x80 == 0 || n != len(query) {
		t.Fatalf("reply = % x", reply[:n])
	}
	if d := exit.dials(); len(d) != 1 || d[0] != "9.9.9.9:53" {
		t.Fatalf("resolver dials = %v", d)
	}
}

func TestGatewayAddressAndLoopbackAreNotDialed(t *testing.T) {
	exit := &fakeExit{backend: startBackend(t, echo)}
	_, guest := newRig(t, exit)
	for _, target := range []string{"10.77.0.1:80", "127.0.0.1:22", "224.0.0.1:80"} {
		if c, err := guest.dialTCP(within(t, time.Second), target); err == nil {
			c.Close()
			t.Fatalf("connected to %s", target)
		}
	}
	if d := exit.dials(); len(d) != 0 {
		t.Fatalf("exit dialed %v", d)
	}
}

func TestNonDNSUDPIsDropped(t *testing.T) {
	exit := &fakeExit{backend: startBackend(t, echo)}
	_, guest := newRig(t, exit)
	conn, err := gonet.DialUDP(guest.stack, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{8, 8, 8, 8}), Port: 123}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("ntp"))
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 16)); err == nil {
		t.Fatal("got a reply to non-DNS UDP")
	}
	if d := exit.dials(); len(d) != 0 {
		t.Fatalf("exit dialed %v", d)
	}
}

func dhcpRequest(kind byte, extra ...byte) []byte {
	frame := make([]byte, 282)
	copy(frame[6:12], testMAC[:])
	copy(frame[12:15], []byte{8, 0, 0x45})
	frame[23] = 17
	copy(frame[34:38], []byte{0, 68, 0, 67})
	copy(frame[42:45], []byte{1, 1, 6})
	copy(frame[46:50], []byte{0x10, 0x20, 0x30, 0x40})
	copy(frame[70:76], testMAC[:])
	copy(frame[278:282], []byte{99, 130, 83, 99})
	frame = append(frame, 53, 1, kind)
	frame = append(frame, extra...)
	frame = append(frame, 255)
	n := uint16(len(frame) - 34)
	binary.BigEndian.PutUint16(frame[38:], n)
	binary.BigEndian.PutUint16(frame[16:], n+20)
	return frame
}

func TestDHCPOfferAndAck(t *testing.T) {
	offer := dhcpReply(dhcpRequest(1), testMAC, "")
	if offer == nil {
		t.Fatal("no offer")
	}
	if got := [4]byte(offer[58:62]); got != guestIP {
		t.Fatalf("offered %v", got)
	}
	if ipChecksum(offer[14:34]) != 0 {
		t.Fatal("bad IP checksum")
	}
	ack := dhcpReply(dhcpRequest(3, 50, 4, 10, 77, 0, 2, 54, 4, 10, 77, 0, 1), testMAC, "")
	if ack == nil || ack[282] != 53 || ack[284] != 5 {
		t.Fatalf("ack = %v", ack)
	}
	// Gateway and DNS must both be the gateway, so nothing leaves around it.
	body := ack[282:]
	if !containsOption(body, 3, gatewayIP[:]) || !containsOption(body, 6, gatewayIP[:]) {
		t.Fatal("router or DNS option is not the gateway")
	}
	for _, reply := range []struct {
		frame []byte
		kind  byte
	}{{offer, 2}, {ack, 5}} {
		want := make([]byte, 342)
		copy(want, []byte{
			255, 255, 255, 255, 255, 255, 2, 0, 0, 77, 0, 1, 8, 0,
			0x45, 0, 1, 72, 0, 0, 0, 0, 64, 17, 0x6f, 0x58, 10, 77, 0, 1, 255, 255, 255, 255,
			0, 67, 0, 68, 1, 52, 0, 0,
			2, 1, 6, 0, 0x10, 0x20, 0x30, 0x40,
		})
		copy(want[58:], []byte{10, 77, 0, 2})
		copy(want[70:], testMAC[:])
		copy(want[278:], []byte{
			99, 130, 83, 99, 53, 1, reply.kind, 54, 4, 10, 77, 0, 1,
			51, 4, 0, 0, 14, 16, 1, 4, 255, 255, 255, 0, 3, 4, 10, 77, 0, 1,
			6, 4, 10, 77, 0, 1, 255,
		})
		if !bytes.Equal(reply.frame, want) {
			t.Errorf("DHCP reply type %d changed:\n got %x\nwant %x", reply.kind, reply.frame, want)
		}
	}
}

func containsOption(opts []byte, code byte, value []byte) bool {
	for len(opts) > 1 && opts[0] != 255 {
		if opts[0] == 0 {
			opts = opts[1:]
			continue
		}
		n := int(opts[1])
		if opts[0] == code && string(opts[2:2+n]) == string(value) {
			return true
		}
		opts = opts[2+n:]
	}
	return false
}

func TestDHCPRefusesOtherAddressesAndServers(t *testing.T) {
	for name, frame := range map[string][]byte{
		"other address": dhcpRequest(3, 50, 4, 10, 77, 0, 3),
		"other server":  dhcpRequest(3, 50, 4, 10, 77, 0, 2, 54, 4, 10, 77, 0, 9),
		"truncated":     dhcpRequest(1, 50, 4, 10),
	} {
		if dhcpReply(frame, testMAC, "") != nil {
			t.Errorf("%s was answered", name)
		}
	}
	other := dhcpRequest(1)
	if dhcpReply(other, [6]byte{2, 0, 0, 77, 0, 9}, "") != nil {
		t.Error("request from another MAC was answered")
	}
}

func TestIPv6AndForeignMACAreIgnored(t *testing.T) {
	a, b := datagramPair(t)
	g, err := NewGateway(a, testMAC, &fakeExit{backend: "127.0.0.1:1"}, "9.9.9.9:53")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ipv6 := make([]byte, 60)
	copy(ipv6[6:12], testMAC[:])
	ipv6[12], ipv6[13] = 0x86, 0xdd
	foreign := dhcpRequest(1)
	copy(foreign[6:12], []byte{2, 0, 0, 77, 0, 9})
	g.ingress(ipv6)
	g.ingress(foreign)
	_ = b.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := b.Read(make([]byte, 2048)); err == nil {
		t.Fatalf("gateway answered with %d bytes", n)
	}
}

func arpRequest(senderIP, targetIP [4]byte) []byte {
	f := make([]byte, 42)
	for i := 0; i < 6; i++ {
		f[i] = 255
	}
	copy(f[6:12], testMAC[:])
	f[12], f[13] = 0x08, 0x06
	copy(f[14:], []byte{0, 1, 8, 0, 6, 4, 0, 1})
	copy(f[22:28], testMAC[:])
	copy(f[28:32], senderIP[:])
	copy(f[38:42], targetIP[:])
	return f
}

// macOS probes its leased address with ARP before using it. An answer means
// "address in use" and the guest declines the lease.
func TestARPAnswersOnlyForTheGateway(t *testing.T) {
	a, b := datagramPair(t)
	g, err := NewGateway(a, testMAC, &fakeExit{backend: "127.0.0.1:1"}, "9.9.9.9:53")
	if err != nil {
		t.Fatal(err)
	}
	go g.Run()
	defer g.Close()
	go func() {
		// feed frames the way the guest's NIC does
		for _, f := range [][]byte{
			arpRequest([4]byte{}, guestIP),              // probe of its own address
			arpRequest(guestIP, [4]byte{10, 77, 0, 50}), // some other host
			arpRequest(guestIP, gatewayIP),              // the gateway
		} {
			_, _ = b.Write(f)
			time.Sleep(50 * time.Millisecond)
		}
	}()
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	replies := 0
	for {
		n, err := b.Read(buf)
		if err != nil {
			break
		}
		if n >= 42 && buf[12] == 8 && buf[13] == 6 && buf[21] == 2 {
			replies++
			if [4]byte(buf[28:32]) != gatewayIP {
				t.Fatalf("ARP reply claims %v", buf[28:32])
			}
		}
	}
	if replies != 1 {
		t.Fatalf("got %d ARP replies, want exactly one (the gateway)", replies)
	}
}

func TestOnlyPublicDestinationsAreDialed(t *testing.T) {
	for addr, want := range map[[4]byte]bool{
		{93, 184, 216, 34}: true, {1, 1, 1, 1}: true, {100, 63, 0, 1}: true, {100, 128, 0, 1}: true,
		{10, 77, 0, 1}: false, {10, 0, 0, 1}: false, {127, 0, 0, 1}: false, {192, 168, 1, 59}: false,
		{172, 16, 0, 1}: false, {172, 31, 255, 1}: false, {169, 254, 1, 1}: false,
		{100, 64, 0, 1}: false, {100, 112, 108, 48}: false, {100, 127, 255, 1}: false,
		{198, 18, 0, 1}: false, {224, 0, 0, 1}: false, {255, 255, 255, 255}: false, {0, 0, 0, 0}: false,
	} {
		if got := allowedDestination(netip.AddrFrom4(addr)); got != want {
			t.Errorf("%v: allowed=%v, want %v", addr, got, want)
		}
	}
}
