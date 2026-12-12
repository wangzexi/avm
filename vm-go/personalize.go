//go:build darwin && arm64

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	vz "github.com/Code-Hex/vz/v4"

	"local.avm/vm/internal/guest"
)

// personalizeCommand is installed into the template by
// scripts/prepare-template.sh, together with a sudoers rule that allows only
// this one command without a password.
const personalizeCommand = "/Library/Application Support/avm/personalize"

// guestRun runs one command in the guest.
func guestRun(vm *vz.VirtualMachine, argv []string, timeout time.Duration) (int, []byte, error) {
	conn, err := dialGuest(vm)
	if err != nil {
		return 0, nil, err
	}
	defer conn.Close()
	reply, err := guest.Collect(conn, timeout, argv...)
	return reply.Status, reply.Output, err
}

// personalizeOnFirstBoot runs the guest's personalize script once the Guest
// Agent answers, then removes the marker. A failure leaves the marker so the
// next boot tries again.
func personalizeOnFirstBoot(root string, vm *vz.VirtualMachine, done <-chan struct{}) {
	marker := filepath.Join(root, personalizeMarker)
	if _, err := os.Stat(marker); err != nil {
		return
	}
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return
		case <-time.After(3 * time.Second):
		}
		status, output, err := guestRun(vm, []string{"/usr/bin/sudo", "-n", personalizeCommand}, 2*time.Minute)
		if err != nil {
			continue // the agent starts only after login
		}
		if status != 0 {
			fmt.Fprintf(os.Stderr, "avm-vm-go: personalize failed (status %d): %s", status, output)
			return
		}
		if err := os.Remove(marker); err != nil {
			fmt.Fprintln(os.Stderr, "avm-vm-go: personalize done but marker not removed:", err)
			return
		}
		fmt.Fprintf(os.Stderr, "avm-vm-go: personalized guest: %s", output)
		return
	}
	fmt.Fprintln(os.Stderr, "avm-vm-go: personalize gave up: the Guest Agent never answered")
}
