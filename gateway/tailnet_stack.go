//go:build with_tailscale

package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv6"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/gvisor/pkg/waiter"
	"github.com/sagernet/tailscale/net/packet"
	"github.com/sagernet/tailscale/net/tstun"
	"github.com/sagernet/tailscale/types/ipproto"
	"github.com/sagernet/tailscale/wgengine/filter"
	"github.com/sagernet/tailscale/wgengine/netstack/gro"
)

type tailnetIdentity struct {
	addresses []netip.Addr
	approved  bool
}

// This stack has exactly one link, back to WireGuard. It has no host
// forwarding, ping, management or DNS handlers of its own.
type tailnetStack struct {
	ctx       context.Context
	cancel    context.CancelFunc
	stack     *stack.Stack
	link      *channel.Endpoint
	gateway   *Gateway
	send      func([]byte) error
	host      func() ([]net.Addr, error)
	serve     func(context.Context, net.Conn, string, netip.AddrPort, netip.AddrPort, tailnetDestination, *SingExit)
	identity  atomic.Pointer[tailnetIdentity]
	allowExit atomic.Bool

	policyMu   sync.Mutex
	exitCtx    context.Context
	cancelExit context.CancelFunc

	slots chan struct{}
	done  chan struct{}
	mu    sync.RWMutex
}

func newTailnetStack(parent context.Context, gateway *Gateway, send func([]byte) error) (*tailnetStack, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &tailnetStack{
		ctx: ctx, cancel: cancel, gateway: gateway, send: send, host: net.InterfaceAddrs,
		link: channel.New(1024, 1280, ""), slots: make(chan struct{}, maxFlows),
		done: make(chan struct{}),
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		}),
	}
	if err := s.stack.CreateNIC(nicID, s.link); err != nil {
		cancel()
		s.stack.Close()
		return nil, fmt.Errorf("tailnet stack: %v", err)
	}
	s.stack.SetPromiscuousMode(nicID, true)
	s.stack.SetSpoofing(nicID, true)
	s.stack.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: nicID},
		{Destination: header.IPv6EmptySubnet, NIC: nicID},
	})
	s.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s.stack, 0, maxFlows, s.tcp).HandlePacket)
	s.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s.stack, s.udp).HandlePacket)
	go s.writeLoop()
	return s, nil
}

func (s *tailnetStack) writeLoop() {
	defer close(s.done)
	for s.ctx.Err() == nil {
		pkt := s.link.ReadContext(s.ctx)
		if pkt == nil {
			return
		}
		view := pkt.ToView()
		data := append([]byte(nil), view.AsSlice()...)
		view.Release()
		pkt.DecRef()
		_ = s.send(data)
	}
}

func (s *tailnetStack) close() {
	s.cancel()
	s.mu.Lock()
	s.stack.Close()
	s.link.Close()
	s.mu.Unlock()
	<-s.done
	s.stack.Wait()
}

func (s *tailnetStack) attach(tun *tstun.Wrapper) {
	tun.PostFilterPacketInboundFromWireGuard = func(p *packet.Parsed, _ *tstun.Wrapper, batch *gro.GRO) (filter.Response, *gro.GRO) {
		s.ingress(p)
		return filter.DropSilently, batch
	}
}

func (s *tailnetStack) ingress(p *packet.Parsed) {
	if p.IPProto != ipproto.TCP && p.IPProto != ipproto.UDP {
		return
	}
	id := s.identity.Load()
	if id == nil || len(id.addresses) == 0 || p.Dst.Port() == 0 ||
		classifyTailnetDestination(p.Dst.Addr(), id.addresses, nil, s.allowExit.Load() && id.approved) == tailnetReject {
		return
	}
	var protocol tcpip.NetworkProtocolNumber
	switch p.IPVersion {
	case 4:
		// The first fragment can still be marked as TCP/UDP by Tailscale.
		if len(p.Buffer()) < header.IPv4MinimumSize || header.IPv4(p.Buffer()).More() {
			return
		}
		protocol = ipv4.ProtocolNumber
	case 6:
		// Reject extensions, including fragmentation, at the same boundary.
		if len(p.Buffer()) < header.IPv6MinimumSize || p.Buffer()[6] != byte(p.IPProto) {
			return
		}
		protocol = ipv6.ProtocolNumber
	default:
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ctx.Err() != nil {
		return
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), p.Buffer()...))})
	s.link.InjectInbound(protocol, pkt)
	pkt.DecRef()
}

func (s *tailnetStack) targets(id stack.TransportEndpointID) (src, dst netip.AddrPort, kind tailnetDestination) {
	source, _ := netip.AddrFromSlice(id.RemoteAddress.AsSlice())
	destination, _ := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	src = netip.AddrPortFrom(source.Unmap(), id.RemotePort)
	dst = netip.AddrPortFrom(destination.Unmap(), id.LocalPort)
	node := s.identity.Load()
	if node == nil || !src.IsValid() || !dst.IsValid() || s.ctx.Err() != nil {
		return
	}
	host, err := hostAddresses(s.host)
	if err == nil {
		kind = classifyTailnetDestination(dst.Addr(), node.addresses, host, s.allowExit.Load() && node.approved)
		if kind == tailnetExit && !destination.Is4() {
			// Reject TCP in the forwarder so clients receive a RST and can retry IPv4.
			kind = tailnetReject
		}
	}
	return
}

func (s *tailnetStack) reserve() bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *tailnetStack) flowPolicy(target tailnetDestination) (context.Context, *SingExit) {
	if target == tailnetGuest {
		return s.ctx, nil
	}
	if target == tailnetExit {
		ctx := s.exitContext()
		exit, _ := s.gateway.currentExit().(*SingExit)
		if ctx != nil && exit != nil && exit.ctx.Err() == nil {
			return ctx, exit
		}
	}
	return nil, nil
}

func (s *tailnetStack) tcp(r *tcp.ForwarderRequest) {
	src, dst, target := s.targets(r.ID())
	// Bind the policy before gVisor completes the handshake across a reload.
	ctx, exit := s.flowPolicy(target)
	if ctx == nil || !s.reserve() {
		r.Complete(true)
		return
	}
	defer func() { <-s.slots }()
	var q waiter.Queue
	ep, err := r.CreateEndpoint(&q)
	r.Complete(err != nil)
	if err != nil {
		return
	}
	s.serve(ctx, gonet.NewTCPConn(&q, ep), "tcp", src, dst, target, exit)
}

func (s *tailnetStack) udp(r *udp.ForwarderRequest) bool {
	src, dst, target := s.targets(r.ID())
	ctx, exit := s.flowPolicy(target)
	if ctx == nil || (target == tailnetExit && dst.Port() != 53) || !s.reserve() {
		return true
	}
	var q waiter.Queue
	ep, err := r.CreateEndpoint(&q)
	if err != nil {
		<-s.slots
		return true
	}
	go func() {
		defer func() { <-s.slots }()
		s.serve(ctx, gonet.NewUDPConn(&q, ep), "udp", src, dst, target, exit)
	}()
	return true
}

func (s *tailnetStack) setExit(on bool) {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	s.allowExit.Store(on)
	s.updateExitContext()
}

func (s *tailnetStack) updateIdentity(id *tailnetIdentity) {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	if previous := s.identity.Swap(id); previous != nil && !slices.Equal(previous.addresses, id.addresses) {
		s.cancelExitContext()
	}
	s.updateExitContext()
}

func (s *tailnetStack) exitContext() context.Context {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	return s.exitCtx
}

func (s *tailnetStack) updateExitContext() {
	id := s.identity.Load()
	if s.allowExit.Load() && id != nil && id.approved && len(id.addresses) != 0 {
		if s.exitCtx == nil {
			s.exitCtx, s.cancelExit = context.WithCancel(s.ctx)
		}
	} else {
		s.cancelExitContext()
	}
}

func (s *tailnetStack) cancelExitContext() {
	if s.cancelExit != nil {
		s.cancelExit()
		s.exitCtx, s.cancelExit = nil, nil
	}
}
