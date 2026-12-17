package diskgrow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/unix"
)

type plistRunner func(name string, args ...string) ([]byte, error)
type commandRunner func(name string, args ...string) error

// Grow runs under the VM's guest lock, before any disk attachment by the VM.
func Grow(image string, target int, plist plistRunner) error {
	return grow(image, target, plist, runDiskCommand)
}

func grow(image string, target int, plist plistRunner, run commandRunner) (err error) {
	original, err := os.Lstat(image)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() {
		return errors.New("硬盘镜像必须是普通文件")
	}
	needed, err := NeedsGrowth(original.Size(), target)
	if err != nil || !needed {
		return err
	}
	source, err := os.Open(image)
	if err != nil {
		return err
	}
	defer source.Close()
	layout, err := readLayout(source, original.Size(), int64(target)*GiB)
	if err != nil {
		return err
	}
	var volume unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(image), &volume); err != nil {
		return err
	}
	// The extension is sparse. Recovery is the largest data copy, with headroom for APFS metadata.
	need := layout.length*sector + 20*GiB
	if volume.Bavail*uint64(volume.Bsize) < need {
		return fmt.Errorf("主电脑磁盘空间不足，扩容需要至少 %d GB 可用空间", (need+GiB-1)/GiB)
	}
	dir, err := os.MkdirTemp(filepath.Dir(image), ".disk-grow-")
	if err != nil {
		return err
	}
	defer func() {
		if cleanup := os.RemoveAll(dir); cleanup != nil && err != nil {
			err = errors.Join(err, fmt.Errorf("清理硬盘副本: %w", cleanup))
		}
	}()
	staged := filepath.Join(dir, "disk.img")
	if err := unix.Clonefile(image, staged, unix.CLONE_NOFOLLOW); err != nil {
		return fmt.Errorf("创建硬盘写时复制副本: %w", err)
	}
	if err := prepare(staged, original.Size(), int64(target)*GiB); err != nil {
		return err
	}
	if err := resizeContainer(staged, plist, run); err != nil {
		return err
	}
	current, err := os.Lstat(image)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return errors.New("扩容期间原硬盘镜像发生变化")
	}
	if err := os.Rename(staged, image); err != nil {
		return fmt.Errorf("替换硬盘镜像: %w", err)
	}
	return nil
}

func prepare(image string, oldSize, newSize int64) error {
	f, err := os.OpenFile(image, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	g, err := readLayout(f, oldSize, newSize)
	if err == nil {
		err = g.grow(f)
	}
	return errors.Join(err, f.Close())
}

var wholeDisk = regexp.MustCompile(`^/dev/disk[0-9]+$`)

func attachedDisk(response []byte) (whole string, hasStore bool, err error) {
	var image struct {
		Entities []struct {
			Device string `json:"dev-entry"`
			Kind   string `json:"content-hint"`
		} `json:"system-entities"`
	}
	if err := json.Unmarshal(response, &image); err != nil {
		return "", false, err
	}
	for _, e := range image.Entities {
		// Attaching also lists every APFS container as a whole disk of its own.
		if e.Kind == "GUID_partition_scheme" && wholeDisk.MatchString(e.Device) {
			if whole != "" {
				return "", false, errors.New("挂载结果包含多个整盘设备")
			}
			whole = e.Device
		}
	}
	if whole == "" {
		return "", false, errors.New("挂载结果缺少整盘设备")
	}
	for _, e := range image.Entities {
		if e.Device == whole+"s2" {
			hasStore = true
		}
	}
	return whole, hasStore, nil
}

func resizeContainer(image string, plist plistRunner, run commandRunner) (err error) {
	response, err := plist("/usr/bin/hdiutil", "attach", "-nomount", "-imagekey", "diskimage-class=CRawDiskImage", "-plist", image)
	if err != nil {
		return fmt.Errorf("挂载硬盘副本: %w", err)
	}
	disk, store, err := attachedDisk(response)
	if err != nil {
		return err
	}
	defer func() {
		if detach := run("/usr/bin/hdiutil", "detach", disk); detach != nil {
			err = errors.Join(err, fmt.Errorf("卸载硬盘副本: %w", detach))
		}
	}()
	if !store {
		return errors.New("挂载结果缺少副本的 APFS 分区")
	}
	if err := run("/usr/sbin/diskutil", "apfs", "resizeContainer", disk+"s2", "0"); err != nil {
		return fmt.Errorf("扩大 APFS 容器: %w", err)
	}
	return nil
}

func runDiskCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}
