package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"github.com/miekg/dns"
	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/service"
)

// SingExit is one running routing policy or legacy proxy chain.
type SingExit struct {
	instance *box.Box
	ctx      context.Context
	cancel   context.CancelFunc
	dns      string
	router   adapter.DNSRouter
	// lan is set when the configuration routes private addresses somewhere.
	lan bool
}

func StartExit(parent context.Context, c *Config) (*SingExit, error) {
	document := c.standard
	if document == nil {
		var err error
		document, err = c.boxOptions()
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(service.ContextWithDefaultRegistry(gatewayBoxContext(parent)))
	history := urltest.NewHistoryStorage()
	ctx = service.ContextWithPtr(ctx, history)
	var options option.Options
	if err := json.UnmarshalContext(ctx, document, &options); err != nil {
		cancel()
		return nil, fmt.Errorf("sing-box options: %w", err)
	}
	instance, err := box.New(box.Options{Context: ctx, Options: options})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("sing-box: %w", err)
	}
	if err := instance.Start(); err != nil {
		cancel()
		_ = instance.Close()
		return nil, fmt.Errorf("sing-box start: %w", err)
	}
	e := &SingExit{instance: instance, ctx: ctx, cancel: cancel, dns: c.DNS, lan: c.lan}
	if c.standard != nil {
		e.router = service.FromContext[adapter.DNSRouter](ctx)
		if e.router == nil || len(instance.Inbound().Inbounds()) != 0 {
			e.Close()
			return nil, errors.New("sing-box gateway integration unavailable")
		}
		return e, nil
	}
	if err := e.audit(len(c.Chains[c.Active])); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// audit refuses an instance that holds anything beyond the configured hops:
// a listener, or a direct/block outbound that sing-box adds on its own.
func (e *SingExit) audit(hops int) error {
	if n := len(e.instance.Inbound().Inbounds()); n != 0 {
		return fmt.Errorf("sing-box opened %d inbounds", n)
	}
	outbounds := e.instance.Outbound().Outbounds()
	for _, o := range outbounds {
		switch o.Type() {
		case "direct", "block", "dns", "selector", "urltest":
			return fmt.Errorf("sing-box holds a %q outbound", o.Type())
		}
	}
	if len(outbounds) != hops {
		return fmt.Errorf("sing-box holds %d outbounds, want %d", len(outbounds), hops)
	}
	return nil
}

func (e *SingExit) DialContext(ctx context.Context, address string) (net.Conn, error) {
	return e.dialChain(ctx, "tcp", M.ParseSocksaddr(address))
}

func (e *SingExit) dialChain(ctx context.Context, network string, address M.Socksaddr) (net.Conn, error) {
	if err := e.ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	out, ok := e.instance.Outbound().Outbound("exit")
	if !ok {
		return nil, errors.New("exit outbound missing")
	}
	return out.DialContext(ctx, network, address)
}

func (e *SingExit) selectedRoutes() map[string]string {
	result := map[string]string{}
	for _, outbound := range e.instance.Outbound().Outbounds() {
		if group, ok := outbound.(adapter.OutboundGroup); ok {
			result[outbound.Tag()] = group.Now()
		}
	}
	return result
}

func (e *SingExit) resolve(ctx context.Context, query []byte) ([]byte, error) {
	return resolveDNS(ctx, e, e.dns, query)
}

func resolveDNS(ctx context.Context, exit Exit, server string, query []byte) ([]byte, error) {
	routed, _ := exit.(*SingExit)
	if routed != nil {
		if err := routed.ctx.Err(); err != nil {
			return nil, err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(routed.ctx, cancel)()
	}
	var message dns.Msg
	if err := message.Unpack(query); err != nil {
		return nil, err
	}
	if len(message.Question) != 1 || message.Response || message.Opcode != dns.OpcodeQuery {
		return nil, errors.New("invalid DNS query")
	}
	if serviceBinding(message.Question[0].Qtype) {
		reply := new(dns.Msg).SetReply(&message)
		reply.RecursionAvailable = true
		return reply.Pack()
	}
	_, tailnet := ctx.Value(tailnetEgressKey{}).(tailnetEgress)
	if !tailnet {
		if reply, ok := answerHost(query); ok {
			return reply, nil
		}
	}
	var (
		reply *dns.Msg
		err   error
	)
	if routed != nil && routed.router != nil {
		ctx = adapter.WithContext(ctx, &adapter.InboundContext{Inbound: guestInbound})
		reply, err = routed.router.Exchange(ctx, &message, adapter.DNSQueryOptions{})
		if err != nil {
			return nil, err
		}
	} else {
		wire, err := resolveThroughChain(ctx, exit, server, query)
		if err != nil {
			return nil, err
		}
		reply = new(dns.Msg)
		if err := reply.Unpack(wire); err != nil {
			return nil, err
		}
	}
	if reply == nil {
		return nil, errors.New("DNS upstream returned no response")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if routed != nil && routed.ctx.Err() != nil {
		return nil, routed.ctx.Err()
	}
	// ANY and other queries can also carry service binding records.
	rejectBinding := func(rr dns.RR) bool { return serviceBinding(rr.Header().Rrtype) }
	reply.Answer = slices.DeleteFunc(reply.Answer, rejectBinding)
	reply.Ns = slices.DeleteFunc(reply.Ns, rejectBinding)
	reply.Extra = slices.DeleteFunc(reply.Extra, rejectBinding)
	return reply.Pack()
}

func serviceBinding(qtype uint16) bool {
	return qtype == dns.TypeHTTPS || qtype == dns.TypeSVCB
}

func serveDNSStream(ctx context.Context, conn net.Conn, resolve func(context.Context, []byte) ([]byte, error)) {
	var size [2]byte
	for {
		_ = conn.SetDeadline(time.Now().Add(dnsTimeout))
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		queryCtx, cancel := context.WithTimeout(ctx, dnsTimeout)
		reply, err := resolve(queryCtx, query)
		cancel()
		if err != nil || len(reply) > 65535 {
			return
		}
		binary.BigEndian.PutUint16(size[:], uint16(len(reply)))
		if _, err := conn.Write(append(size[:], reply...)); err != nil {
			return
		}
	}
}

// Probe checks DNS through chain configurations. Standard policies are
// validated at startup and may deliberately block every query.
func (e *SingExit) Probe(ctx context.Context) error {
	if e.router != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := e.DialContext(ctx, e.dns)
	if err != nil {
		return fmt.Errorf("dial dns through chain: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	query := []byte{0xa5, 0x5a, 0x01, 0, 0, 1, 0, 0, 0, 0, 0, 0,
		7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1}
	msg := make([]byte, 2, 2+len(query))
	binary.BigEndian.PutUint16(msg, uint16(len(query)))
	if _, err := conn.Write(append(msg, query...)); err != nil {
		return fmt.Errorf("send dns query: %w", err)
	}
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return fmt.Errorf("read dns reply: %w", err)
	}
	reply := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("read dns reply: %w", err)
	}
	if len(reply) < 12 || reply[0] != 0xa5 || reply[1] != 0x5a || reply[2]&0x80 == 0 {
		return errors.New("dns reply does not match the query")
	}
	return nil
}

func (e *SingExit) Close() {
	e.cancel()
	_ = e.instance.Close()
}

// deadExit is used while no valid configuration exists. The guest keeps its
// link and lease, and every connection times out.
type deadExit struct{}

func (deadExit) DialContext(context.Context, string) (net.Conn, error) {
	return nil, errors.New("no proxy configuration")
}
