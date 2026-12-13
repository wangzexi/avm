package main

import (
	"context"
	"net"
	"testing"

	"github.com/miekg/dns"
	"github.com/sagernet/sing-box/dns/transport"
)

func TestChainDiscardsMismatchedDNSReplies(t *testing.T) {
	for name, corrupt := range map[string]func(*dns.Msg){
		"id":      func(reply *dns.Msg) { reply.Id++ },
		"qname":   func(reply *dns.Msg) { reply.Question[0].Name = "other.example." },
		"qtype":   func(reply *dns.Msg) { reply.Question[0].Qtype = dns.TypeAAAA },
		"request": func(reply *dns.Msg) { reply.Response = false },
	} {
		t.Run(name, func(t *testing.T) {
			address := startBackend(t, func(conn net.Conn) {
				query, err := transport.ReadMessage(conn)
				if err == nil {
					reply := new(dns.Msg).SetReply(query)
					corrupt(reply)
					_ = writeDNSMessage(conn, reply)
				}
			})
			exit := &fakeExit{backend: address}
			query := new(dns.Msg).SetQuestion("example.test.", dns.TypeA)
			if _, err := resolveDNS(context.Background(), exit, address, query); err == nil {
				t.Fatal("accepted a mismatched DNS reply")
			}
			if got := exit.dials(); len(got) != 1 {
				t.Fatalf("resolver dials = %v", got)
			}
		})
	}
}
