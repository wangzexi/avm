//go:build darwin && arm64

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

// macOS asks the first time a program reads a network volume, which is what the
// shared folders are to the guest. Someone who has just made a guest cannot
// know what that question is about, so a new guest is told "allow" beforehand,
// for the Guest Agent and for Terminal. The record is protected inside the
// guest, so it is written from outside while the guest is off. It only exists
// after the first login: a new guest is therefore restarted once.

// grantMarker is in a guest that still has to be told. Its content says whether
// the restart has happened.
const (
	grantMarker    = "grant-pending"
	grantRestarted = "restarted"
)

// grantedServices are what reading the shared folders takes: they are network
// volumes, mounted where the guest's own protected folders are.
var grantedServices = []string{
	"kTCCServiceSystemPolicyNetworkVolumes",
	"kTCCServiceSystemPolicyDesktopFolder",
	"kTCCServiceSystemPolicyDocumentsFolder",
	"kTCCServiceSystemPolicyDownloadsFolder",
}

var errNoPermissionRecord = errors.New("the guest has no permission record yet")

// applyPendingGrant runs before the guest boots. It reports whether the guest
// has to be restarted once it has logged in.
func applyPendingGrant(bundle string, grant func(bundle string) error) bool {
	marker := filepath.Join(bundle, grantMarker)
	state, err := os.ReadFile(marker)
	if err != nil {
		return false
	}
	err = grant(bundle)
	if errors.Is(err, errNoPermissionRecord) && string(state) != grantRestarted {
		return true
	}
	if err != nil {
		// The guest works without it; macOS will ask instead.
		fmt.Fprintln(os.Stderr, "avm-vm-go: could not allow access to shared folders in advance:", err)
	}
	_ = os.Remove(marker)
	return false
}

func grantShareAccess(bundle string) error {
	who := loadAccount(bundle)
	if who == nil {
		return errors.New("the guest's account is unknown")
	}
	disk := filepath.Join(bundle, "disk.img")
	var err error
	// Just after a restart the previous run may not have let go of the disk.
	for attempt := 0; attempt < 20; attempt++ {
		err = withDataVolume(disk, func(volume string) error { return writeGrants(volume, who.User) })
		if err == nil || errors.Is(err, errNoPermissionRecord) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

// screenSharingClients need both services. macOS does not ask for them: Screen
// Sharing turned on by a command shows a black screen and takes no input until
// they are allowed.
var screenSharingClients = []string{"com.apple.screensharing.agent", "com.apple.screensharing.daemon"}

// writeGrants adds the permissions to the user's and the system's record on the
// mounted data volume.
func writeGrants(volume, user string) error {
	volume, err := filepath.EvalSymlinks(volume)
	if err != nil {
		return err
	}
	// client_type 1 is a path, 0 a bundle identifier.
	agent := "/Users/" + user + "/Library/Application Support/avm/avm-agent"
	var shares []tccEntry
	for _, service := range grantedServices {
		shares = append(shares, tccEntry{service, agent, 1}, tccEntry{service, "com.apple.Terminal", 0})
	}
	var screen []tccEntry
	for _, client := range screenSharingClients {
		screen = append(screen, tccEntry{"kTCCServiceScreenCapture", client, 0}, tccEntry{"kTCCServicePostEvent", client, 0})
	}
	const record = "Library/Application Support/com.apple.TCC/TCC.db"
	if err := writeTCC(filepath.Join(volume, "Users", user, record), shares); err != nil {
		return err
	}
	return writeTCC(filepath.Join(volume, record), screen)
}

type tccEntry struct {
	service, client string
	clientType      int
}

func writeTCC(record string, entries []tccEntry) error {
	real, err := filepath.EvalSymlinks(record)
	if errors.Is(err, os.ErrNotExist) {
		return errNoPermissionRecord
	} else if err != nil {
		return err
	}
	// A link on the guest's disk would be followed on the host.
	if real != record {
		return errors.New("the permission record is not where it should be")
	}
	for _, companion := range []string{"-journal", "-wal", "-shm"} {
		if info, err := os.Lstat(record + companion); err == nil && !info.Mode().IsRegular() {
			return errors.New("the permission record is not where it should be")
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var rows []string
	for _, e := range entries {
		// auth_value 2 is allowed.
		rows = append(rows, fmt.Sprintf("(%s, %s, %d, 2, 4, 1, 0)", quote(e.service), quote(e.client), e.clientType))
	}
	sql := "INSERT OR REPLACE INTO access (service, client, client_type, auth_value, auth_reason, auth_version, flags) VALUES " + strings.Join(rows, ", ") + ";"
	if out, err := exec.Command("/usr/bin/sqlite3", record, sql).CombinedOutput(); err != nil {
		return fmt.Errorf("writing the permission record: %s", bytes.TrimSpace(out))
	}
	return nil
}

// restartAfterFirstLogin waits for the new guest to reach its desktop, then has
// it shut down so that the permissions can be written.
func restartAfterFirstLogin(bundle string, vm *vz.VirtualMachine, done <-chan struct{}, restart func()) {
	for {
		select {
		case <-done:
			return
		case <-time.After(3 * time.Second):
		}
		if status, _, err := guestRun(vm, []string{"/usr/bin/true"}, 10*time.Second); err == nil && status == 0 {
			break
		}
	}
	// Give the first login time to finish writing its settings.
	select {
	case <-done:
		return
	case <-time.After(20 * time.Second):
	}
	if err := os.WriteFile(filepath.Join(bundle, grantMarker), []byte(grantRestarted), 0600); err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go:", err)
		return
	}
	fmt.Println("avm-vm-go: restarting once to finish setting up")
	restart()
}
