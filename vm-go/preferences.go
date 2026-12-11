//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

// preferences are the switches of the settings window. The VM process reads
// the file the window writes.
type preferences struct {
	Clipboard  bool `json:"clipboard"`
	Audio      bool `json:"audio"`
	Microphone bool `json:"microphone"`
	// HostControl lets "avm" on this Mac run commands in the guest.
	// GuestControl lets the guest run commands on this Mac.
	HostControl  bool `json:"hostControl"`
	GuestControl bool `json:"guestControl"`
	AutoUpdate   bool `json:"autoUpdate"`
}

const preferencesName = "preferences.json"

// loadPreferences starts with everything on except GuestControl, which only
// the user may turn on. An unreadable file means the same.
func loadPreferences(root string) preferences {
	all := preferences{Clipboard: true, Audio: true, Microphone: true, HostControl: true, AutoUpdate: true}
	p := all
	data, err := os.ReadFile(filepath.Join(root, preferencesName))
	if err != nil || json.Unmarshal(data, &p) != nil {
		return all
	}
	return p
}

func savePreferences(root string, p preferences) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(root, preferencesName), data)
}

func replaceFile(path string, data []byte) error {
	if err := os.WriteFile(path+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

const gib = 1 << 30

// hostSize is what this Mac has, in cores and GiB.
func hostSize() (cores, memory int, err error) {
	bytes, err := unix.SysctlUint64("hw.memsize")
	return runtime.NumCPU(), int(bytes / gib), err
}

// recommend sizes a guest so that the Mac keeps enough for itself.
func recommend(cores, memory int) (int, int) {
	cpus, size := 8, 16
	switch {
	case memory < 12:
		cpus, size = 4, 4
	case memory < 20:
		cpus, size = 4, 8
	case memory < 32:
		cpus, size = 6, 10
	}
	return min(cpus, cores), min(size, largestGuestMemory(memory))
}

const smallestGuestCPUs, smallestGuestMemory = 2, 4

func largestGuestMemory(memory int) int { return max(smallestGuestMemory, memory-4) }

// setResources changes how big the guest is from its next start, keeping the
// rest of its settings as they are.
func setResources(bundle string, cpus, memory int) error {
	cores, total, err := hostSize()
	if err != nil {
		return err
	}
	if cpus < smallestGuestCPUs || cpus > cores || memory < smallestGuestMemory || memory > largestGuestMemory(total) {
		return errors.New("超出这台电脑能分配的范围")
	}
	path := filepath.Join(bundle, "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	all["cpus"] = json.RawMessage(fmt.Sprint(cpus))
	all["memory"] = json.RawMessage(fmt.Sprint(uint64(memory) * gib))
	if data, err = json.Marshal(all); err != nil {
		return err
	}
	return replaceFile(path, data)
}
