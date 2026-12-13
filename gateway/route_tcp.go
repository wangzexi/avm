package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/sniff"
	"github.com/sagernet/sing/common"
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
	limit := &io.LimitedReader{R: conn, N: maxWebPreface}
	reader := bufio.NewReader(io.TeeReader(limit, &prefix))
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
	// Once data arrives, an unrecognized protocol can still use IP rules.
	if err != nil {
		var timeout net.Error
		if ctx.Err() != nil || errors.As(err, &timeout) && timeout.Timeout() ||
			limit.N == 0 && (errors.Is(err, io.EOF) || errors.Is(err, sniff.ErrNeedMoreData)) {
			return nil, err
		}
		metadata.Domain = ""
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

// A successful EOF is half-closed so that the peer can still send its reply.
func relayTCP(ctx context.Context, a, b net.Conn) {
	closeBoth := func() { _ = a.Close(); _ = b.Close() }
	defer context.AfterFunc(ctx, closeBoth)()
	copyStream := func(dst, src net.Conn) {
		if _, err := io.Copy(dst, src); err != nil {
			closeBoth()
			return
		}
		closeWrite(dst)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		copyStream(a, b)
	}()
	copyStream(b, a)
	<-done
}

// closeWrite relays the guest's FIN to the exit when the connection can
// half-close. When it cannot, the connection is left open: closing it fully
// would cut the response the guest is still waiting for.
func closeWrite(c net.Conn) {
	if cw, ok := common.Cast[N.WriteCloser](c); ok {
		_ = cw.CloseWrite()
	}
}
