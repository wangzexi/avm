//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func withWritableDataVolume(disk string, use func(mountPoint string) error) error {
	return mountDataVolume(disk, false, use, diskPlist, runDiskCommand)
}

func withReadOnlyDataVolume(disk string, use func(mountPoint string) error) error {
	return mountDataVolume(disk, true, use, diskPlist, runDiskCommand)
}

func mountDataVolume(disk string, readOnly bool, use func(mountPoint string) error, plist, run func(string, ...string) ([]byte, error)) (err error) {
	args := []string{"attach", "-nomount", "-noverify", "-imagekey", "diskimage-class=CRawDiskImage", "-plist"}
	if readOnly {
		// 从整张磁盘起就禁止写入，避免自检导致 APFS 或 SQLite 改动磁盘。
		args = append(args, "-readonly")
	}
	attached, err := plist("/usr/bin/hdiutil", append(args, disk)...)
	if err != nil {
		return fmt.Errorf("打开子电脑磁盘失败：%w", err)
	}
	var image struct {
		Entities []struct {
			Device string `json:"dev-entry"`
		} `json:"system-entities"`
	}
	if err := json.Unmarshal(attached, &image); err != nil || len(image.Entities) == 0 {
		return errors.New("子电脑磁盘没有分区")
	}
	var devices []string
	for _, e := range image.Entities {
		devices = append(devices, strings.TrimPrefix(e.Device, "/dev/"))
	}
	// 整盘设备名最短，关闭它会一并释放各分区。
	whole := slices.MinFunc(devices, func(a, b string) int { return len(a) - len(b) })
	defer func() {
		if out, detach := run("/usr/bin/hdiutil", "detach", "/dev/"+whole); detach != nil {
			err = errors.Join(err, fmt.Errorf("关闭子电脑磁盘失败：%s", bytes.TrimSpace(out)))
		}
	}()
	listed, err := plist("/usr/sbin/diskutil", "apfs", "list", "-plist")
	if err != nil {
		return err
	}
	volume, err := dataVolume(listed, devices)
	if err != nil {
		return err
	}
	mountPoint, err := os.MkdirTemp("", "avm-guest-disk-")
	if err != nil {
		return err
	}
	defer os.Remove(mountPoint)
	mount := []string{"mount"}
	if readOnly {
		mount = append(mount, "readOnly")
	}
	mount = append(mount, "nobrowse", "-mountPoint", mountPoint, volume)
	if out, err := run("/usr/sbin/diskutil", mount...); err != nil {
		return fmt.Errorf("挂载子电脑磁盘失败：%s", bytes.TrimSpace(out))
	}
	defer func() {
		if out, unmount := run("/usr/sbin/diskutil", "unmount", mountPoint); unmount != nil {
			err = errors.Join(err, fmt.Errorf("卸载子电脑磁盘失败：%s", bytes.TrimSpace(out)))
		}
	}()
	return use(mountPoint)
}

func runDiskCommand(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// 只在本次打开的镜像内选带系统卷的容器，以免挂载主电脑的数据卷。
func dataVolume(listed []byte, devices []string) (string, error) {
	var all struct {
		Containers []struct {
			PhysicalStores []struct{ DeviceIdentifier string }
			Volumes        []struct {
				DeviceIdentifier string
				Roles            []string
			}
		}
	}
	if err := json.Unmarshal(listed, &all); err != nil {
		return "", err
	}
	for _, c := range all.Containers {
		ours := len(c.PhysicalStores) > 0
		for _, store := range c.PhysicalStores {
			ours = ours && slices.Contains(devices, store.DeviceIdentifier)
		}
		if !ours {
			continue
		}
		data, system := "", false
		for _, v := range c.Volumes {
			if slices.Contains(v.Roles, "Data") {
				data = v.DeviceIdentifier
			}
			system = system || slices.Contains(v.Roles, "System")
		}
		if data != "" && system {
			return data, nil
		}
	}
	return "", errors.New("子电脑磁盘没有 macOS 数据卷")
}

func diskPlist(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%s: %s", filepath.Base(name), bytes.TrimSpace(exit.Stderr))
	} else if err != nil {
		return nil, err
	}
	convert := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	convert.Stdin = bytes.NewReader(out)
	return convert.Output()
}
