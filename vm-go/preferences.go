//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"

	"local.avm/vm/internal/diskgrow"
	"local.avm/vm/internal/guestssh"
	"local.avm/vm/internal/profile"
)

type preferences struct {
	Clipboard  bool `json:"clipboard"`
	Audio      bool `json:"audio"`
	Microphone bool `json:"microphone"`
	// 保留 hostControl 键，继承已有 profile 的 SSH 设置。
	HostControl bool `json:"hostControl"`
	HostScreen  bool `json:"hostScreen"`
	GuestShell  bool `json:"guestShell"`
	GuestScreen bool `json:"guestScreen"`
}

func (p *preferences) UnmarshalJSON(data []byte) error {
	type storedPreferences preferences
	saved := struct {
		*storedPreferences
		Legacy json.RawMessage `json:"guestControl"`
		Shell  json.RawMessage `json:"guestShell"`
		Screen json.RawMessage `json:"guestScreen"`
	}{storedPreferences: (*storedPreferences)(p)}
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	if saved.Shell == nil && saved.Screen == nil {
		saved.Shell, saved.Screen = saved.Legacy, saved.Legacy
	}
	for _, value := range []json.RawMessage{saved.Shell, saved.Screen} {
		if value != nil && string(value) != "true" && string(value) != "false" {
			return errors.New("子电脑控制主电脑的设置无效")
		}
	}
	p.GuestShell, p.GuestScreen = string(saved.Shell) == "true", string(saved.Screen) == "true"
	return nil
}

// 无法读取配置时，恢复默认设置，屏幕和子电脑控制主电脑保持关闭。
func loadPreferences(root string) preferences {
	all := preferences{Clipboard: true, Audio: true, Microphone: true, HostControl: true}
	p := all
	if profile.LoadSettings(root, &p) != nil {
		return all
	}
	return p
}

var errUnknownPreference = errors.New("设置请求无效")

func setPreference(root, home, name string, on bool) error {
	switch name {
	case "hostControl":
		return guestssh.SetEnabled(home, root, on)
	case "clipboard", "audio", "microphone", "hostScreen":
		return profile.SaveSettings(root, map[string]bool{name: on})
	case "guestShell", "guestScreen":
		return setGuestPermissions(root, map[string]bool{name: on})
	default:
		return errUnknownPreference
	}
}

func setGuestPermissions(root string, changes map[string]bool) error {
	return profile.UpdateSettings(root, func(all map[string]json.RawMessage) error {
		data, err := json.Marshal(all)
		if err != nil {
			return err
		}
		var current preferences
		if json.Unmarshal(data, &current) != nil {
			current = preferences{}
		}
		// 第一次修改时同时保存两项，避免撤销后重新继承旧授权。
		all["guestShell"] = json.RawMessage(strconv.FormatBool(current.GuestShell))
		all["guestScreen"] = json.RawMessage(strconv.FormatBool(current.GuestScreen))
		for name, on := range changes {
			all[name] = json.RawMessage(strconv.FormatBool(on))
		}
		delete(all, "guestControl")
		return nil
	})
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
