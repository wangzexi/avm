package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/sniff"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const (
	webPrefaceTimeout  = 60 * time.Second
	maxWebPreface      = 64 << 10
	tlsHandshakeRecord = 22
)

func (e *SingExit) route(ctx context.Context, conn net.Conn, source, target M.Socksaddr) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if e.ctx.Err() != nil {
		return
	}
	metadata := adapter.InboundContext{Inbound: guestInbound, Source: source, Destination: target}
	routed := conn
	if target.Port == 80 || target.Port == 443 {
		var err error
		routed, err = readWebPreface(ctx, conn, &metadata, webPrefaceTimeout)
		if err != nil {
			return
		}
	}
	if ctx.Err() != nil || e.ctx.Err() != nil {
		return
	}
	closed := make(chan struct{})
	e.instance.Router().RouteConnectionEx(ctx, routed, metadata, N.OnceClose(func(error) { close(closed) }))
	select {
	case <-closed:
	case <-ctx.Done():
	}
}

func readWebPreface(ctx context.Context, conn net.Conn, metadata *adapter.InboundContext, timeout time.Duration) (net.Conn, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	defer conn.SetReadDeadline(time.Time{})
	var prefix bytes.Buffer
	reader := bufio.NewReader(io.TeeReader(io.LimitReader(conn, maxWebPreface), &prefix))
	first, err := reader.Peek(1)
	if err != nil {
		return nil, err
	}
	switch {
	case first[0] == tlsHandshakeRecord:
		// The TLS parser waits for complete records, even if the ClientHello spans several.
		err = sniff.TLSClientHello(ctx, metadata, reader)
	case first[0] >= 'A' && first[0] <= 'Z':
		err = sniff.HTTPHost(ctx, metadata, reader)
	}
	if err != nil {
		return nil, err
	}
	metadata.Domain = strings.TrimSuffix(strings.ToLower(metadata.Domain), ".")
	if _, err := netip.ParseAddr(metadata.Domain); err == nil || !M.IsDomainName(metadata.Domain) {
		metadata.Domain = ""
	}
	return &bufferedConn{Conn: conn, reader: io.MultiReader(bytes.NewReader(prefix.Bytes()), conn)}, nil
}

type bufferedConn struct {
	net.Conn
	reader io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	closeWrite(c.Conn)
	return nil
}
