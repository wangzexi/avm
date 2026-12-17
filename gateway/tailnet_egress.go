package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/miekg/dns"
	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/direct"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/service"
)

type tailnetEgressKey struct{}
type tailnetEgress func() ([]net.Addr, error)

var errTailnetHost = errors.New("tailnet host destination refused")

func tailnetHost(ctx context.Context) tailnetEgress {
	host, _ := ctx.Value(tailnetEgressKey{}).(tailnetEgress)
	return host
}

func (host tailnetEgress) check(addresses ...netip.Addr) error {
	local, err := hostAddresses(host)
	if err != nil {
		return err
	}
	for _, address := range addresses {
		if !address.Unmap().Is4() || classifyTailnetDestination(address, nil, local, true) != tailnetExit {
			return errTailnetHost
		}
	}
	return nil
}

// Check explicit direct routes against their final target after route overrides.
func gatewayBoxContext(parent context.Context) context.Context {
	outs := include.OutboundRegistry()
	outbound.Register[option.DirectOutboundOptions](outs, C.TypeDirect, func(ctx context.Context, router adapter.Router, logger log.ContextLogger, tag string, options option.DirectOutboundOptions) (adapter.Outbound, error) {
		raw, err := direct.NewOutbound(ctx, router, logger, tag, options)
		if err != nil {
			return nil, err
		}
		return &guardedDirect{Outbound: raw.(*direct.Outbound), dns: service.FromContext[adapter.DNSRouter](ctx)}, nil
	})
	return box.Context(parent, include.InboundRegistry(), outs, include.EndpointRegistry(),
		guardedDNSRegistry{include.DNSTransportRegistry()}, include.ServiceRegistry())
}

type guardedDirect struct {
	*direct.Outbound
	dns adapter.DNSRouter
}

func (d *guardedDirect) needsGuard(ctx context.Context) bool {
	if tailnetHost(ctx) != nil {
		return true
	}
	metadata := adapter.ContextFrom(ctx)
	return d.Tag() == hostDirect && metadata != nil && metadata.Inbound == guestInbound
}

func (d *guardedDirect) addresses(ctx context.Context, dst M.Socksaddr, ips []netip.Addr, host tailnetEgress) ([]netip.Addr, error) {
	if len(ips) == 0 {
		if dst.IsIP() {
			ips = []netip.Addr{dst.Addr}
		} else {
			var err error
			ips, err = d.dns.Lookup(ctx, dst.Fqdn, adapter.DNSQueryOptions{Strategy: C.DomainStrategyIPv4Only})
			if err != nil {
				return nil, err
			}
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("direct route resolved to no addresses")
	}
	if host != nil {
		if err := host.check(ips...); err != nil {
			return nil, err
		}
	}
	if d.Tag() == hostDirect {
		for _, ip := range ips {
			if !allowedDestination(ip.Unmap()) {
				return nil, errors.New("host direct requires a public IPv4 destination")
			}
		}
	}
	return ips, nil
}

func (d *guardedDirect) DialContext(ctx context.Context, network string, dst M.Socksaddr) (net.Conn, error) {
	if !d.needsGuard(ctx) {
		return d.Outbound.DialContext(ctx, network, dst)
	}
	return d.DialParallelNetwork(ctx, network, dst, nil, nil, nil, nil, 0)
}

func (d *guardedDirect) DialParallel(ctx context.Context, network string, dst M.Socksaddr, ips []netip.Addr) (net.Conn, error) {
	if !d.needsGuard(ctx) {
		return d.Outbound.DialParallel(ctx, network, dst, ips)
	}
	return d.DialParallelNetwork(ctx, network, dst, ips, nil, nil, nil, 0)
}

func (d *guardedDirect) DialParallelNetwork(ctx context.Context, network string, dst M.Socksaddr, ips []netip.Addr, strategy *C.NetworkStrategy, types, fallback []C.InterfaceType, delay time.Duration) (net.Conn, error) {
	host := tailnetHost(ctx)
	if !d.needsGuard(ctx) {
		return d.Outbound.DialParallelNetwork(ctx, network, dst, ips, strategy, types, fallback, delay)
	}
	ips, err := d.addresses(ctx, dst, ips, host)
	if err != nil {
		return nil, err
	}
	conn, err := d.Outbound.DialParallelNetwork(ctx, network, dst, ips, strategy, types, fallback, delay)
	if err == nil && host != nil && network == "udp" {
		conn = &guardedUDPConn{Conn: conn, host: host}
	}
	return conn, err
}

func (d *guardedDirect) ListenPacket(ctx context.Context, dst M.Socksaddr) (net.PacketConn, error) {
	if !d.needsGuard(ctx) {
		return d.Outbound.ListenPacket(ctx, dst)
	}
	conn, _, err := d.ListenSerialNetworkPacket(ctx, dst, nil, nil, nil, nil, 0)
	return conn, err
}

func (d *guardedDirect) ListenSerialNetworkPacket(ctx context.Context, dst M.Socksaddr, ips []netip.Addr, strategy *C.NetworkStrategy, types, fallback []C.InterfaceType, delay time.Duration) (net.PacketConn, netip.Addr, error) {
	host := tailnetHost(ctx)
	if !d.needsGuard(ctx) {
		return d.Outbound.ListenSerialNetworkPacket(ctx, dst, ips, strategy, types, fallback, delay)
	}
	ips, err := d.addresses(ctx, dst, ips, host)
	if err != nil {
		return nil, netip.Addr{}, err
	}
	conn, address, err := d.Outbound.ListenSerialNetworkPacket(ctx, dst, ips, strategy, types, fallback, delay)
	if err == nil {
		check := func(to netip.Addr) error {
			if d.Tag() == hostDirect && !allowedDestination(to.Unmap()) {
				return errors.New("host direct requires a public IPv4 destination")
			}
			if host != nil {
				return host.check(to)
			}
			return nil
		}
		conn = &guardedPacketConn{PacketConn: conn, check: check}
	}
	return conn, address, err
}

// DNS transports reuse sockets after the context that opened them has ended.
type guardedUDPConn struct {
	net.Conn
	host tailnetEgress
}

func (c *guardedUDPConn) Write(p []byte) (int, error) {
	if err := c.host.check(M.AddrFromNet(c.RemoteAddr())); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// An unconnected socket can send anywhere, so every datagram is checked.
type guardedPacketConn struct {
	net.PacketConn
	check func(netip.Addr) error
}

func (c *guardedPacketConn) WriteTo(p []byte, to net.Addr) (int, error) {
	if err := c.check(M.AddrFromNet(to)); err != nil {
		return 0, err
	}
	return c.PacketConn.WriteTo(p, to)
}

type guardedDNSRegistry struct{ adapter.DNSTransportRegistry }

func (r guardedDNSRegistry) CreateDNSTransport(ctx context.Context, logger log.ContextLogger, tag, transportType string, options any) (adapter.DNSTransport, error) {
	transport, err := r.DNSTransportRegistry.CreateDNSTransport(ctx, logger, tag, transportType, options)
	if err != nil {
		return nil, err
	}
	dial, ok := options.(interface{ TakeDialerOptions() option.DialerOptions })
	if !ok {
		return transport, nil
	}
	detour := dial.TakeDialerOptions().Detour
	if detour != hostDirect && detour != hostLAN {
		return transport, nil
	}
	server, ok := options.(option.ServerOptionsWrapper)
	if !ok {
		_ = transport.Close()
		return nil, errors.New("direct DNS transport has no server address")
	}
	ip, err := netip.ParseAddr(server.TakeServerOptions().Server)
	if err != nil {
		_ = transport.Close()
		return nil, err
	}
	return &guardedDNS{DNSTransport: transport, server: ip}, nil
}

type guardedDNS struct {
	adapter.DNSTransport
	server netip.Addr
}

func (d *guardedDNS) Exchange(ctx context.Context, message *dns.Msg) (*dns.Msg, error) {
	if host := tailnetHost(ctx); host != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := host.check(d.server); err != nil {
			return nil, err
		}
	}
	return d.DNSTransport.Exchange(ctx, message)
}
