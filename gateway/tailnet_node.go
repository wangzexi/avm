//go:build with_tailscale

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sagernet/tailscale/control/controlclient"
	"github.com/sagernet/tailscale/feature/buildfeatures"
	"github.com/sagernet/tailscale/ipn"
	"github.com/sagernet/tailscale/ipn/ipnauth"
	"github.com/sagernet/tailscale/ipn/ipnlocal"
	"github.com/sagernet/tailscale/ipn/store"
	"github.com/sagernet/tailscale/net/tsaddr"
	"github.com/sagernet/tailscale/tailcfg"
	"github.com/sagernet/tailscale/tsd"
	"github.com/sagernet/tailscale/types/logger"
	"github.com/sagernet/tailscale/types/logid"
	"github.com/sagernet/tailscale/types/netmap"
	"github.com/sagernet/tailscale/util/syspolicy/policyclient"
	"github.com/sagernet/tailscale/wgengine"
	"github.com/sagernet/tailscale/wgengine/filter"
)

const tailnetPeerDNSPort = 1

type tailnetNode struct {
	gateway *Gateway
	stack   *tailnetStack
	sys     *tsd.System
	backend *ipnlocal.LocalBackend
	name    string
	desktop tailnetDesktop

	started   time.Time
	watchDone chan struct{}
	failed    atomic.Bool
}

func startTailnet(ctx context.Context, g *Gateway, dir, name string, advertise bool) (_ tailnetRuntimeNode, err error) {
	if buildfeatures.HasPeerAPIServer || buildfeatures.HasPortMapper || buildfeatures.HasC2N ||
		buildfeatures.HasCaptivePortal || buildfeatures.HasUseProxy {
		return nil, errors.New("unsafe Tailscale build options")
	}

	sys := tsd.NewSystem()
	sys.Set(policyclient.Client(policyclient.NoPolicyClient{}))
	state, err := store.NewFileStore(logger.Discard, filepath.Join(dir, tailnetStateName))
	if err != nil {
		sys.Bus.Get().Close()
		return nil, err
	}
	sys.Set(state)
	var node tailnetNode
	node.sys, node.gateway, node.name = sys, g, name
	node.desktop.root = filepath.Dir(dir)

	engine, err := wgengine.NewUserspaceEngine(logger.Discard, wgengine.Config{
		EventBus: sys.Bus.Get(), SetSubsystem: sys.Set, ControlKnobs: sys.ControlKnobs(),
		HealthTracker: sys.HealthTracker.Get(), Metrics: sys.UserMetricsRegistry(),
	})
	if err != nil {
		sys.Bus.Get().Close()
		return nil, err
	}
	sys.Set(engine)
	defer func() {
		if err != nil {
			node.close()
		}
	}()

	tun := sys.Tun.Get()
	node.stack, err = newTailnetStack(ctx, g, tun.InjectOutbound)
	if err != nil {
		return nil, err
	}
	node.stack.serve = node.serve
	node.stack.setExit(advertise)
	sys.Set(node.stack)

	// WireGuard has no peer keys yet. Register the only data-plane consumer
	// before Start can restore keys or contact the control server.
	node.stack.attach(tun)
	// Clients with exit-only grants can request the DNS service. It checks
	// the grant separately and rechecks the normal ACL for guest forwarding.
	tun.PeerAPIPort = func(addr netip.Addr) (uint16, bool) {
		id := node.stack.identity.Load()
		return tailnetPeerDNSPort, id != nil && node.stack.exitContext() != nil && slices.Contains(id.addresses, addr)
	}
	tun.Start()

	node.backend, err = ipnlocal.NewLocalBackend(logger.Discard, logid.PublicID{}, sys, controlclient.LocalBackendStartKeyOSNeutral, nil, false)
	if err != nil {
		return nil, err
	}
	node.backend.SetVarRoot(dir)
	node.backend.SetControlClientGetterForTesting(newTailnetControlClient)
	prefs := ipn.NewPrefs()
	prefs.Hostname, prefs.WantRunning, prefs.CorpDNS = name, true, false
	prefs.AutoUpdate.Check = false
	if advertise {
		prefs.AdvertiseRoutes = tsaddr.ExitRoutes()
	}
	node.started = time.Now()
	if err = node.backend.Start(ipn.Options{UpdatePrefs: prefs}); err != nil {
		return nil, err
	}
	node.watchDone = make(chan struct{})
	go node.watch()
	return &node, nil
}

func (n *tailnetNode) watch() {
	defer close(n.watchDone)
	var loginRequested bool
	n.backend.WatchNotifications(n.stack.ctx, ipn.NotifyInitialState, nil, func(msg *ipn.Notify) bool {
		if msg.ErrMessage != nil {
			n.failed.Store(true)
		}
		if msg.State != nil {
			switch *msg.State {
			case ipn.Running:
				loginRequested = false
				n.failed.Store(false)
			case ipn.NeedsLogin:
				if !loginRequested {
					loginRequested = true
					if err := n.backend.StartLoginInteractive(n.stack.ctx); err != nil {
						n.failed.Store(true)
					}
				}
			}
		}
		return true
	})
}

func (n *tailnetNode) setExit(on bool) error {
	if !on {
		n.stack.setExit(false)
	}
	prefs := &ipn.MaskedPrefs{AdvertiseRoutesSet: true}
	if on {
		prefs.AdvertiseRoutes = tsaddr.ExitRoutes()
	}
	if _, err := n.backend.EditPrefs(prefs); err != nil {
		return err
	}
	n.stack.setExit(on)
	return nil
}

func (n *tailnetNode) logout(ctx context.Context) error {
	n.stack.cancel()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return n.backend.Logout(ctx, ipnauth.Self)
}

func (n *tailnetNode) close() {
	n.setWebDesktop(false)
	if n.stack != nil {
		n.stack.cancel()
	}
	if n.watchDone != nil {
		<-n.watchDone
	}
	if n.backend != nil {
		n.backend.Shutdown()
	} else {
		engine := n.sys.Engine.Get()
		engine.Close()
		<-engine.Done()
	}
	if n.stack != nil {
		n.stack.close()
	}
	_ = n.sys.Dialer.Get().Close()
	n.sys.Bus.Get().Close()
}

func (s *tailnetStack) Start(tsd.LocalBackend) error { return nil }

func (s *tailnetStack) UpdateNetstackIPs(nm *netmap.NetworkMap) {
	id := &tailnetIdentity{}
	if nm != nil {
		for _, prefix := range nm.GetAddresses().All() {
			if prefix.IsSingleIP() && tsaddr.IsTailscaleIP(prefix.Addr()) {
				id.addresses = append(id.addresses, prefix.Addr().Unmap())
			}
		}
		if self := nm.SelfNodeOrZero(); self.Valid() {
			id.approved = tsaddr.ContainsExitRoutes(self.AllowedIPs())
		}
	}
	s.updateIdentity(id)
}

func (n *tailnetNode) status(cfg tailnetSettings) tailnetStatus {
	s := tailnetStatus{Enabled: true, Exit: cfg.Exit, Name: n.name, State: "connecting", WebDesktop: cfg.WebDesktop}
	status := n.backend.StatusWithoutPeers()
	switch status.BackendState {
	case ipn.Running.String():
		s.State = "connected"
		if status.Self != nil && status.Self.DNSName != "" {
			s.Name = strings.SplitN(status.Self.DNSName, ".", 2)[0]
		}
		for _, ip := range status.TailscaleIPs {
			s.IPs = append(s.IPs, ip.String())
		}
		if cfg.WebDesktop {
			if len(s.IPs) > 0 {
				s.WebDesktopURL = webDesktopURL(s.IPs[0])
			}
		}
		id := n.stack.identity.Load()
		s.WaitingApproval = cfg.Exit && (id == nil || !id.approved)
	case ipn.NeedsLogin.String(), ipn.NoState.String():
		s.State = "login_required"
	case ipn.NeedsMachineAuth.String():
		s.State = "device_approval"
	case ipn.Stopped.String():
		s.State = "disconnected"
	}
	if status.AuthURL != "" && (s.State == "connecting" || s.State == "login_required") {
		s.State, s.LoginURL = "login_required", status.AuthURL
	}
	if _, err := hostAddresses(n.stack.host); err != nil {
		s.Error = "host_addresses_unavailable"
	} else if n.failed.Load() || (s.State == "connecting" || s.State == "login_required" && s.LoginURL == "") && time.Since(n.started) > 45*time.Second {
		s.Error = "control_unavailable"
	}
	return s
}

func (n *tailnetNode) serve(ctx context.Context, conn net.Conn, network string, src, dst netip.AddrPort, target tailnetDestination, exit *SingExit) {
	defer conn.Close()
	if ctx.Err() != nil {
		return
	}
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	host := tailnetEgress(n.stack.host)
	ctx = context.WithValue(ctx, tailnetEgressKey{}, host)
	if target == tailnetGuest {
		if network == "tcp" && dst.Port() == webDesktopPort {
			if service := n.webDesktop(); service != nil {
				if n.knownPeer(src) {
					n.serveWebDesktop(ctx, conn, service)
				}
				return
			}
		}
		if network == "tcp" && dst.Port() == tailnetPeerDNSPort {
			guestConn, handled := n.peerDNS(ctx, conn, src, dst)
			if handled {
				return
			}
			acl := n.sys.Engine.Get().GetFilter()
			if acl == nil || acl.CheckTCP(src.Addr(), dst.Addr(), dst.Port()) != filter.Accept || !n.knownPeer(src) {
				return
			}
			conn = guestConn
		}
		// The final call can select only a port on the AVM virtual NIC.
		n.gateway.serveTailnetGuest(ctx, conn, network, dst.Port())
		return
	}
	if host.check(dst.Addr()) != nil {
		return
	}
	n.gateway.serveTailnetExit(ctx, exit, conn, network, src, dst)
}

func (n *tailnetNode) knownPeer(src netip.AddrPort) bool {
	node, _, ok := n.backend.WhoIs("tcp", src)
	return ok && !node.UnsignedPeerAPIOnly()
}

// The fork does not expose a production factory for changing Hostinfo before
// Start. Its exported factory hook lets AVM advertise only the DNS protocol,
// while the upstream PeerAPI server (which opens host sockets) stays omitted.
type tailnetControl struct{ controlclient.Client }

func newTailnetControlClient(opts controlclient.Options) (controlclient.Client, error) {
	c := &tailnetControl{}
	opts.Hostinfo = tailnetDNSHostinfo(opts.Hostinfo)
	opts.Observer = tailnetObserver{Observer: opts.Observer, control: c}
	client, err := controlclient.New(opts)
	if err != nil {
		return nil, err
	}
	c.Client = client
	return c, nil
}

type tailnetObserver struct {
	controlclient.Observer
	control *tailnetControl
}

func (o tailnetObserver) SetControlClientStatus(_ controlclient.Client, status controlclient.Status) {
	o.Observer.SetControlClientStatus(o.control, status)
}

func (c *tailnetControl) SetHostinfo(info *tailcfg.Hostinfo) {
	c.Client.SetHostinfo(tailnetDNSHostinfo(info))
}

func tailnetDNSHostinfo(info *tailcfg.Hostinfo) *tailcfg.Hostinfo {
	result := info.Clone()
	result.Services = nil
	if slices.Contains(info.RoutableIPs, tsaddr.AllIPv4()) && slices.Contains(info.RoutableIPs, tsaddr.AllIPv6()) {
		result.Services = []tailcfg.Service{
			{Proto: tailcfg.PeerAPI4, Port: tailnetPeerDNSPort},
			{Proto: tailcfg.PeerAPI6, Port: tailnetPeerDNSPort},
			{Proto: tailcfg.PeerAPIDNS, Port: 1},
		}
	}
	return result
}
