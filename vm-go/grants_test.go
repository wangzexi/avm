//go:build darwin && arm64

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const accessTable = `CREATE TABLE access (service TEXT NOT NULL, client TEXT NOT NULL, client_type INTEGER NOT NULL,
 auth_value INTEGER NOT NULL, auth_reason INTEGER NOT NULL, auth_version INTEGER NOT NULL, flags INTEGER,
 indirect_object_identifier TEXT NOT NULL DEFAULT 'UNUSED', PRIMARY KEY (service, client, client_type, indirect_object_identifier));`

func TestNewGuestIsAllowedToReadSharedFolders(t *testing.T) {
	volume := t.TempDir()
	if err := writeGrants(volume, "someone"); !errors.Is(err, errNoPermissionRecord) {
		t.Fatalf("before the first login: %v", err)
	}
	dir := filepath.Join(volume, "Users/someone/Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "TCC.db")
	// The agent was refused earlier, as when nobody answered the question.
	refused := accessTable + `INSERT INTO access VALUES ('kTCCServiceSystemPolicyNetworkVolumes',
		'/Users/someone/Library/Application Support/avm/avm-agent', 1, 0, 13, 1, 0, 'UNUSED');`
	if out, err := exec.Command("/usr/bin/sqlite3", record, refused).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	system := filepath.Join(volume, "Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(system, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", filepath.Join(system, "TCC.db"), accessTable).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	if err := writeGrants(volume, "someone"); err != nil {
		t.Fatal(err)
	}
	screen, err := exec.Command("/usr/bin/sqlite3", filepath.Join(system, "TCC.db"), "SELECT count(*), sum(auth_value = 2), count(DISTINCT service), count(DISTINCT client) FROM access").Output()
	// Screen Sharing's two programs may see the screen and send input.
	if err != nil || strings.TrimSpace(string(screen)) != "4|4|2|2" {
		t.Fatalf("granted to screen sharing:\n%s", screen)
	}
	out, err := exec.Command("/usr/bin/sqlite3", record, "SELECT count(*), sum(auth_value = 2), count(DISTINCT service), count(DISTINCT client) FROM access").Output()
	// Every service for both programs, the earlier refusal overwritten.
	if err != nil || strings.TrimSpace(string(out)) != "8|8|4|2" {
		t.Fatalf("granted:\n%s", out)
	}
}

func TestGrantNeverFollowsALinkOffTheGuestDisk(t *testing.T) {
	volume, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "host.db")
	dir := filepath.Join(volume, "Users/someone/Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", elsewhere, accessTable).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "TCC.db")); err != nil {
		t.Fatal(err)
	}
	if writeGrants(volume, "someone") == nil {
		t.Error("wrote through a link")
	}
	if out, _ := exec.Command("/usr/bin/sqlite3", elsewhere, "SELECT count(*) FROM access").Output(); strings.TrimSpace(string(out)) != "0" {
		t.Errorf("a file outside the guest was changed: %s rows", out)
	}
}

func TestGrantRestartsOnlyOnce(t *testing.T) {
	bundle := t.TempDir()
	marker := filepath.Join(bundle, grantMarker)
	never := func(string) error { return errNoPermissionRecord }
	if applyPendingGrant(bundle, never) {
		t.Error("restarted a guest that needs nothing")
	}
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !applyPendingGrant(bundle, never) {
		t.Fatal("a new guest is not restarted")
	}
	if err := os.WriteFile(marker, []byte(grantRestarted), 0600); err != nil {
		t.Fatal(err)
	}
	if applyPendingGrant(bundle, never) {
		t.Error("would restart forever")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("would try again on every start")
	}
}
