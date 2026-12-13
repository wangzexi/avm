package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/sagernet/gvisor/pkg/tcpip"
	M "github.com/sagernet/sing/common/metadata"
)

func (g *Gateway) serveTailnetGuest(ctx context.Context, conn net.Conn, network string, port uint16) {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	upstream, err := g.dialGuest(dialCtx, network, port)
	cancel()
	if err == nil {
		relayTailnet(ctx, conn, upstream, network)
	}
}

func (g *Gateway) serveTailnetExit(ctx context.Context, exit *SingExit, conn net.Conn, network string, src, dst netip.AddrPort) {
	if !dst.Addr().Is4() || network != "tcp" && dst.Port() != 53 {
		return
	}
	if exit == nil || exit.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(exit.ctx, cancel)()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	if dst.Port() == 53 {
		resolve := func(ctx context.Context, query []byte) ([]byte, error) {
			return resolveTailnet(ctx, exit, query)
		}
		if network == "tcp" {
			serveDNSStream(ctx, conn, resolve)
		} else {
			g.serveTailnetDNSDatagrams(ctx, conn, resolve)
		}
		return
	}
	if exit.router == nil {
		if !allowedDestination(tcpip.AddrFrom4(dst.Addr().As4())) {
			return
		}
		dialCtx, stop := context.WithTimeout(ctx, dialTimeout)
		upstream, err := exit.dialChain(dialCtx, network, M.SocksaddrFromNetIP(dst))
		stop()
		if err == nil {
			relayTailnet(ctx, conn, upstream, network)
		}
		return
	}
	if !admits(exit, tcpip.AddrFrom4(dst.Addr().As4())) {
		return
	}

	exit.route(ctx, conn, M.SocksaddrFrom(netip.AddrFrom4(guestIP), src.Port()), M.SocksaddrFromNetIP(dst))
}

func resolveTailnet(ctx context.Context, exit *SingExit, query []byte) ([]byte, error) {
	if len(query) < 12 || len(query) > 65535 || ctx.Err() != nil || exit.ctx.Err() != nil {
		return nil, errors.New("tailnet DNS unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	return exit.resolve(ctx, query)
}

func (g *Gateway) serveTailnetDNSDatagrams(ctx context.Context, conn net.Conn, resolve func(context.Context, []byte) ([]byte, error)) {
	buf := make([]byte, 65535)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(udpIdleTimeout))
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		select {
		case g.dnsSlots <- struct{}{}:
			query := append([]byte(nil), buf[:n]...)
			go func() {
				defer func() { <-g.dnsSlots }()
				if reply, err := resolve(ctx, query); err == nil && ctx.Err() == nil {
					_, _ = conn.Write(reply)
				}
			}()
		default:
		}
	}
}

func relayTailnet(ctx context.Context, a, b net.Conn, network string) {
	defer b.Close()
	defer context.AfterFunc(ctx, func() { _ = a.Close(); _ = b.Close() })()
	done := make(chan struct{}, 2)
	copyDirection := func(dst, src net.Conn) {
		if network == "tcp" {
			_, err := io.Copy(dst, src)
			if err == nil {
				closeWrite(dst)
			} else {
				_ = a.Close()
				_ = b.Close()
			}
		} else {
			// A separate Read and Write preserves datagram boundaries,
			// including zero-length datagrams.
			p := make([]byte, 65535)
			for ctx.Err() == nil {
				_ = src.SetReadDeadline(time.Now().Add(time.Minute))
				n, err := src.Read(p)
				if err != nil {
					break
				}
				_ = dst.SetWriteDeadline(time.Now().Add(dialTimeout))
				if _, err := dst.Write(p[:n]); err != nil {
					break
				}
			}
			_ = a.Close()
			_ = b.Close()
		}
		done <- struct{}{}
	}
	go copyDirection(a, b)
	go copyDirection(b, a)
	<-done
	<-done
}
