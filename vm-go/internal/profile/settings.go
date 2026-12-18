package profile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// SettingsName holds what the user chose for a profile: the switches and the
// shared folders. The network configuration stays in singbox.json, which is
// sing-box's own format.
const SettingsName = "config.json"

// LoadSettings fills v with the keys of it that have been saved. A missing file
// leaves v as it was.
func LoadSettings(root string, v any) error {
	data, err := os.ReadFile(filepath.Join(root, SettingsName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// SaveSettings replaces the keys of v and keeps the others. The settings window,
// the command line and the VM process all write here, so it is locked.
func SaveSettings(root string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return UpdateSettings(root, func(all map[string]json.RawMessage) error {
		return json.Unmarshal(data, &all)
	})
}

// UpdateSettings 在同一把锁内读写，避免迁移覆盖另一个进程刚保存的设置。
func UpdateSettings(root string, update func(map[string]json.RawMessage) error) error {
	lock, err := os.OpenFile(filepath.Join(root, SettingsName+".lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	all := map[string]json.RawMessage{}
	// A file that cannot be read already counts as the defaults, so it is
	// replaced rather than left to block every later change.
	if LoadSettings(root, &all) != nil || all == nil {
		all = map[string]json.RawMessage{}
	}
	if err := update(all); err != nil {
		return err
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, SettingsName)
	if err := os.WriteFile(path+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
