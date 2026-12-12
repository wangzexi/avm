// avm-gateway terminates the guest's network. It owns the virtual NIC (a
// datagram socket on stdin), answers DHCP and ARP itself, and sends every
// TCP flow and DNS query through the configured proxy chain. Nothing in this
// process dials the host network except the first hop of that chain.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "check" {
		if err := check(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "avm-gateway:", err)
			os.Exit(1)
		}
		fmt.Println("chain ok")
		return
	}
	if len(os.Args) > 3 && os.Args[1] == "measure" {
		if err := measure(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, "avm-gateway:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "trace" {
		if err := traceCommand(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "avm-gateway:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: avm-gateway <config.json> <guest-mac>   (guest NIC datagram socket on stdin)")
		fmt.Fprintln(os.Stderr, "       avm-gateway check <config.json>          (validate and probe a chain)")
		fmt.Fprintln(os.Stderr, "       avm-gateway measure <config.json> <url>...  (try URLs through its routes)")
		fmt.Fprintln(os.Stderr, "       avm-gateway trace <config.json> <url>       (report which route one URL takes)")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "avm-gateway:", err)
		os.Exit(1)
	}
}

func measure(path string, urls []string) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer exit.Close()
	return json.NewEncoder(os.Stdout).Encode(measureSites(context.Background(), exit, urls))
}

func traceCommand(path, url string) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	exit, err := startTrace(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer exit.Close()
	result, err := trace(context.Background(), exit, url)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

// check validates a configuration and sends one DNS query through its active
// chain, the same probe a live switch must pass.
func check(path string) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	exit, err := StartExit(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer exit.Close()
	return exit.Probe(context.Background())
}

func run(configPath, macText string) error {
	hw, err := net.ParseMAC(macText)
	if err != nil || len(hw) != 6 {
		return fmt.Errorf("bad guest MAC %q", macText)
	}
	var mac [6]byte
	copy(mac[:], hw)
	link, err := net.FileConn(os.Stdin)
	if err != nil {
		return fmt.Errorf("stdin is not a socket: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r := &reloader{path: configPath, ctx: ctx}
	exit, dns := r.initial()
	g, err := NewGateway(link, mac, exit, dns)
	if err != nil {
		return err
	}
	r.gateway = g
	go r.watch()
	go func() {
		<-ctx.Done()
		fmt.Fprintln(os.Stderr, "avm-gateway: exiting on signal")
		g.Close()
		link.Close()
	}()
	err = g.Run()
	fmt.Fprintf(os.Stderr, "avm-gateway: guest link closed (%v), exiting\n", err)
	return err
}

// reloader applies configuration changes while the VM keeps running.
type reloader struct {
	path    string
	ctx     context.Context
	gateway *Gateway
	current *SingExit
	// running is the configuration current was started from.
	running  *Config
	last     string
	status   gatewayStatus
	instance string
	revision uint64
}

func (r *reloader) publish() {
	if r.instance == "" {
		r.instance = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	r.status.Instance, r.status.Revision = r.instance, r.revision
	r.status.Selected = nil
	if r.current != nil {
		r.status.Selected = r.current.selectedRoutes()
	}
	if err := writeStatus(r.path, r.status); err != nil {
		r.log("cannot write status: %v", err)
	}
}

func (r *reloader) log(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "avm-gateway: "+format+"\n", args...)
}

func configPath(path string) string {
	if filepath.Base(path) == "singbox.json" {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return filepath.Join(filepath.Dir(path), "gateway.json")
		}
	}
	return path
}

func fingerprint(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s/%d/%d", path, info.ModTime().UnixNano(), info.Size())
}

// initial starts whatever the file says right now. No file, or an invalid one,
// leaves the guest with a link and no way out.
func (r *reloader) initial() (Exit, string) {
	r.revision++
	path := configPath(r.path)
	r.last = fingerprint(path)
	cfg, hash, err := configSnapshot(path)
	if err != nil {
		r.status = gatewayStatus{State: "blocked", Reason: "no_valid_configuration"}
		r.publish()
		if !os.IsNotExist(err) {
			r.log("%v", err)
		}
		return deadExit{}, "127.0.0.1:53"
	}
	exit, err := StartExit(r.ctx, cfg)
	if err != nil {
		r.log("%v", err)
		r.status = gatewayStatus{State: "blocked", Reason: "configuration_start_failed"}
		r.publish()
		return deadExit{}, cfg.DNS
	}
	r.current, r.running = exit, cfg
	r.status = gatewayStatus{State: "loaded", AppliedHash: hash}
	r.publish()
	return exit, cfg.DNS
}

func (r *reloader) watch() {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-heartbeat.C:
			r.publish()
			continue
		case <-tick.C:
		}
		if now := fingerprint(configPath(r.path)); now != r.last {
			r.last = now
			r.apply()
		}
	}
}

// apply validates and probes the candidate chain first. Only a chain that
// answers a DNS query end to end replaces the running one; otherwise the old
// chain keeps serving and the reason is logged.
func (r *reloader) apply() {
	r.revision++
	cfg, hash, err := configSnapshot(configPath(r.path))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			r.gateway.SwitchExit(deadExit{})
			if r.current != nil {
				r.current.Close()
				r.current, r.running = nil, nil
			}
			r.log("configuration removed; guest network blocked")
			r.status = gatewayStatus{State: "blocked", Reason: "configuration_removed"}
			r.publish()
			return
		}
		r.log("keeping current configuration: %v", err)
		r.status.Reason = "configuration_invalid"
		r.publish()
		return
	}
	// Switching cuts every connection, so a change that leaves the ways out as
	// they are, such as to nodes no route uses, only updates the status.
	if r.current != nil && reflect.DeepEqual(cfg, r.running) {
		r.status = gatewayStatus{State: "loaded", AppliedHash: hash}
		r.publish()
		return
	}
	exit, err := StartExit(r.ctx, cfg)
	if err != nil {
		r.log("keeping current chain: %v", err)
		r.status.Reason = "configuration_start_failed"
		r.publish()
		return
	}
	if err := exit.Probe(r.ctx); err != nil {
		r.log("keeping current chain: probe failed: %v", err)
		r.status.Reason = "configuration_probe_failed"
		r.publish()
		exit.Close()
		return
	}
	r.gateway.SetResolver(cfg.DNS)
	r.gateway.SwitchExit(exit)
	if r.current != nil {
		r.current.Close()
	}
	r.current, r.running = exit, cfg
	r.status = gatewayStatus{State: "loaded", AppliedHash: hash}
	r.publish()
	if cfg.standard != nil {
		r.log("applied sing-box configuration")
	} else {
		r.log("switched to chain %q", cfg.Active)
	}
}
