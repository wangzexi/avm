package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
)

// Config is the gateway's own file. Hops are plain sing-box outbound objects;
// everything that decides routing (tags, detours, route, dns) is generated
// here, so a configuration cannot introduce a path that bypasses the chain.
type Config struct {
	standard []byte
	// lan is set when the configuration routes private addresses somewhere.
	lan    bool
	DNS    string                       `json:"dns"`
	Active string                       `json:"active"`
	Chains map[string][]json.RawMessage `json:"chains"`
}

var chainName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

var allowedTypes = map[string]bool{
	"socks": true, "http": true, "shadowsocks": true, "vmess": true,
	"vless": true, "anytls": true, "trojan": true, "hysteria2": true, "tuic": true,
}

// Fields that would let a hop dial around the chain, pick a host interface,
// or resolve names through the host.
var forbiddenFields = []string{
	"tag", "detour", "bind_interface", "inet4_bind_address", "inet6_bind_address",
	"bind_address_no_port", "protect_path", "routing_mark", "netns",
	"domain_resolver", "domain_strategy", "network_strategy", "network_type",
	"fallback_network_type", "fallback_delay",
}

const maxHops = 4

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseConfig(data)
}

func ParseConfig(data []byte) (*Config, error) {
	var doc boxObject
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, errors.New("config must be a JSON object")
	}
	if _, legacy := doc["chains"]; !legacy {
		// Read before standardConfig, which strips AVM's own fields.
		lanRoute, err := readField[string](doc, "avm_lan_route")
		if err != nil {
			return nil, err
		}
		standard, err := standardConfig(doc)
		if err != nil {
			return nil, err
		}
		return &Config{standard: standard, lan: lanRoute != "", DNS: "127.0.0.1:53"}, nil
	}
	var c Config
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func ipLiteralHost(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" {
		return fmt.Errorf("%q is not host:port", address)
	}
	if _, err := netip.ParseAddr(host); err != nil {
		return fmt.Errorf("%q must use an IP address, not a name", address)
	}
	return nil
}

func (c *Config) Validate() error {
	if err := ipLiteralHost(c.DNS); err != nil {
		return fmt.Errorf("config dns: %w", err)
	}
	if len(c.Chains) == 0 {
		return errors.New("config: no chains")
	}
	if _, ok := c.Chains[c.Active]; !ok {
		return fmt.Errorf("config: active chain %q does not exist", c.Active)
	}
	for name, hops := range c.Chains {
		if !chainName.MatchString(name) {
			return fmt.Errorf("config: bad chain name %q", name)
		}
		if len(hops) == 0 || len(hops) > maxHops {
			return fmt.Errorf("config: chain %q needs 1 to %d hops", name, maxHops)
		}
		for i, raw := range hops {
			if _, err := parseHop(raw); err != nil {
				return fmt.Errorf("config: chain %q hop %d: %w", name, i+1, err)
			}
		}
	}
	return nil
}

func parseHop(raw json.RawMessage) (map[string]any, error) {
	var hop map[string]any
	if err := json.Unmarshal(raw, &hop); err != nil {
		return nil, err
	}
	kind, _ := hop["type"].(string)
	if !allowedTypes[kind] {
		return nil, fmt.Errorf("outbound type %q is not allowed", kind)
	}
	for _, field := range forbiddenFields {
		if _, ok := hop[field]; ok {
			return nil, fmt.Errorf("field %q is not allowed", field)
		}
	}
	server, _ := hop["server"].(string)
	port, _ := hop["server_port"].(float64)
	if server == "" || port < 1 || port > 65535 {
		return nil, errors.New("server and server_port are required")
	}
	if _, err := netip.ParseAddr(server); err != nil {
		return nil, fmt.Errorf("server %q must be an IP address, not a name", server)
	}
	return hop, nil
}

// boxOptions renders the sing-box document. Hop i is dialed through hop i-1;
// the last hop of the active chain is tagged "exit". There is no route, no dns
// section, no inbound, and no outbound other than the hops.
func (c *Config) boxOptions() ([]byte, error) {
	hops := c.Chains[c.Active]
	outbounds := make([]map[string]any, 0, len(hops))
	for i, raw := range hops {
		hop, err := parseHop(raw)
		if err != nil {
			return nil, err
		}
		hop["tag"] = fmt.Sprintf("hop%d", i)
		if i == len(hops)-1 {
			hop["tag"] = "exit"
		}
		if i > 0 {
			hop["detour"] = fmt.Sprintf("hop%d", i-1)
		}
		outbounds = append(outbounds, hop)
	}
	return json.Marshal(map[string]any{
		"log":       map[string]any{"level": "error"},
		"outbounds": outbounds,
	})
}
