package main

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
)

// Inside the guest the name "host" is the Mac running it, like the host
// address in WSL. TCP to hostIP is relayed to the host's loopback interface and
// nowhere else; LAN and tailnet addresses need the separate LAN opt-in. It does
// not depend on the proxy chain.
const hostName = "host."

var hostIP = [4]byte{10, 77, 0, 254}

func isHost(address tcpip.Address) bool { return address.As4() == hostIP }

// dialHost connects to a port on the host's loopback interface. Servers there
// listen on either family, so both are tried.
func dialHost(ctx context.Context, port uint16) (net.Conn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err == nil {
		return conn, nil
	}
	return dialer.DialContext(ctx, "tcp6", net.JoinHostPort("::1", strconv.Itoa(int(port))))
}

// answerHost replies to a query for the host name, so that it never reaches an
// upstream resolver. ok is false for every other name.
func answerHost(query []byte) (reply []byte, ok bool) {
	var message dns.Msg
	if message.Unpack(query) != nil || len(message.Question) != 1 || !strings.EqualFold(message.Question[0].Name, hostName) {
		return nil, false
	}
	var response dns.Msg
	response.SetReply(&message)
	response.RecursionAvailable = true
	if question := message.Question[0]; question.Qtype == dns.TypeA && question.Qclass == dns.ClassINET {
		response.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.IP(hostIP[:]),
		}}
	}
	reply, err := response.Pack()
	return reply, err == nil
}
