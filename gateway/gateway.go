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

	"github.com/miekg/dns"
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
	M "github.com/sagernet/sing/common/metadata"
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
	guest    net.Conn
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

	magicDNSChanged chan struct{}
	magicDNSSuffix  string
}

// NewGateway attaches to a datagram socket that carries the guest's Ethernet
// frames. The guest's MAC is the only source address that is accepted.
func NewGateway(link net.Conn, mac [6]byte, exit Exit, dns string) (*Gateway, error) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &Gateway{
		link: link, mac: mac, dns: dns, exit: exit, ctx: ctx, cancel: cancel,
		flows:           map[*flow]struct{}{},
		pending:         map[stack.TransportEndpointID]struct{}{},
		dnsSlots:        make(chan struct{}, maxDNS),
		magicDNSChanged: make(chan struct{}),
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
			reply := dhcpReply(frame, g.mac, g.magicDNSSearchDomain())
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

func (g *Gateway) onSYN(r *tcp.ForwarderRequest) {
	id := r.ID()
	exit, epoch := g.exitSnapshot()
	if id.LocalPort != 53 && !isHost(id.LocalAddress) && !admits(exit, netip.AddrFrom4(id.LocalAddress.As4())) {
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
	host := isHost(id.LocalAddress)
	if !host && (id.LocalPort == 53 || routed != nil && routed.router != nil) {
		g.serveRouted(r, id, exit, epoch)
		return
	}
	ctx, cancel := context.WithTimeout(g.ctx, dialTimeout)
	defer cancel()
	if host {
		upstream, err := dialHost(ctx, id.LocalPort)
		if err != nil {
			r.Complete(true) // nothing listens there: refuse, as the host would
			return
		}
		g.relay(r, upstream, epoch)
		return
	}
	target := net.JoinHostPort(id.LocalAddress.String(), fmt.Sprint(id.LocalPort))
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
	relayTCP(g.ctx, f.guest, f.upstream)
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
		serveDNSStream(ctx, f.guest, func(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
			return g.resolveAt(ctx, exit, epoch, query)
		})
		return
	}
	source := M.SocksaddrFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort)
	target := M.SocksaddrFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
	exit.(*SingExit).route(ctx, f.guest, source, target)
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
	if routed, ok := exit.(*SingExit); !ok || routed.lanDNS == nil {
		g.magicDNSSuffix = ""
	}
	close(g.magicDNSChanged)
	g.magicDNSChanged = make(chan struct{})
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
		g.forwardUDP(r, id)
		return true
	}
	var queue waiter.Queue
	endpoint, err := r.CreateEndpoint(&queue)
	if err != nil {
		return true
	}
	go g.serveDNSDatagrams(g.ctx, gonet.NewUDPConn(&queue, endpoint), 4096, g.resolve)
	return true
}

// forwardUDP carries a conversation through the routing policy. What the policy
// cannot carry is dropped without an answer. It runs on the delivery path, so
// the endpoint exists before the guest's next datagram is looked up.
func (g *Gateway) forwardUDP(r *udp.ForwarderRequest, id stack.TransportEndpointID) {
	exit, epoch := g.exitSnapshot()
	routed, _ := exit.(*SingExit)
	address := netip.AddrFrom4(id.LocalAddress.As4())
	// The older chain format carries TCP only, and the host's loopback is
	// reached by TCP only.
	if routed == nil || routed.router == nil || isHost(id.LocalAddress) || !address.IsGlobalUnicast() || !admits(exit, address) {
		return
	}
	g.mu.Lock()
	full := len(g.flows)+len(g.pending) >= maxFlows
	g.mu.Unlock()
	if full {
		return
	}
	var queue waiter.Queue
	endpoint, err := r.CreateEndpoint(&queue)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(g.ctx)
	f := &flow{endpoint: endpoint, guest: gonet.NewUDPConn(&queue, endpoint), cancel: cancel}
	g.mu.Lock()
	g.flows[f] = struct{}{}
	g.mu.Unlock()
	source := M.SocksaddrFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort)
	target := M.SocksaddrFrom(address, id.LocalPort)
	go func() {
		defer func() {
			cancel()
			g.mu.Lock()
			delete(g.flows, f)
			g.mu.Unlock()
			f.guest.Close()
		}()
		if g.epoch.Load() == epoch {
			routed.routePackets(ctx, f.guest, source, target)
		}
	}()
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
