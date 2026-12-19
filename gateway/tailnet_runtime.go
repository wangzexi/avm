package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	tailnetDirName   = "tailnet"
	tailnetStateName = "tailscaled.state"
)

type tailnetRuntimeNode interface {
	setExit(bool) error
	setWebDesktop(bool)
	logout(context.Context) error
	close()
	status(tailnetSettings) tailnetStatus
}

type tailnetRuntime struct {
	root  string
	start func(context.Context, string, string, bool) (tailnetRuntimeNode, error)
	node  tailnetRuntimeNode
	exit  bool
}

func watchTailnet(ctx context.Context, root string, mac [6]byte, g *Gateway) {
	name := fmt.Sprintf("avm-%x", mac[2:])
	r := tailnetRuntime{root: root, start: func(ctx context.Context, dir, hostname string, exit bool) (tailnetRuntimeNode, error) {
		return startTailnet(ctx, g, dir, hostname, exit)
	}}
	defer r.stop()
	defer os.Remove(filepath.Join(root, "tailnet-status.json"))
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		status := r.step(ctx, name)
		if err := writeTailnetStatus(root, status); err != nil {
			logf("cannot publish Tailscale status")
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (r *tailnetRuntime) stop() {
	if r.node != nil {
		r.node.close()
		r.node = nil
	}
}

func (r *tailnetRuntime) step(ctx context.Context, name string) tailnetStatus {
	cfg, err := readTailnetSettings(r.root)
	status := tailnetStatus{Enabled: cfg.Enabled, Exit: cfg.Exit, Name: name, State: "disabled", WebDesktop: cfg.WebDesktop}
	if err != nil {
		r.stop()
		status.Enabled, status.Exit = false, true
		status.Error = "settings_unreadable"
		return status
	}
	if cfg.Logout != "" {
		status.Error = r.applyLogout(ctx, cfg.Logout)
		if status.Error == "logout_failed" {
			return status
		}
	}
	if !cfg.Enabled {
		r.stop()
		return status
	}
	if r.node == nil {
		dir, err := privateTailnetDir(r.root)
		if err != nil {
			status.State, status.Error = "disconnected", "state_unavailable"
			return status
		}
		r.node, err = r.start(ctx, dir, name, cfg.Exit)
		if err != nil {
			status.State, status.Error = "disconnected", "start_failed"
			return status
		}
		r.exit = cfg.Exit
	}
	r.node.setWebDesktop(cfg.WebDesktop)
	if r.exit != cfg.Exit {
		if err := r.node.setExit(cfg.Exit); err != nil {
			status = r.node.status(cfg)
			status.Error = "exit_update_failed"
			return status
		}
		r.exit = cfg.Exit
	}
	return r.node.status(cfg)
}

type tailnetLogoutReceipt struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

func (r *tailnetRuntime) applyLogout(ctx context.Context, id string) string {
	dir, err := privateTailnetDir(r.root)
	if err != nil {
		r.stop()
		return "logout_failed"
	}
	receipt := filepath.Join(dir, "logout.json")
	var previous tailnetLogoutReceipt
	if err := readPrivateJSON(receipt, &previous); err != nil && !errors.Is(err, os.ErrNotExist) {
		r.stop()
		return "logout_failed"
	}
	if previous.ID == id {
		return previous.Error
	}
	remoteError := ""
	state := filepath.Join(dir, tailnetStateName)
	if r.node != nil {
		if err := r.node.logout(ctx); err != nil {
			remoteError = "logout_local_only"
		}
	} else if _, err := os.Lstat(state); err == nil {
		remoteError = "logout_local_only"
	}
	r.stop()
	if err := os.Remove(state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "logout_failed"
	}
	if err := writePrivateJSON(dir, "logout.json", tailnetLogoutReceipt{ID: id, Error: remoteError}); err != nil {
		return "logout_failed"
	}
	return remoteError
}

func privateTailnetDir(root string) (string, error) {
	dir := filepath.Join(root, tailnetDirName)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", errors.New("Tailscale state directory must have mode 0700")
	}
	for _, name := range []string{tailnetStateName, "logout.json"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return "", errors.New("Tailscale state file is not private")
		}
	}
	return dir, nil
}

func tailnetProfile(configPath string) string {
	if path := os.Getenv("AVM_PROFILE_ROOT"); filepath.IsAbs(path) {
		return path
	}
	return filepath.Dir(configPath)
}

type tailnetSettings struct {
	Enabled    bool   `json:"tailnetEnabled"`
	Exit       bool   `json:"tailnetExit"`
	Logout     string `json:"tailnetLogout"`
	WebDesktop bool   `json:"tailnetWebDesktop"`
}

type tailnetStatus struct {
	Enabled         bool     `json:"enabled"`
	Exit            bool     `json:"exit"`
	State           string   `json:"state"`
	Name            string   `json:"name,omitempty"`
	IPs             []string `json:"ips,omitempty"`
	WaitingApproval bool     `json:"waitingApproval"`
	LoginURL        string   `json:"loginURL,omitempty"`
	WebDesktop      bool     `json:"webDesktop"`
	WebDesktopURL   string   `json:"webDesktopURL,omitempty"`
	Error           string   `json:"error,omitempty"`
	Updated         int64    `json:"updated"`
}

func readTailnetSettings(root string) (tailnetSettings, error) {
	cfg := tailnetSettings{Exit: true}
	err := readPrivateJSON(filepath.Join(root, "config.json"), &cfg)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return cfg, err
}

func writeTailnetStatus(root string, status tailnetStatus) error {
	status.Updated = time.Now().Unix()
	return writePrivateJSON(root, "tailnet-status.json", status)
}

func readPrivateJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
