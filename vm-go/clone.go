//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	vz "github.com/Code-Hex/vz/v4"
	"golang.org/x/sys/unix"
)

// personalizeMarker asks the VM process to give the guest its own identity on
// the next boot that reaches a logged-in Guest Agent.
const personalizeMarker = "personalize-pending"

// cloneGuest copies a prepared template guest into an empty profile. The disk
// and auxiliary storage are APFS clones, so this is quick and shares blocks
// until the clone diverges. The clone gets a new machine identifier (new
// serial number and platform UUID) and MAC address; in-guest identity is
// replaced on its first boot by the personalize script.
func cloneGuest(opts options, bundle string) error {
	if _, err := os.Lstat(bundle); err == nil {
		return errors.New("a guest already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	template, err := filepath.Abs(opts.cloneFrom)
	if err != nil {
		return err
	}
	if template == opts.root {
		return errors.New("template and clone must be different profiles")
	}
	// Holding the template's guest lock keeps it from starting mid-copy and
	// refuses to copy a disk that a running VM is writing to.
	lock, err := os.OpenFile(filepath.Join(template, "guest.lock"), os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("opening template lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("the template guest is running; shut it down first")
	}
	source := filepath.Join(template, "Guest.vm")
	data, err := os.ReadFile(filepath.Join(source, "settings.json"))
	if err != nil {
		return err
	}
	var config settings
	if err := json.Unmarshal(data, &config); err != nil {
		return err
	}
	machine, err := vz.NewMacMachineIdentifier()
	if err != nil {
		return err
	}
	mac, err := vz.NewRandomLocallyAdministeredMACAddress()
	if err != nil {
		return err
	}
	config.Machine, config.MAC = machine.DataRepresentation(), mac.String()
	staging, err := os.MkdirTemp(opts.root, "Clone-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, name := range []string{"aux", "disk.img"} {
		if err := unix.Clonefile(filepath.Join(source, name), filepath.Join(staging, name), unix.CLONE_NOFOLLOW); err != nil {
			return fmt.Errorf("cloning %s (template and clone must be on the same APFS volume): %w", name, err)
		}
	}
	data, err = json.Marshal(config)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, "settings.json"), data, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opts.root, personalizeMarker), nil, 0600); err != nil {
		return err
	}
	if err := os.Rename(staging, bundle); err != nil {
		return err
	}
	fmt.Println("avm-vm-go: cloned", source, "to", bundle, "with a new machine identifier and MAC", mac.String())
	return nil
}
