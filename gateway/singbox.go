package main

import (
	"context"
	"errors"
	"fmt"
	"net"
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
	lanDNS   dnsResolver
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
		if transport, ok := service.FromContext[adapter.DNSTransportManager](ctx).Transport(lanDNS); ok {
			e.lanDNS = transport.Exchange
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

// Probe checks DNS through chain configurations. Standard policies are
// validated at startup and may deliberately block every query.
func (e *SingExit) Probe(ctx context.Context) error {
	if e.router != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := exchangeChainDNS(ctx, e, e.dns, new(dns.Msg).SetQuestion("example.com.", dns.TypeA))
	return err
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
