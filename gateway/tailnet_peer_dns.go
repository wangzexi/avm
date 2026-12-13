//go:build with_tailscale

package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/tailscale/util/dnsname"
	"github.com/sagernet/tailscale/wgengine/filter"
)

const tailnetDNSMediaType = "application/dns-message"

var tailnetDNSPreface = []byte("POST /dns-query ")

// Only the Tailscale DNS request is consumed on this port. Preserve the
// original byte stream for other guest clients, including server-first TCP.
func (n *tailnetNode) peerDNS(ctx context.Context, conn net.Conn, src, dst netip.AddrPort) (net.Conn, bool) {
	exitCtx := n.stack.exitContext()
	if exitCtx == nil || !n.peerCanUseDNS(src) {
		return conn, false
	}
	req, reader := readTailnetDNSRequest(conn, dst)
	if req == nil {
		return &bufferedConn{Conn: conn, reader: reader}, false
	}
	queryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(exitCtx, cancel)()
	reply, status := n.resolvePeerDNS(queryCtx, conn, req)

	_ = conn.SetWriteDeadline(time.Now().Add(dnsTimeout))
	response := http.Response{
		StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Close: true,
		Header: http.Header{"Content-Type": []string{tailnetDNSMediaType}},
		Body:   io.NopCloser(bytes.NewReader(reply)), ContentLength: int64(len(reply)),
	}
	_ = response.Write(conn)
	return conn, true
}

func (n *tailnetNode) peerCanUseDNS(src netip.AddrPort) bool {
	// Tailscale checks DNS access against its exit grant, independently
	// of whether this peer has permission to access the node's TCP ports.
	internet := netip.IPv4Unspecified()
	if src.Addr().Is6() {
		internet = netip.MustParseAddr("2000::")
	}
	acl := n.sys.Engine.Get().GetFilter()
	return acl != nil && acl.CheckTCP(src.Addr(), internet, 53) == filter.Accept && n.knownPeer(src)
}

func (n *tailnetNode) resolvePeerDNS(ctx context.Context, conn net.Conn, req *http.Request) ([]byte, int) {
	exit, ok := n.gateway.currentExit().(*SingExit)
	if !ok {
		return nil, http.StatusServiceUnavailable
	}
	select {
	case n.gateway.dnsSlots <- struct{}{}:
		defer func() { <-n.gateway.dnsSlots }()
	default:
		return nil, http.StatusServiceUnavailable
	}
	_ = conn.SetReadDeadline(time.Now().Add(dnsTimeout))
	query, err := io.ReadAll(req.Body)
	var message dns.Msg
	if err != nil || len(query) != int(req.ContentLength) || message.Unpack(query) != nil || !validDNSQuery(&message) {
		return nil, http.StatusBadRequest
	}
	nm := n.backend.NetMap()
	if nm == nil || !allowsTailnetDNSName(message.Question[0].Name, nm.DNS.ExitNodeFilteredSet) {
		return nil, http.StatusForbidden
	}
	reply, err := resolveDNS(ctx, exit, exit.dns, &message)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	wire, err := reply.Pack()
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	return wire, http.StatusOK
}

func allowsTailnetDNSName(name string, filtered []string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	for _, rule := range filtered {
		if rule != "" && (name == rule || strings.HasPrefix(rule, ".") && dnsname.HasSuffix(name, rule)) {
			return false
		}
	}
	return true
}

func readTailnetDNSRequest(conn net.Conn, dst netip.AddrPort) (*http.Request, io.Reader) {
	_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	reader := bufio.NewReader(conn)
	defer conn.SetReadDeadline(time.Time{})
	for i := range tailnetDNSPreface {
		got, err := reader.Peek(i + 1)
		if err != nil || got[i] != tailnetDNSPreface[i] {
			return nil, reader
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(dnsTimeout))
	var captured bytes.Buffer
	headers := bufio.NewReader(io.TeeReader(io.LimitReader(reader, 8192), &captured))
	req, err := http.ReadRequest(headers)
	if err != nil || req.URL.RequestURI() != "/dns-query" || req.Host != dst.String() ||
		req.Header.Get("Content-Type") != tailnetDNSMediaType ||
		req.Header.Get("Accept") != tailnetDNSMediaType ||
		!strings.HasPrefix(req.UserAgent(), "tailscaled/") ||
		req.ContentLength < 12 || req.ContentLength > 65535 {
		return nil, io.MultiReader(&captured, reader)
	}
	// http.ReadRequest's body is tied to the header reader's limit. Keep
	// any bytes it already buffered and let the caller enforce the body size.
	req.Body = io.NopCloser(io.LimitReader(io.MultiReader(headers, reader), req.ContentLength))
	return req, nil
}
