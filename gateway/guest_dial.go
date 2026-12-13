package main

import (
	"context"
	"errors"
	"net"

	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
)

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
