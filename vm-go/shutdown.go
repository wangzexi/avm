//go:build darwin && arm64

package main

import (
	"encoding/json"
	"fmt"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

func shutdownGuest(vm *vz.VirtualMachine) error {
	changed := make(chan vz.VirtualMachineState, 1)
	unsubscribe, err := vm.StateChangedNotify(changed)
	if err != nil {
		return err
	}
	defer unsubscribe()

	stopped := func() bool {
		state := vm.State()
		return state == vz.VirtualMachineStateStopped || state == vz.VirtualMachineStateError
	}
	wait := func(duration time.Duration) bool {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		for !stopped() {
			select {
			case <-changed:
			case <-timer.C:
				return stopped()
			}
		}
		return true
	}
	if stopped() {
		return nil
	}
	if vm.CanRequestStop() {
		if accepted, err := vm.RequestStop(); err == nil && accepted && wait(4*time.Second) {
			return nil
		}
	}
	// A logged-in macOS guest can shut down through its existing agent if
	// the Virtualization.framework power request did not reach the desktop.
	if devices := vm.SocketDevices(); len(devices) == 1 && !stopped() {
		if guest, err := devices[0].Connect(4050); err == nil {
			_ = guest.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = json.NewEncoder(guest).Encode([]string{
				"/usr/bin/osascript", "-e", `tell application "System Events" to shut down`,
			})
			defer guest.Close()
		}
	}
	if !wait(12 * time.Second) {
		return fmt.Errorf("guest did not shut down (state %s)", vm.State())
	}
	return nil
}
