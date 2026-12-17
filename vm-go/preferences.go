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

	"local.avm/vm/internal/diskgrow"
	"local.avm/vm/internal/profile"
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
}

// loadPreferences starts with everything on except GuestControl, which only
// the user may turn on. An unreadable file means the same.
func loadPreferences(root string) preferences {
	all := preferences{Clipboard: true, Audio: true, Microphone: true, HostControl: true}
	p := all
	if profile.LoadSettings(root, &p) != nil {
		return all
	}
	return p
}

func savePreferences(root string, p preferences) error {
	return profile.SaveSettings(root, p)
}

var errUnknownPreference = errors.New("设置请求无效")

func setPreference(root, name string, on bool) error {
	p := loadPreferences(root)
	switch name {
	case "clipboard":
		p.Clipboard = on
	case "audio":
		p.Audio = on
	case "microphone":
		p.Microphone = on
	case "hostControl":
		p.HostControl = on
	case "guestControl":
		p.GuestControl = on
	default:
		return errUnknownPreference
	}
	return savePreferences(root, p)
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
	return min(4, cores), min(8, largestGuestMemory(memory))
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
		return errors.New("超出主电脑能分配的范围")
	}
	return updateGuestSettings(bundle, map[string]json.RawMessage{
		"cpus":   json.RawMessage(fmt.Sprint(cpus)),
		"memory": json.RawMessage(fmt.Sprint(uint64(memory) * gib)),
	})
}

func setDiskTarget(bundle string, target int) error {
	disk, err := os.Lstat(filepath.Join(bundle, "disk.img"))
	if err != nil {
		return fmt.Errorf("读取子电脑硬盘: %w", err)
	}
	if !disk.Mode().IsRegular() {
		return errors.New("硬盘镜像必须是普通文件")
	}
	// Nothing has happened to the image yet, so asking for its present size
	// withdraws a growth that was waiting for the next start.
	if int64(target)*gib == disk.Size() {
		target = 0
		_ = os.Remove(filepath.Join(bundle, diskGrowErrorFile))
	} else if err := diskgrow.ValidateTarget(disk.Size(), target); err != nil {
		return err
	}
	return updateGuestSettings(bundle, map[string]json.RawMessage{
		"diskTargetGiB": json.RawMessage(fmt.Sprint(target)),
	})
}

func updateGuestSettings(bundle string, updates map[string]json.RawMessage) error {
	lock, err := os.OpenFile(filepath.Join(bundle, "settings.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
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
	if all == nil {
		return errors.New("子电脑设置无效")
	}
	for key, value := range updates {
		all[key] = value
	}
	if data, err = json.Marshal(all); err != nil {
		return err
	}
	return replaceFile(path, data)
}
