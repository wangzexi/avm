package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTailnetSettingsPreserveOtherPreferences(t *testing.T) {
	root := t.TempDir()
	if s, _ := ReadTailnet(root, false); s.Enabled || !s.Exit || s.State != "disabled" {
		t.Fatalf("defaults = %+v", s)
	}
	if err := SaveSettings(root, map[string]bool{"clipboard": false}); err != nil {
		t.Fatal(err)
	}
	for _, op := range []struct {
		name string
		on   bool
	}{{"join", true}, {"exit", false}, {"logout", false}} {
		if err := SetTailnet(root, op.name, op.on); err != nil {
			t.Fatal(err)
		}
	}
	var settings struct {
		TailnetSettings
		Clipboard bool `json:"clipboard"`
	}
	settings.Clipboard = true
	if err := LoadSettings(root, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Clipboard || settings.Enabled || settings.Exit || settings.Logout == "" {
		t.Fatalf("persisted settings = %+v", settings)
	}
}

func TestTailnetStatusRedactsLoginAndIgnoresStaleOrUnsafeLinks(t *testing.T) {
	root := t.TempDir()
	if err := SetTailnet(root, "join", true); err != nil {
		t.Fatal(err)
	}
	const safe = "https://login.tailscale.com/a/fake-auth"
	status := filepath.Join(root, "tailnet-status.json")
	writeStatus := func(link string, updated time.Time) {
		t.Helper()
		value := map[string]any{
			"enabled": true, "exit": true, "state": "login_required",
			"name": "avm-test", "loginURL": link, "updated": updated.Unix(), "privateKey": "fake-key",
		}
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(status, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeStatus(safe, time.Now())
	s, link := ReadTailnet(root, true)
	if !s.LoginAvailable || link != safe || s.Name != "avm-test" {
		t.Fatalf("state = %+v link = %v", s, link)
	}
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), "fake-") {
		t.Fatalf("status contains private data: %s, %v", raw, err)
	}
	if s, link := ReadTailnet(root, false); s.State != "waiting_vm" || link != "" {
		t.Fatalf("offline state exposed link: %+v %q", s, link)
	}
	for _, link := range []string{"https://login.tailscale.com@invalid.test/a", "http://login.tailscale.com/a", "file:///tmp/test"} {
		writeStatus(link, time.Now())
		if s, got := ReadTailnet(root, true); got != "" || s.LoginAvailable {
			t.Fatalf("accepted link %q", got)
		}
	}
	writeStatus(safe, time.Now().Add(-time.Minute))
	if s, link := ReadTailnet(root, true); s.State != "starting" || link != "" {
		t.Fatalf("stale state = %+v link = %q", s, link)
	}
}

func TestWebDesktopOptIn(t *testing.T) {
	root := t.TempDir()
	for _, step := range []struct {
		op       string
		on, want bool
	}{
		{"join", true, false}, {"web", true, true}, {"web", false, false}, {"web", true, true}, {"logout", false, false},
	} {
		if err := SetTailnet(root, step.op, step.on); err != nil {
			t.Fatal(err)
		}
		if s, _ := ReadTailnet(root, false); s.WebDesktop != step.want {
			t.Fatalf("%s: %+v", step.op, s)
		}
	}
}
