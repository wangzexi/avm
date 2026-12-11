package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/gvisor/pkg/tcpip"
)

func TestLANIsClosedUnlessOptedIn(t *testing.T) {
	start := func(document string) *SingExit {
		t.Helper()
		config, err := ParseConfig([]byte(document))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(config.standard), hostLAN) != strings.Contains(document, `"host"`) {
			t.Fatalf("%s compiled to %s", document, config.standard)
		}
		exit, err := StartExit(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(exit.Close)
		return exit
	}
	closed := start(`{}`)
	alsoClosed := start(`{"avm_lan_route":""}`)
	open := start(`{"avm_lan_route":"host"}`)
	address := func(s string) tcpip.Address { return tcpip.AddrFrom4(netip.MustParseAddr(s).As4()) }
	for _, private := range []string{"10.0.0.8", "172.16.3.4", "192.168.1.1", "100.101.102.103"} {
		if admits(closed, address(private)) || admits(alsoClosed, address(private)) || admits(deadExit{}, address(private)) {
			t.Errorf("%s reachable without the opt-in", private)
		}
		if !admits(open, address(private)) {
			t.Errorf("%s refused despite the opt-in", private)
		}
	}
	for _, never := range []string{"127.0.0.1", "0.0.0.0", "169.254.169.254", "10.77.0.1", "10.77.0.9", "224.0.0.1", "198.18.0.1"} {
		if admits(open, address(never)) {
			t.Errorf("the LAN opt-in opened %s", never)
		}
	}
}

func TestConfigCannotUseLANOutboundItself(t *testing.T) {
	for _, document := range []string{
		`{"outbounds":[{"type":"direct","tag":"avm-host-lan"}]}`,
		`{"avm_lan_route":"missing"}`,
		`{"avm_lan_route":"avm-host-lan"}`,
		`{"avm_lan_route":"avm-host-direct","avm_allow_host_direct":true,"outbounds":[{"type":"direct","tag":"avm-host-direct"}]}`,
		`{"outbounds":[{"type":"socks","tag":"avm-host-lan","server":"192.0.2.1","server_port":1080}]}`,
		`{"avm_lan_route":"host","route":{"final":"avm-host-lan"}}`,
		`{"avm_lan_route":"host","route":{"rules":[{"ip_cidr":["0.0.0.0/0"],"outbound":"avm-host-lan"}]}}`,
		`{"avm_lan_route":"host","dns":{"servers":[{"type":"tcp","tag":"a","server":"192.0.2.53","detour":"avm-host-lan"}]}}`,
	} {
		if _, err := ParseConfig([]byte(document)); err == nil {
			t.Errorf("accepted %s", document)
		}
	}
}

func TestLANCanGoThroughAProxyNode(t *testing.T) {
	proxy := startSocks(t)
	proxy.remap = startBackend(t, echo)
	var node boxObject
	if err := json.Unmarshal(hop(proxy.addr), &node); err != nil {
		t.Fatal(err)
	}
	setField(node, "tag", "office")
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	config, err := ParseConfig([]byte(fmt.Sprintf(`{"outbounds":[%s],"avm_lan_route":"office"}`, raw)))
	if err != nil {
		t.Fatal(err)
	}
	exit, err := StartExit(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exit.Close)
	_, guest := newRig(t, exit)
	conn, err := guest.dialTCP(within(t, 2*time.Second), "192.168.50.7:80")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 4)); err != nil {
		t.Fatalf("a private address did not travel through the node: %v", err)
	}
}
