//go:build darwin && arm64

package main

import (
	"errors"
	"os"
	"path/filepath"
)

const deleteMarker = "delete-pending"

func queueGuestDeletion(root string) error {
	return os.WriteFile(filepath.Join(root, deleteMarker), nil, 0600)
}

func cancelGuestDeletion(root string) error {
	return os.Remove(filepath.Join(root, deleteMarker))
}

func finishGuestDeletion(root string, outcome guestExit) error {
	if !outcome.clean {
		_ = cancelGuestDeletion(root)
		return nil
	}
	return removeDeletedGuest(root)
}

// 关机后才能移除子电脑文件。线路和共享设置供下一个子电脑继续使用。
func removeDeletedGuest(root string) error {
	marker := filepath.Join(root, deleteMarker)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := cancelGuestDeletion(root); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(root, personalizeMarker))
	return os.RemoveAll(filepath.Join(root, "Guest.vm"))
}
