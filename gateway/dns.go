package main

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/dns/transport"
)

type dnsResolver func(context.Context, *dns.Msg) (*dns.Msg, error)

func validDNSQuery(query *dns.Msg) bool {
	return len(query.Question) == 1 && !query.Response && query.Opcode == dns.OpcodeQuery
}

func (g *Gateway) resolve(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
	exit, epoch := g.exitSnapshot()
	return g.resolveAt(ctx, exit, epoch, query)
}

func (g *Gateway) resolveAt(ctx context.Context, exit Exit, epoch uint64, query *dns.Msg) (*dns.Msg, error) {
	reply, err := resolveDNS(ctx, exit, g.dns, query)
	if g.epoch.Load() != epoch {
		return nil, errors.New("gateway exit changed")
	}
	return reply, err
}

func resolveDNS(ctx context.Context, exit Exit, server string, query *dns.Msg) (*dns.Msg, error) {
	if !validDNSQuery(query) {
		return nil, errors.New("invalid DNS query")
	}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	routed, _ := exit.(*SingExit)
	if routed != nil {
		if err := routed.ctx.Err(); err != nil {
			return nil, err
		}
		defer context.AfterFunc(routed.ctx, cancel)()
		server = routed.dns
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	question := query.Question[0]
	if serviceBinding(question.Qtype) {
		return emptyDNSReply(query), nil
	}
	if tailnetHost(ctx) == nil && strings.EqualFold(question.Name, hostName) {
		reply := emptyDNSReply(query)
		if question.Qtype == dns.TypeA && question.Qclass == dns.ClassINET {
			reply.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.IP(hostIP[:]),
			}}
		}
		return reply, nil
	}

	var reply *dns.Msg
	var err error
	if routed != nil && routed.router != nil {
		ctx = adapter.WithContext(ctx, &adapter.InboundContext{Inbound: guestInbound})
		reply, err = routed.router.Exchange(ctx, query, adapter.DNSQueryOptions{})
	} else {
		reply, err = exchangeChainDNS(ctx, exit, server, query)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if routed != nil && routed.ctx.Err() != nil {
		return nil, routed.ctx.Err()
	}
	if reply == nil {
		return nil, errors.New("DNS upstream returned no response")
	}
	// ANY and other queries can also carry service binding records.
	rejectBinding := func(rr dns.RR) bool { return serviceBinding(rr.Header().Rrtype) }
	reply.Answer = slices.DeleteFunc(reply.Answer, rejectBinding)
	reply.Ns = slices.DeleteFunc(reply.Ns, rejectBinding)
	reply.Extra = slices.DeleteFunc(reply.Extra, rejectBinding)
	return reply, nil
}

func emptyDNSReply(query *dns.Msg) *dns.Msg {
	reply := new(dns.Msg).SetReply(query)
	reply.RecursionAvailable = true
	return reply
}

func serviceBinding(qtype uint16) bool {
	return qtype == dns.TypeHTTPS || qtype == dns.TypeSVCB
}

func exchangeChainDNS(ctx context.Context, exit Exit, server string, query *dns.Msg) (*dns.Msg, error) {
	conn, err := exit.DialContext(ctx, server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err := writeDNSMessage(conn, query); err != nil {
		return nil, err
	}
	reply, err := transport.ReadMessage(conn)
	if err != nil {
		return nil, err
	}
	if !reply.Response || reply.Id != query.Id || reply.Opcode != query.Opcode || len(reply.Question) != 1 ||
		reply.Question[0].Qtype != query.Question[0].Qtype || reply.Question[0].Qclass != query.Question[0].Qclass ||
		!strings.EqualFold(reply.Question[0].Name, query.Question[0].Name) {
		return nil, errors.New("DNS reply does not match the query")
	}
	return reply, nil
}

func writeDNSMessage(conn net.Conn, message *dns.Msg) error {
	wire, err := message.Pack()
	if err != nil {
		return err
	}
	stream := dns.Conn{Conn: conn}
	_, err = stream.Write(wire)
	return err
}

func serveDNSStream(ctx context.Context, conn net.Conn, resolve dnsResolver) {
	for ctx.Err() == nil {
		_ = conn.SetDeadline(time.Now().Add(dnsTimeout))
		query, err := transport.ReadMessage(conn)
		if err != nil {
			return
		}
		reply, err := resolve(ctx, query)
		if err != nil || ctx.Err() != nil {
			return
		}
		if writeDNSMessage(conn, reply) != nil {
			return
		}
	}
}

func (g *Gateway) serveDNSDatagrams(ctx context.Context, conn net.Conn, readSize int, resolve dnsResolver) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	buf := make([]byte, readSize)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(udpIdleTimeout))
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		select {
		case g.dnsSlots <- struct{}{}:
			query := new(dns.Msg)
			if err := query.Unpack(buf[:n]); err != nil {
				<-g.dnsSlots
				continue
			}
			epoch := g.epoch.Load()
			go func() {
				defer func() { <-g.dnsSlots }()
				reply, err := resolve(ctx, query)
				if err == nil && ctx.Err() == nil && g.epoch.Load() == epoch {
					if wire, err := reply.Pack(); err == nil {
						_, _ = conn.Write(wire)
					}
				}
			}()
		default:
		}
	}
}
