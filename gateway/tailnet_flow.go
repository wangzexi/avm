package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	M "github.com/sagernet/sing/common/metadata"
)

func (g *Gateway) serveTailnetGuest(ctx context.Context, conn net.Conn, network string, port uint16) {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	upstream, err := g.dialGuest(dialCtx, network, port)
	cancel()
	if err == nil {
		defer upstream.Close()
		if network == "tcp" {
			relayTCP(ctx, conn, upstream)
		} else {
			relayUDP(conn, upstream)
		}
	}
}

// dialGuest only accepts a port: callers cannot redirect this path to the host.
func (g *Gateway) dialGuest(ctx context.Context, network string, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, errors.New("invalid guest port")
	}
	address := tcpip.FullAddress{NIC: nicID, Addr: tcpip.AddrFrom4(guestIP), Port: port}
	switch network {
	case "tcp":
		return gonet.DialContextTCP(ctx, g.stack, address, ipv4.ProtocolNumber)
	case "udp":
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return gonet.DialUDP(g.stack, nil, &address, ipv4.ProtocolNumber)
	default:
		return nil, errors.New("unsupported guest network")
	}
}

func (g *Gateway) serveTailnetExit(ctx context.Context, exit *SingExit, conn net.Conn, network string, src, dst netip.AddrPort) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(exit.ctx, cancel)()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	if dst.Port() == 53 {
		resolve := func(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
			return resolveDNS(ctx, exit, exit.dns, query)
		}
		if network == "tcp" {
			serveDNSStream(ctx, conn, resolve)
		} else {
			g.serveDNSDatagrams(ctx, conn, dns.MaxMsgSize, resolve)
		}
		return
	}
	if !admits(exit, dst.Addr()) {
		return
	}
	if exit.router != nil {
		exit.route(ctx, conn, M.SocksaddrFrom(netip.AddrFrom4(guestIP), src.Port()), M.SocksaddrFromNetIP(dst))
		return
	}
	dialCtx, stop := context.WithTimeout(ctx, dialTimeout)
	upstream, err := exit.DialContext(dialCtx, dst.String())
	stop()
	if err == nil {
		defer upstream.Close()
		relayTCP(ctx, conn, upstream)
	}
}

func relayUDP(a, b net.Conn) {
	done := make(chan struct{})
	copyDatagrams := func(dst, src net.Conn) {
		defer func() { _ = a.Close(); _ = b.Close() }()
		p := make([]byte, 65535)
		for {
			_ = src.SetReadDeadline(time.Now().Add(time.Minute))
			n, err := src.Read(p)
			if err != nil {
				return
			}
			_ = dst.SetWriteDeadline(time.Now().Add(dialTimeout))
			if _, err := dst.Write(p[:n]); err != nil {
				return
			}
		}
	}
	go func() {
		defer close(done)
		copyDatagrams(a, b)
	}()
	copyDatagrams(b, a)
	<-done
}
