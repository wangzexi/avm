package plan

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func decodeSubscription(value string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(strings.TrimRight(strings.Join(strings.Fields(value), ""), "=")); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("不是有效的 Base64 订阅")
}

func ParseSubscription(ctx context.Context, content string, resolve func(context.Context, string) (string, error)) ([]Node, int) {
	if !strings.Contains(content, "://") {
		if decoded, err := decodeSubscription(content); err == nil {
			content = string(decoded)
		}
	}
	var nodes []Node
	skipped := 0
	addresses := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(nodes) >= 150 || ctx.Err() != nil {
			skipped++
			continue
		}
		node, hostname, err := parseNode(line)
		if err != nil {
			skipped++
			continue
		}
		ip, done := addresses[hostname]
		if !done {
			ip, _ = resolve(ctx, hostname)
			addresses[hostname] = ip
		}
		if ip == "" {
			skipped++
			continue
		}
		node.Dial["server"] = ip
		nodes = append(nodes, node)
	}
	return nodes, skipped
}

func Resolve(ctx context.Context, hostname string) (string, error) {
	if ip, err := netip.ParseAddr(hostname); err == nil && ip.Zone() == "" {
		return ip.String(), nil
	}
	lookup, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	ips, err := net.DefaultResolver.LookupNetIP(lookup, "ip4", hostname)
	if err != nil {
		return "", err
	}
	for _, ip := range ips {
		if ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() {
			return ip.String(), nil
		}
	}
	return "", errors.New("节点没有可用的 IPv4 地址")
}

func parseNode(line string) (Node, string, error) {
	u, err := url.Parse(line)
	bad := errors.New("不支持的订阅节点")
	if err != nil || u.User == nil || u.Hostname() == "" {
		return Node{}, "", bad
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return Node{}, "", bad
	}
	q := u.Query()
	transport := q.Get("type")
	if transport != "" && transport != "tcp" && transport != "ws" {
		return Node{}, "", bad
	}
	kind := u.Scheme
	user := u.User.Username()
	if user == "" {
		return Node{}, "", bad
	}
	// 网关只有这两种协议能走 WebSocket，写给别的协议会让整份配置被拒绝。
	if transport == "ws" && kind != "vless" && kind != "trojan" {
		return Node{}, "", bad
	}
	o := map[string]any{"type": kind, "server_port": port}
	switch kind {
	case "vless":
		if enc := q.Get("encryption"); enc != "" && enc != "none" {
			return Node{}, "", bad
		}
		o["uuid"] = user
		if flow := q.Get("flow"); flow != "" {
			o["flow"] = flow
		}
	case "anytls", "trojan":
		o["password"] = user
	case "ss":
		method, password := user, ""
		if v, ok := u.User.Password(); ok {
			password = v
		} else if decoded, e := decodeSubscription(user); e == nil {
			method, password, _ = strings.Cut(string(decoded), ":")
		}
		if method == "" || password == "" || q.Get("plugin") != "" {
			return Node{}, "", bad
		}
		kind = "shadowsocks"
		o["type"], o["method"], o["password"] = kind, method, password
	default:
		return Node{}, "", bad
	}
	security := q.Get("security")
	if security != "" && security != "none" && security != "tls" && security != "reality" {
		return Node{}, "", bad
	}
	if (kind == "anytls" || kind == "trojan") || security == "tls" || security == "reality" {
		serverName := q.Get("sni")
		if serverName == "" {
			serverName = u.Hostname()
		}
		tls := map[string]any{"enabled": true, "server_name": serverName}
		if fp := q.Get("fp"); fp != "" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if security == "reality" {
			if q.Get("pbk") == "" {
				return Node{}, "", bad
			}
			tls["reality"] = map[string]any{"enabled": true, "public_key": q.Get("pbk"), "short_id": q.Get("sid")}
		}
		o["tls"] = tls
	}
	if transport == "ws" {
		ws := map[string]any{"type": "ws", "path": q.Get("path")}
		if ws["path"] == "" {
			ws["path"] = "/"
		}
		if host := q.Get("host"); host != "" {
			ws["headers"] = map[string]any{"Host": host}
		}
		o["transport"] = ws
	}
	name := strings.TrimSpace(u.Fragment)
	if name == "" || len(name) > 120 {
		name = strings.ToUpper(kind) + " 节点"
	}
	return Node{Name: name, Kind: kind, Dial: o}, u.Hostname(), nil
}
