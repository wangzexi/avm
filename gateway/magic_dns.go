package main

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
)

func (g *Gateway) magicDNSSearchDomain() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.magicDNSSuffix
}

func (g *Gateway) watchMagicDNS(list func() ([]net.Addr, error)) {
	for g.ctx.Err() == nil {
		g.mu.Lock()
		exit, _ := g.exit.(*SingExit)
		changed := g.magicDNSChanged
		g.mu.Unlock()

		if exit == nil || exit.lanDNS == nil {
			select {
			case <-g.ctx.Done():
				return
			case <-changed:
				continue
			}
		}

		ctx, cancel := context.WithCancel(exit.ctx)
		stop := context.AfterFunc(g.ctx, cancel)
		suffix := discoverMagicDNSSuffix(ctx, list, exit.lanDNS)
		stop()
		cancel()

		delay := time.Minute
		if suffix != "" {
			delay = 10 * time.Minute
		}
		g.mu.Lock()
		// 热加载之后，旧线路的应答不能重新启用搜索域。
		if changed == g.magicDNSChanged {
			g.magicDNSSuffix = suffix
		}
		g.mu.Unlock()

		timer := time.NewTimer(delay)
		select {
		case <-g.ctx.Done():
		case <-changed:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func discoverMagicDNSSuffix(ctx context.Context, list func() ([]net.Addr, error), exchange dnsResolver) string {
	if exchange == nil || ctx.Err() != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addresses, err := hostAddresses(list)
	if err != nil {
		return ""
	}
	for _, addr := range addresses {
		if ctx.Err() != nil {
			return ""
		}
		if !tailnetIPv4.Contains(addr) {
			continue
		}
		name, err := dns.ReverseAddr(addr.String())
		if err != nil {
			continue
		}
		query := new(dns.Msg).SetQuestion(name, dns.TypePTR)
		reply, err := exchange(ctx, query)
		if err != nil || reply == nil || !reply.Response || reply.Id != query.Id || reply.Opcode != query.Opcode || reply.Rcode != dns.RcodeSuccess ||
			len(reply.Question) != 1 || reply.Question[0] != query.Question[0] || ctx.Err() != nil {
			continue
		}
		for _, answer := range reply.Answer {
			ptr, ok := answer.(*dns.PTR)
			if !ok || ptr.Hdr.Class != dns.ClassINET || !strings.EqualFold(ptr.Hdr.Name, name) {
				continue
			}
			if suffix := magicDNSSuffixFromPTR(ptr.Ptr); suffix != "" {
				return suffix
			}
		}
	}
	return ""
}

func magicDNSSuffixFromPTR(ptr string) string {
	host, suffix, found := strings.Cut(strings.TrimSuffix(ptr, "."), ".")
	if !found || !validDNSLabel(host) || len(suffix) > 253 {
		return ""
	}
	for label := range strings.SplitSeq(suffix, ".") {
		if !validDNSLabel(label) {
			return ""
		}
	}
	suffix = strings.ToLower(suffix)
	if !strings.HasSuffix(suffix, ".ts.net") {
		return ""
	}
	return suffix
}

func validDNSLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, c := range label {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
