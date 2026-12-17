package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/sniff"
	"github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const (
	quicPrefaceTimeout = 5 * time.Second
	// A ClientHello with post-quantum keys takes two datagrams; retransmissions
	// and early data may come between them.
	maxQUICPreface = 8
	// Longer than a browser keeps an idle QUIC connection: a flow that was
	// forgotten could not be named again from its later packets.
	udpFlowTimeout = 5 * time.Minute
)

// routePackets sends one UDP conversation through the same rules as TCP. An
// outbound that cannot carry UDP refuses it, and the router tries no other.
func (e *SingExit) routePackets(ctx context.Context, conn net.Conn, source, target M.Socksaddr) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if e.ctx.Err() != nil {
		return
	}
	metadata := adapter.InboundContext{Inbound: guestInbound, Source: source, Destination: target, UDPTimeout: udpFlowTimeout}
	if target.Port == 443 {
		// Without the name a web connection could leave by another route than
		// the one its site was given. The browser falls back to TCP.
		read, err := readQUICPreface(ctx, conn, &metadata, quicPrefaceTimeout)
		if err != nil {
			return
		}
		conn = &replayConn{Conn: conn, pending: read}
	}
	if ctx.Err() != nil || e.ctx.Err() != nil {
		return
	}
	closed := make(chan struct{})
	e.instance.Router().RoutePacketConnectionEx(ctx, bufio.NewUnbindPacketConnWithAddr(conn, target), metadata, N.OnceClose(func(error) { close(closed) }))
	select {
	case <-closed:
	case <-ctx.Done():
	}
}

// readQUICPreface reads datagrams until the server name in them is known, and
// returns what it read.
func readQUICPreface(ctx context.Context, conn net.Conn, metadata *adapter.InboundContext, timeout time.Duration) ([][]byte, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	defer conn.SetReadDeadline(time.Time{})
	var read [][]byte
	buffer := make([]byte, 65535)
	for len(read) < maxQUICPreface {
		n, err := conn.Read(buffer)
		if err != nil {
			return nil, err
		}
		read = append(read, bytes.Clone(buffer[:n]))
		err = sniff.QUICClientHello(ctx, metadata, bytes.Clone(buffer[:n]))
		if errors.Is(err, sniff.ErrNeedMoreData) {
			continue
		}
		metadata.Domain = strings.TrimSuffix(strings.ToLower(metadata.Domain), ".")
		if _, address := netip.ParseAddr(metadata.Domain); err != nil || address == nil || !M.IsDomainName(metadata.Domain) {
			break
		}
		return read, nil
	}
	return nil, errors.New("no QUIC server name")
}

// replayConn hands out the datagrams already read, one for each Read.
type replayConn struct {
	net.Conn
	pending [][]byte
}

func (c *replayConn) Read(p []byte) (int, error) {
	if len(c.pending) == 0 {
		return c.Conn.Read(p)
	}
	n := copy(p, c.pending[0])
	c.pending = c.pending[1:]
	return n, nil
}
