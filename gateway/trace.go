package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	N "github.com/sagernet/sing/common/network"
)

// traceResult is what the router did with one request, as the router itself
// reports it.
type traceResult struct {
	// Routed is false when the request was refused before any outbound.
	Routed bool `json:"routed"`
	// Rule describes the rule that matched; empty means the final outbound.
	Rule     string `json:"rule"`
	Outbound string `json:"outbound"`
	// Selected is the member an automatic outbound used.
	Selected string `json:"selected,omitempty"`
	// Address is what the name resolved to through the configuration's DNS.
	Address string `json:"address,omitempty"`
	siteResult
}

type routeRecorder struct {
	sync.Mutex
	result traceResult
}

func (r *routeRecorder) record(rule adapter.Rule, outbound adapter.Outbound) {
	r.Lock()
	defer r.Unlock()
	r.result.Routed, r.result.Outbound = true, outbound.Tag()
	if rule != nil {
		r.result.Rule = rule.String()
	}
	if group, ok := outbound.(adapter.OutboundGroup); ok {
		r.result.Selected = group.Now()
	}
}

func (r *routeRecorder) RoutedConnection(_ context.Context, conn net.Conn, _ adapter.InboundContext, rule adapter.Rule, outbound adapter.Outbound) net.Conn {
	r.record(rule, outbound)
	return conn
}

func (r *routeRecorder) RoutedPacketConnection(_ context.Context, conn N.PacketConn, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) N.PacketConn {
	return conn
}

// groupTestTimeout bounds the choice among an automatic group's members;
// stragglerWait is how long the others get once one has answered.
const (
	groupTestTimeout = 5 * time.Second
	stragglerWait    = 700 * time.Millisecond
)

// startTrace runs a configuration for tracing. An automatic group tests its
// members in the background and cannot say which it is using until all have
// answered or timed out, so each becomes a manual one that is set here to the
// fastest member: what is reported is then what is dialled.
func startTrace(ctx context.Context, c *Config) (*SingExit, error) {
	probes := map[string]string{}
	if c.standard != nil {
		var document boxObject
		if err := json.Unmarshal(c.standard, &document); err != nil {
			return nil, err
		}
		outbounds, err := readField[[]boxObject](document, "outbounds")
		if err != nil {
			return nil, err
		}
		for _, outbound := range outbounds {
			if kind, _ := readField[string](outbound, "type"); kind != "urltest" {
				continue
			}
			tag, _ := readField[string](outbound, "tag")
			probes[tag], _ = readField[string](outbound, "url")
			setField(outbound, "type", "selector")
			for _, field := range []string{"url", "interval", "tolerance", "idle_timeout"} {
				delete(outbound, field)
			}
		}
		setField(document, "outbounds", outbounds)
		manual := *c
		if manual.standard, err = json.Marshal(document); err != nil {
			return nil, err
		}
		c = &manual
	}
	exit, err := StartExit(ctx, c)
	if err != nil {
		return nil, err
	}
	var all sync.WaitGroup
	for tag, probe := range probes {
		all.Add(1)
		go func() {
			defer all.Done()
			selectFastest(ctx, exit, tag, probe)
		}()
	}
	all.Wait()
	return exit, nil
}

// selectFastest leaves the first member selected if none answers.
func selectFastest(ctx context.Context, exit *SingExit, tag, probe string) {
	outbound, _ := exit.instance.Outbound().Outbound(tag)
	group, ok := outbound.(interface {
		All() []string
		SelectOutbound(string) bool
	})
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, groupTestTimeout)
	defer cancel()
	type answer struct {
		member string
		delay  uint16
		err    error
	}
	answers := make(chan answer, len(group.All()))
	for _, member := range group.All() {
		dialer, found := exit.instance.Outbound().Outbound(member)
		if !found {
			answers <- answer{err: errors.New("missing")}
			continue
		}
		go func() {
			delay, err := urltest.URLTest(ctx, probe, dialer)
			answers <- answer{member, delay, err}
		}()
	}
	var best *answer
	var enough <-chan time.Time
	for waiting := len(group.All()); waiting > 0; waiting-- {
		select {
		case got := <-answers:
			if got.err == nil && (best == nil || got.delay < best.delay) {
				if best == nil {
					enough = time.After(stragglerWait)
				}
				best = &got
			}
		case <-enough:
			waiting = 1
		case <-ctx.Done():
			waiting = 1
		}
	}
	if best != nil {
		group.SelectOutbound(best.member)
	}
}

// trace sends one request the way the guest would: resolve the name through the
// configuration's DNS, then connect to the address.
func trace(ctx context.Context, exit *SingExit, target string) (traceResult, error) {
	parsed, err := url.Parse(target)
	if err != nil {
		return traceResult{}, err
	}

	recorder := &routeRecorder{}
	exit.instance.Router().AppendTracker(recorder)

	host, port := parsed.Hostname(), parsed.Port()
	if port == "" {
		port = "443"
		if parsed.Scheme == "http" {
			port = "80"
		}
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		address = lookup(ctx, exit, host)
	}
	// A rule that blocks a name refuses its DNS query, so there is no address;
	// routing the name still shows which rule it was.
	destination := host
	if address.IsValid() {
		destination = address.String()
		if !address.Is4() || !admits(exit, tcpip.AddrFrom4(address.As4())) {
			return traceResult{Address: destination}, nil
		}
	}
	site := measureThrough(ctx, exit, net.JoinHostPort(destination, port), target)

	recorder.Lock()
	defer recorder.Unlock()
	result := recorder.result
	result.siteResult = site
	result.Body = ""
	if address.IsValid() {
		result.Address = address.String()
	}
	return result, nil
}

// lookup returns the zero address when the name does not resolve.
func lookup(ctx context.Context, exit *SingExit, host string) netip.Addr {
	var query dns.Msg
	query.SetQuestion(dns.Fqdn(host), dns.TypeA)
	packed, err := query.Pack()
	if err != nil {
		return netip.Addr{}
	}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	reply, err := exit.resolve(ctx, packed)
	var message dns.Msg
	if err != nil || message.Unpack(reply) != nil {
		return netip.Addr{}
	}
	for _, record := range message.Answer {
		if a, ok := record.(*dns.A); ok {
			if address, ok := netip.AddrFromSlice(a.A.To4()); ok {
				return address
			}
		}
	}
	return netip.Addr{}
}
