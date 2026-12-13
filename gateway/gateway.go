package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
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
	"github.com/sagernet/gvisor/pkg/waiter"
	"github.com/sagernet/sing/common"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const (
	nicID          = 1
	maxFlows       = 4096
	maxDNS         = 32
	dialTimeout    = 15 * time.Second
	dnsTimeout     = 5 * time.Second
	udpIdleTimeout = 10 * time.Second
)

// Exit is the only way out of the gateway. There is deliberately no method
// that dials without going through the configured chain.
type Exit interface {
	DialContext(ctx context.Context, address string) (net.Conn, error)
}

type flow struct {
	endpoint tcpip.Endpoint
	guest    *gonet.TCPConn
	upstream net.Conn
	cancel   context.CancelFunc
}

type Gateway struct {
	link  net.Conn
	mac   [6]byte
	dns   string
	exit  Exit
	stack *stack.Stack
	ch    *channel.Endpoint

	ctx    context.Context
	cancel context.CancelFunc

	// epoch changes on every exit switch. A dial that started under an older
	// epoch used the old chain and must not be handed to the guest.
	epoch    atomic.Uint64
	mu       sync.Mutex
	flows    map[*flow]struct{}
	pending  map[stack.TransportEndpointID]struct{}
	dnsSlots chan struct{}
}

// NewGateway attaches to a datagram socket that carries the guest's Ethernet
// frames. The guest's MAC is the only source address that is accepted.
func NewGateway(link net.Conn, mac [6]byte, exit Exit, dns string) (*Gateway, error) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &Gateway{
		link: link, mac: mac, dns: dns, exit: exit, ctx: ctx, cancel: cancel,
		flows:    map[*flow]struct{}{},
		pending:  map[stack.TransportEndpointID]struct{}{},
		dnsSlots: make(chan struct{}, maxDNS),
	}
	// No IPv6 and no ICMP protocol is registered, so those packets are dropped
	// by the stack rather than answered.
	g.stack = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	g.ch = channel.New(1024, 1500, tcpip.LinkAddress(gatewayMAC[:]))
	if err := g.stack.CreateNIC(nicID, ethernet.New(g.ch)); err != nil {
		return nil, fmt.Errorf("create nic: %v", err)
	}
	address := tcpip.AddrFrom4(gatewayIP)
	if err := g.stack.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: address, PrefixLen: 24},
	}, stack.AddressProperties{}); err != nil {
		return nil, fmt.Errorf("add address: %v", err)
	}
	g.stack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nicID}})
	// Promiscuous plus spoofing lets the stack terminate connections that the
	// guest addresses to any destination, and answer from that address.
	g.stack.SetPromiscuousMode(nicID, true)
	g.stack.SetSpoofing(nicID, true)
	g.stack.AddStaticNeighbor(nicID, ipv4.ProtocolNumber, tcpip.AddrFrom4(guestIP), tcpip.LinkAddress(mac[:]))

	g.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(g.stack, 0, maxFlows, g.onSYN).HandlePacket)
	g.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(g.stack, g.onUDP).HandlePacket)
	return g, nil
}

// Run pumps frames until the socket closes or Close is called.
func (g *Gateway) Run() error {
	go g.writeLoop()
	buf := make([]byte, 65536)
	for {
		n, err := g.link.Read(buf)
		if err != nil {
			g.Close()
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		g.ingress(buf[:n])
	}
}

func (g *Gateway) Close() {
	g.cancel()
	g.ResetFlows()
	g.stack.Close()
}

func (g *Gateway) ingress(frame []byte) {
	if len(frame) < 14 || !bytes.Equal(frame[6:12], g.mac[:]) {
		return
	}
	switch binary.BigEndian.Uint16(frame[12:]) {
	case 0x0806:
		// Promiscuous mode makes the stack answer ARP for every address. The
		// guest probes its own leased address before using it and would see
		// that answer as a conflict (DHCPDECLINE). Only the gateway's own
		// address and the host's are ever answered.
		if len(frame) < 42 || binary.BigEndian.Uint16(frame[20:]) != 1 || (!bytes.Equal(frame[38:42], gatewayIP[:]) && !bytes.Equal(frame[38:42], hostIP[:])) {
			return
		}
	case 0x0800:
		if len(frame) >= 38 && frame[23] == 17 && frame[34] == 0 && frame[35] == 68 && frame[36] == 0 && frame[37] == 67 {
			reply := dhcpReply(frame, g.mac)
			if reply != nil {
				_, _ = g.link.Write(reply)
			}
			logf("dhcp: request answered=%v type=%d", reply != nil, dhcpType(frame))
			return
		}
	default:
		return // IPv6 and everything else
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), frame...))})
	g.ch.InjectInbound(0, pkt)
	pkt.DecRef()
}

func (g *Gateway) writeLoop() {
	for {
		pkt := g.ch.ReadContext(g.ctx)
		if pkt == nil {
			return
		}
		view := pkt.ToView()
		// A full socket buffer drops the frame, as a congested wire would.
		_, _ = g.link.Write(view.AsSlice())
		view.Release()
		pkt.DecRef()
	}
}

// allowedDestination admits public internet addresses only. Private and
// shared ranges are refused even though they would travel through the chain:
// an exit node that sits on the user's LAN or tailnet would otherwise hand the
// guest a path back to the host and its private networks.
func allowedDestination(address tcpip.Address) bool {
	b := address.As4()
	switch {
	case b[0] == 0, b[0] == 10, b[0] == 127, b[0] >= 224:
		return false
	case b[0] == 100 && b[1]&0xc0 == 64: // 100.64.0.0/10, CGNAT and Tailscale
		return false
	case b[0] == 169 && b[1] == 254, b[0] == 172 && b[1]&0xf0 == 16, b[0] == 192 && b[1] == 168:
		return false
	case b[0] == 198 && b[1]&0xfe == 18: // 198.18.0.0/15, benchmarking and fake-ip
		return false
	}
	return true
}

// lanDestination reports an address the LAN route covers. The guest's own
// subnet is not one: nothing on it is behind the host.
func lanDestination(address tcpip.Address) bool {
	ip := netip.AddrFrom4(address.As4())
	if netip.PrefixFrom(netip.AddrFrom4(gatewayIP), 24).Masked().Contains(ip) {
		return false
	}
	for _, prefix := range lanPrefixes {
		if netip.MustParsePrefix(prefix).Contains(ip) {
			return true
		}
	}
	return false
}

// admits is allowedDestination, widened to private networks only while the
// running configuration routes them.
func admits(exit Exit, address tcpip.Address) bool {
	if routed, ok := exit.(*SingExit); ok && routed.lan && lanDestination(address) {
		return true
	}
	return allowedDestination(address)
}

func (g *Gateway) onSYN(r *tcp.ForwarderRequest) {
	id := r.ID()
	exit, epoch := g.exitSnapshot()
	if id.LocalPort != 53 && !isHost(id.LocalAddress) && !admits(exit, id.LocalAddress) {
		r.Complete(false)
		return
	}
	g.mu.Lock()
	_, dup := g.pending[id]
	full := len(g.flows)+len(g.pending) >= maxFlows
	if !dup && !full {
		g.pending[id] = struct{}{}
	}
	g.mu.Unlock()
	if dup || full {
		// Retransmitted SYN while the first one is still dialing, or overload.
		r.Complete(false)
		return
	}
	go g.serve(r, id, exit, epoch)
}

func (g *Gateway) serve(r *tcp.ForwarderRequest, id stack.TransportEndpointID, exit Exit, epoch uint64) {
	defer func() {
		g.mu.Lock()
		delete(g.pending, id)
		g.mu.Unlock()
	}()
	if g.epoch.Load() != epoch {
		r.Complete(true)
		return
	}
	routed, _ := exit.(*SingExit)
	if id.LocalPort == 53 || (routed != nil && routed.router != nil && !isHost(id.LocalAddress)) {
		g.serveRouted(r, id, exit, epoch)
		return
	}
	ctx, cancel := context.WithTimeout(g.ctx, dialTimeout)
	defer cancel()
	if isHost(id.LocalAddress) {
		upstream, err := dialHost(ctx, id.LocalPort)
		if err != nil {
			r.Complete(true) // nothing listens there: refuse, as the host would
			return
		}
		g.relay(r, upstream, epoch)
		return
	}
	target := net.JoinHostPort(id.LocalAddress.String(), fmt.Sprint(id.LocalPort))
	if !allowedDestination(id.LocalAddress) {
		r.Complete(false)
		return
	}
	upstream, err := exit.DialContext(ctx, target)
	if err != nil {
		logf("tcp %s: exit refused: %v", target, err)
	}
	if err != nil || g.epoch.Load() != epoch {
		// Fail closed and silent: no SYN-ACK, no RST. The guest sees an
		// unanswered connection, never a link change.
		if upstream != nil {
			upstream.Close()
		}
		r.Complete(false)
		return
	}
	g.relay(r, upstream, epoch)
}

// relay completes the guest's handshake and copies between it and upstream,
// unless the exit was switched since epoch.
func (g *Gateway) relay(r *tcp.ForwarderRequest, upstream net.Conn, epoch uint64) {
	var queue waiter.Queue
	endpoint, terr := r.CreateEndpoint(&queue)
	if terr != nil {
		upstream.Close()
		r.Complete(true)
		return
	}
	r.Complete(false)
	f := &flow{endpoint: endpoint, guest: gonet.NewTCPConn(&queue, endpoint), upstream: upstream}
	g.mu.Lock()
	g.flows[f] = struct{}{}
	g.mu.Unlock()
	// A switch can land between the handshake and the registration above.
	// The epoch is bumped before ResetFlows scans, so one of the two sees us.
	if g.epoch.Load() != epoch {
		resetFlow(f)
	}
	done := make(chan struct{}, 2)
	pipe := func(dst io.Writer, src io.Reader, closeWrite func()) {
		_, _ = io.Copy(dst, src)
		closeWrite()
		done <- struct{}{}
	}
	go pipe(f.upstream, f.guest, func() { closeWrite(f.upstream) })
	go pipe(f.guest, f.upstream, func() { _ = f.guest.CloseWrite() })
	<-done
	<-done
	g.mu.Lock()
	delete(g.flows, f)
	g.mu.Unlock()
	f.upstream.Close()
	f.guest.Close()
}

func (g *Gateway) serveRouted(r *tcp.ForwarderRequest, id stack.TransportEndpointID, exit Exit, epoch uint64) {
	var queue waiter.Queue
	endpoint, err := r.CreateEndpoint(&queue)
	if err != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)
	ctx, cancel := context.WithCancel(g.ctx)
	defer cancel()
	f := &flow{endpoint: endpoint, guest: gonet.NewTCPConn(&queue, endpoint), cancel: cancel}
	g.mu.Lock()
	g.flows[f] = struct{}{}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.flows, f)
		g.mu.Unlock()
		f.guest.Close()
	}()
	if g.epoch.Load() != epoch {
		resetFlow(f)
		return
	}
	if id.LocalPort == 53 {
		serveDNSStream(ctx, f.guest, func(ctx context.Context, query []byte) ([]byte, error) {
			return g.resolveAt(ctx, exit, epoch, query)
		})
		return
	}
	if !admits(exit, id.LocalAddress) {
		resetFlow(f)
		return
	}
	source := M.SocksaddrFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort)
	target := M.SocksaddrFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
	exit.(*SingExit).route(ctx, f.guest, source, target)
}

// closeWrite relays the guest's FIN to the exit when the connection can
// half-close. When it cannot, the connection is left open: closing it fully
// would cut the response the guest is still waiting for.
func closeWrite(c net.Conn) {
	if cw, ok := common.Cast[N.WriteCloser](c); ok {
		_ = cw.CloseWrite()
	}
}

// ResetFlows tears down every connection with a RST so applications in the
// guest reconnect at once. It is used when the exit is switched on purpose.
func (g *Gateway) ResetFlows() {
	g.mu.Lock()
	flows := g.activeFlows()
	g.mu.Unlock()
	for _, f := range flows {
		resetFlow(f)
	}
}

// activeFlows is read with g.mu held.
func (g *Gateway) activeFlows() []*flow {
	flows := make([]*flow, 0, len(g.flows))
	for f := range g.flows {
		flows = append(flows, f)
	}
	return flows
}

func resetFlow(f *flow) {
	f.endpoint.Abort() // sends the RST
	if f.cancel != nil {
		f.cancel()
	}
	if f.upstream != nil {
		f.upstream.Close()
	}
	f.guest.Close()
}

// SwitchExit retires the old policy before new flows can take a snapshot.
func (g *Gateway) SwitchExit(exit Exit) {
	g.mu.Lock()
	if old, ok := g.exit.(*SingExit); ok && old != exit {
		old.cancel()
	}
	g.epoch.Add(1)
	g.exit = exit
	flows := g.activeFlows()
	g.mu.Unlock()
	for _, f := range flows {
		resetFlow(f)
	}
}

func (g *Gateway) currentExit() Exit {
	exit, _ := g.exitSnapshot()
	return exit
}

func (g *Gateway) exitSnapshot() (Exit, uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exit, g.epoch.Load()
}

func (g *Gateway) onUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	if id.LocalPort != 53 {
		return true // only DNS is carried; every other datagram is dropped
	}
	var queue waiter.Queue
	endpoint, err := r.CreateEndpoint(&queue)
	if err != nil {
		return true
	}
	conn := gonet.NewUDPConn(&queue, endpoint)
	go func() {
		defer conn.Close()
		buf := make([]byte, 4096)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(udpIdleTimeout))
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			query := append([]byte(nil), buf[:n]...)
			select {
			case g.dnsSlots <- struct{}{}:
				go func() {
					defer func() { <-g.dnsSlots }()
					epoch := g.epoch.Load()
					reply, err := g.resolve(query)
					if err == nil && g.epoch.Load() == epoch {
						_, _ = conn.Write(reply)
					}
				}()
			default:
			}
		}
	}()
	return true
}

// resolve uses the active policy even when the guest sends DNS to another IP.
func (g *Gateway) resolve(query []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(g.ctx, dnsTimeout)
	defer cancel()
	exit, epoch := g.exitSnapshot()
	return g.resolveAt(ctx, exit, epoch, query)
}

func (g *Gateway) resolveAt(ctx context.Context, exit Exit, epoch uint64, query []byte) ([]byte, error) {
	server := g.dns
	if routed, ok := exit.(*SingExit); ok {
		server = routed.dns
	}
	reply, err := resolveDNS(ctx, exit, server, query)
	if g.epoch.Load() != epoch {
		return nil, errors.New("gateway exit changed")
	}
	return reply, err
}

func resolveThroughChain(ctx context.Context, exit Exit, server string, query []byte) ([]byte, error) {
	c, err := exit.DialContext(ctx, server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	_ = c.SetDeadline(time.Now().Add(dnsTimeout))
	msg := make([]byte, 2+len(query))
	binary.BigEndian.PutUint16(msg, uint16(len(query)))
	copy(msg[2:], query)
	if _, err := c.Write(msg); err != nil {
		return nil, err
	}
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, err
	}
	reply := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "avm-gateway: "+format+"\n", args...)
}

// dhcpType reads the message type option for logging only.
func dhcpType(frame []byte) byte {
	if len(frame) < 283 {
		return 0
	}
	for opts := frame[282:]; len(opts) > 2 && opts[0] != 255; {
		if opts[0] == 53 {
			return opts[2]
		}
		if opts[0] == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2+int(opts[1]) {
			return 0
		}
		opts = opts[2+int(opts[1]):]
	}
	return 0
}
