package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// patience is how long a connection that should work may take. Build machines
// running the race detector are slow.
const patience = 15 * time.Second

func TestStandardConfigRejectsUnsafePaths(t *testing.T) {
	for _, document := range []string{
		`{"inbounds":[{"type":"tun"}]}`,
		`{"outbounds":[{"type":"direct","tag":"bypass"}]}`,
		`{"outbounds":[{"type":"selector","tag":"a","outbounds":["a"]}]}`,
		`{"outbounds":[{"type":"selector","tag":"a","outbounds":["missing"]}]}`,
		`{"outbounds":[{"type":"socks","tag":"a","server":"example.org","server_port":1080}]}`,
		`{"outbounds":[{"type":"socks","tag":"a","server":"192.0.2.1","server_port":1080,"domain_resolver":"local"}]}`,
		`{"route":{"rules":[{"action":"bypass"}]}}`,
		`{"route":{"final":"direct"}}`,
		`{"route":{"rules":[{"type":"logical","mode":"or","rules":[{"Rule_Set":"avm-geosite-ai"}],"outbound":"avm-block"}]}}`,
		`{"dns":{"servers":[{"type":"local","tag":"local","detour":"avm-block"}]}}`,
		`{"dns":{"servers":[{"type":"tcp","tag":"a","server":"192.0.2.53"}]}}`,
		`{"dns":{"rules":[{"domain_suffix":"example.com","ip_cidr":"203.0.113.0/24","server":"avm-dns"}]}}`,
		`{"dns":{"rules":[{"type":"logical","mode":"and","rules":[{"domain_suffix":"example.com"},{"ip_is_private":true}],"server":"avm-dns"}]}}`,
		`{"dns":{"rules":[{"rule_set":"avm-geoip-cn","server":"avm-dns"}]}}`,
	} {
		if _, err := ParseConfig([]byte(document)); err == nil {
			t.Errorf("accepted %s", document)
		}
	}
}

func TestStandardConfigPreservesDNSOptions(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"dns":{"reverse_mapping":false,"disable_cache":false,"optimistic":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ DNS boxObject }
	if err := json.Unmarshal(cfg.standard, &doc); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{"reverse_mapping": "false", "disable_cache": "false", "optimistic": "true"} {
		if got := string(doc.DNS[field]); got != want {
			t.Errorf("dns.%s = %q, want %s", field, got, want)
		}
	}
}

func TestStandardGatewayRoutingAndDNS(t *testing.T) {
	target := startBackend(t, echo)
	dnsBackendAddr := startBackend(t, dnsBackend)
	dnsHost, dnsPort, _ := net.SplitHostPort(dnsBackendAddr)
	traffic, names := startSocks(t), startSocks(t)
	traffic.remap = target
	outbound := func(s *socksServer, tag string) string {
		var fields boxObject
		if err := json.Unmarshal(hop(s.addr), &fields); err != nil {
			t.Fatal(err)
		}
		setField(fields, "tag", tag)
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	doc := fmt.Sprintf(`{
		"outbounds":[%s,%s,{"type":"selector","tag":"sites","outbounds":["traffic"]}],
		"route":{"rules":[{"domain_suffix":"example.com","outbound":"avm-block"},
			{"ip_cidr":["203.0.113.9/32"],"action":"route","outbound":"sites"}]},
		"dns":{"servers":[{"type":"tcp","tag":"remote","server":%q,"server_port":%s,"detour":"names"}],
		       "rules":[{"domain_suffix":["example.com"],"action":"route","server":"remote"}],"final":"remote"}
	}`, outbound(traffic, "traffic"), outbound(names, "names"), dnsHost, dnsPort)
	config, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	gateway, guest := newRig(t, exit)
	checkConnection := func(addr string, wantEcho bool) {
		t.Helper()
		conn, err := guest.dialTCP(within(t, patience), addr)
		if err == nil {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(patience))
			if _, err = conn.Write([]byte("ping")); err == nil {
				_, err = io.ReadFull(conn, make([]byte, 4))
			}
		}
		if (err == nil) != wantEcho {
			t.Fatalf("%s echo = %v, want %v", addr, err, wantEcho)
		}
	}
	checkConnection("203.0.113.9:80", true)
	checkConnection("203.0.113.9:22", true)
	checkConnection("203.0.113.8:80", false)
	if got := traffic.seen(); len(got) != 2 || got[0] != "203.0.113.9:80" || got[1] != "203.0.113.9:22" {
		t.Fatalf("traffic proxy saw %v", got)
	}
	query := new(dns.Msg)
	query.SetQuestion("example.com.", dns.TypeA)
	wire, err := query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	result, err := gateway.resolve(wire)
	if err != nil {
		t.Fatal(err)
	}
	reply := new(dns.Msg)
	if err := reply.Unpack(result); err != nil || !reply.Response || reply.Id != query.Id {
		t.Fatalf("DNS reply = %v, %v", reply, err)
	}
	conn, err := guest.dialTCP(within(t, patience), "203.0.113.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(patience))
	query.SetQuestion("second.example.com.", dns.TypeA)
	wire, err = query.Pack()
	if err != nil {
		t.Fatal(err)
	}
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(wire)))
	if _, err := conn.Write(append(size[:], wire...)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		t.Fatal(err)
	}
	wire = make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(conn, wire); err != nil {
		t.Fatal(err)
	}
	if err := reply.Unpack(wire); err != nil || !reply.Response || reply.Id != query.Id {
		t.Fatalf("TCP DNS reply = %v, %v", reply, err)
	}
	if got := names.seen(); len(got) != 2 || !strings.HasSuffix(got[0], ":"+dnsPort) || got[0] != got[1] {
		t.Fatalf("DNS proxy saw %v", got)
	}
	traffic.listener.Close()
	checkConnection("203.0.113.9:80", false)
}

func TestEmptyStandardConfigStartsBlocked(t *testing.T) {
	config, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	exit.Close()
}

func TestHostDirectRequiresOptInAndRejectsPrivateTargets(t *testing.T) {
	for _, text := range []string{
		`{"outbounds":[{"type":"direct","tag":"avm-host-direct"}]}`,
		`{"avm_allow_host_direct":true,"outbounds":[{"type":"direct","tag":"avm-host-direct"},{"type":"urltest","tag":"unsafe","outbounds":["avm-host-direct"]}]}`,
		`{"avm_allow_host_direct":true,"outbounds":[{"type":"direct","tag":"avm-host-direct"},{"type":"socks","tag":"unsafe","server":"192.0.2.1","server_port":1080,"detour":"avm-host-direct"}]}`,
		`{"avm_allow_host_direct":true,"outbounds":[{"type":"direct","tag":"avm-host-direct"}],"dns":{"servers":[{"type":"https","tag":"unsafe","server":"100.100.100.100","detour":"avm-host-direct"}]}}`,
	} {
		if _, err := ParseConfig([]byte(text)); err == nil {
			t.Fatalf("accepted unauthorized direct path: %s", text)
		}
	}
	target := startBackend(t, echo)
	config, err := ParseConfig([]byte(`{
		"avm_allow_host_direct":true,
		"outbounds":[{"type":"direct","tag":"avm-host-direct"}],
		"route":{"final":"avm-host-direct"},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}],
			"final":"off","rules":[{"domain_suffix":["example.test"],"action":"reject"}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	_, guest := newRig(t, exit)
	conn, err := guest.dialTCP(within(t, 2*time.Second), target)
	if err == nil {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err = conn.Write([]byte("test")); err == nil {
			_, err = io.ReadFull(conn, make([]byte, 4))
		}
	}
	if err == nil {
		t.Fatal("guest reached a host loopback service via direct")
	}
}

func TestMatchedRuleDoesNotFallBackToDefaultExit(t *testing.T) {
	target := startBackend(t, echo)
	claude, ordinary := startSocks(t), startSocks(t)
	claude.remap, ordinary.remap = target, target
	if err := claude.listener.Close(); err != nil {
		t.Fatal(err)
	}
	config, err := ParseConfig([]byte(fmt.Sprintf(`{
		"outbounds":[%s,%s],
		"route":{"rules":[{"action":"sniff","sniffer":["http"]},
			{"domain_suffix":["anthropic.example"],"outbound":"claude"}],"final":"ordinary"},
		"dns":{"servers":[{"type":"tcp","tag":"off","server":"192.0.2.53","detour":"avm-block"}]}
	}`, planTestSOCKS(t, claude.addr, "claude"), planTestSOCKS(t, ordinary.addr, "ordinary"))))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	_, guest := newRig(t, exit)
	probe := func(addr, payload string) bool {
		conn, err := guest.dialTCP(within(t, patience), addr)
		if err != nil {
			return false
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(patience))
		if _, err = io.WriteString(conn, payload); err != nil {
			return false
		}
		_, err = io.ReadFull(conn, make([]byte, 4))
		return err == nil
	}
	if probe("203.0.113.9:80", "GET / HTTP/1.1\r\nHost: api.anthropic.example\r\n\r\n") {
		t.Fatal("Claude request escaped through another route")
	}
	if !probe("203.0.113.9:80", "GET / HTTP/1.1\r\nHost: example.org\r\n\r\n") ||
		!probe("203.0.113.9:22", "plain TCP payload") {
		t.Fatal("default exit did not carry unrelated HTTP and IP-only TCP")
	}
	if got := ordinary.seen(); len(got) != 2 {
		t.Fatalf("default exit should see only unrelated requests: %v", got)
	}
}

func planTestSOCKS(t *testing.T, address, tag string) string {
	t.Helper()
	var fields boxObject
	if err := json.Unmarshal(hop(address), &fields); err != nil {
		t.Fatal(err)
	}
	setField(fields, "tag", tag)
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStatusNamesTheMemberOfEachGroup(t *testing.T) {
	a, b := startSocks(t), startSocks(t)
	a.listener.Close()
	b.listener.Close()
	config, err := ParseConfig([]byte(fmt.Sprintf(`{
		"outbounds":[%s,%s,
			{"type":"urltest","tag":"plan-auto-other","outbounds":["a","b"],"url":"http://127.0.0.1/"}],
		"route":{"final":"plan-auto-other"}
	}`, planTestSOCKS(t, a.addr, "a"), planTestSOCKS(t, b.addr, "b"))))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	// The member stays empty until a measurement succeeds; none can here.
	if _, listed := exit.selectedRoutes()["plan-auto-other"]; !listed {
		t.Fatalf("groups: %v", exit.selectedRoutes())
	}
}
