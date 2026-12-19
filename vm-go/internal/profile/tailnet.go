package profile

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type TailnetSettings struct {
	WebDesktop bool   `json:"tailnetWebDesktop"`
	Enabled    bool   `json:"tailnetEnabled"`
	Exit       bool   `json:"tailnetExit"`
	Logout     string `json:"tailnetLogout"`
}

type TailnetStatus struct {
	WebDesktop      bool     `json:"webDesktop"`
	WebDesktopURL   string   `json:"webDesktopURL,omitempty"`
	Enabled         bool     `json:"enabled"`
	Exit            bool     `json:"exit"`
	State           string   `json:"state"`
	Name            string   `json:"name,omitempty"`
	IPs             []string `json:"ips,omitempty"`
	WaitingApproval bool     `json:"waitingApproval"`
	LoginAvailable  bool     `json:"loginAvailable"`
	SavedLogin      bool     `json:"savedLogin"`
	Error           string   `json:"error,omitempty"`
}

func SetTailnet(root, op string, on bool) error {
	switch op {
	case "join":
		return SaveSettings(root, map[string]bool{"tailnetEnabled": on})
	case "web":
		return SaveSettings(root, map[string]bool{"tailnetWebDesktop": on})
	case "exit":
		return SaveSettings(root, map[string]bool{"tailnetExit": on})
	case "logout":
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		return SaveSettings(root, map[string]any{"tailnetEnabled": false, "tailnetWebDesktop": false, "tailnetLogout": hex.EncodeToString(id[:])})
	default:
		return errors.New("Tailscale 操作无效")
	}
}

// ReadTailnet keeps the one-time link separate from the status used by the UI
// and by the general status command.
func ReadTailnet(root string, running bool) (TailnetStatus, string) {
	cfg := TailnetSettings{Exit: true}
	if err := LoadSettings(root, &cfg); err != nil {
		return TailnetStatus{State: "disabled", Exit: true, Error: "settings_unreadable"}, ""
	}
	state := TailnetStatus{Enabled: cfg.Enabled, WebDesktop: cfg.WebDesktop, Exit: cfg.Exit, State: "disabled"}
	_, err := os.Lstat(filepath.Join(root, "tailnet", "tailscaled.state"))
	state.SavedLogin = err == nil
	if cfg.Enabled {
		state.State = "waiting_vm"
	}
	if cfg.Logout != "" && !cfg.Enabled && state.SavedLogin {
		state.State = "logout_pending"
	}
	if !running {
		return state, ""
	}
	var reported struct {
		TailnetStatus
		Updated  int64  `json:"updated"`
		LoginURL string `json:"loginURL"`
	}
	path := filepath.Join(root, "tailnet-status.json")
	data, err := os.ReadFile(path)
	if cfg.Enabled {
		state.State = "starting"
	}
	if err != nil || json.Unmarshal(data, &reported) != nil {
		return state, ""
	}
	age := time.Now().Unix() - reported.Updated
	if age < -5 || age > 10 || reported.Enabled != cfg.Enabled || reported.Exit != cfg.Exit || reported.WebDesktop != cfg.WebDesktop {
		return state, ""
	}
	reported.SavedLogin = state.SavedLogin
	state = reported.TailnetStatus
	link := ""
	if state.Enabled && state.State == "login_required" && isTailnetLoginURL(reported.LoginURL) {
		link = reported.LoginURL
	}
	state.LoginAvailable = link != ""
	return state, link
}

func isTailnetLoginURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" &&
		u.User == nil && u.Path != "" && u.Path != "/" && u.Opaque == ""
}
