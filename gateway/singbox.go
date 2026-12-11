package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/miekg/dns"
	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/service"
)

// SingExit is a running sing-box instance whose only reachable outbound is the
// tail of the active chain.
type SingExit struct {
	instance *box.Box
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
	ctx, cancel := context.WithCancel(service.ContextWithDefaultRegistry(include.Context(parent)))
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
	e := &SingExit{instance: instance, cancel: cancel, dns: c.DNS, lan: c.lan}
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
	out, ok := e.instance.Outbound().Outbound("exit")
	if !ok {
		return nil, errors.New("exit outbound missing")
	}
	return out.DialContext(ctx, "tcp", M.ParseSocksaddr(address))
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

func (e *SingExit) route(ctx context.Context, conn net.Conn, source, target string) {
	e.instance.Router().RouteConnectionEx(ctx, conn, adapter.InboundContext{
		Inbound:     guestInbound,
		Source:      M.ParseSocksaddr(source),
		Destination: M.ParseSocksaddr(target),
	}, func(error) { _ = conn.Close() })
}

func (e *SingExit) resolve(ctx context.Context, query []byte) ([]byte, error) {
	if reply, ok := answerHost(query); ok {
		return reply, nil
	}
	var message dns.Msg
	if err := message.Unpack(query); err != nil {
		return nil, err
	}
	ctx = adapter.WithContext(ctx, &adapter.InboundContext{Inbound: guestInbound})
	reply, err := e.router.Exchange(ctx, &message, adapter.DNSQueryOptions{})
	if err != nil {
		return nil, err
	}
	return reply.Pack()
}

func (e *SingExit) serveDNS(ctx context.Context, conn net.Conn) {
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
		reply, err := e.resolve(queryCtx, query)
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

// Probe sends one DNS query through the whole chain and checks that the answer
// matches. It is what makes a switch safe: a chain that cannot do this is
// never made active.
func (e *SingExit) Probe(ctx context.Context) error {
	// A valid policy may deliberately reject every query. Startup validates
	// standard policies without assuming example.com must be reachable.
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
