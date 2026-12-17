//go:build darwin && arm64

package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// A freshly installed guest is set up by writing to its disk before it ever
// boots, so nobody has to go through Setup Assistant. This works for every
// macOS version and needs no administrator rights on the host.

//go:embed guest_firstboot.sh
var firstbootScript []byte

const (
	supportDirectory = "Library/Application Support/avm"
	daemonPath       = "Library/LaunchDaemons/local.avm.firstboot.plist"
	// launchd only loads a daemon owned by root, and this process is not root.
	// A volume mounted without ownership lets an existing root file be renamed
	// and rewritten, which keeps its owner. This one is a list nothing needs.
	rootOwned = "private/etc/networks"
)

// prepareGuestDisk arranges for the guest on disk to create its account, log in
// by itself and run the Guest Agent when it first boots.
func prepareGuestDisk(disk string, who account, password string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	agent, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(executable)), "Resources", "bootstrap", "avm-agent"))
	if err != nil {
		return fmt.Errorf("缺少随应用提供的子电脑 Agent：%w", err)
	}
	return withDataVolume(disk, func(volume string) error {
		return writeFirstBoot(volume, agent, who, password)
	})
}

// writeFirstBoot puts everything on the mounted data volume.
func writeFirstBoot(volume string, agent []byte, who account, password string) error {
	at := func(path string) string { return filepath.Join(volume, path) }
	if err := os.MkdirAll(at(supportDirectory), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(at(supportDirectory+"/avm-agent"), agent, 0755); err != nil {
		return err
	}
	// Marks Setup Assistant as done.
	if err := os.WriteFile(at("private/var/db/.AppleSetupDone"), nil, 0644); err != nil {
		return err
	}
	return writeBootDaemon(volume, who.User, password)
}

// writeBootDaemon runs the boot script once, as root, with these arguments.
func writeBootDaemon(volume string, scriptArguments ...string) (err error) {
	at := func(path string) string { return filepath.Join(volume, path) }
	if err := os.WriteFile(at(supportDirectory+"/firstboot.sh"), firstbootScript, 0755); err != nil {
		return err
	}
	var arguments strings.Builder
	for _, argument := range append([]string{"/bin/sh", "/" + supportDirectory + "/firstboot.sh"}, scriptArguments...) {
		var escaped bytes.Buffer
		if err := xml.EscapeText(&escaped, []byte(argument)); err != nil {
			return err
		}
		arguments.WriteString("<string>" + escaped.String() + "</string>")
	}
	daemon := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>local.avm.firstboot</string>
<key>ProgramArguments</key><array>` + arguments.String() + `</array>
<key>RunAtLoad</key><true/>
</dict></plist>
`
	original, err := os.ReadFile(at(rootOwned))
	if err != nil {
		return fmt.Errorf("子电脑磁盘布局异常：%w", err)
	}
	info, err := os.Stat(at(rootOwned))
	if err != nil {
		return err
	}
	if _, err := os.Stat(at("Library/LaunchDaemons")); err != nil {
		return fmt.Errorf("子电脑磁盘布局异常：%w", err)
	}
	if err := os.Rename(at(rootOwned), at(daemonPath)); err != nil {
		return err
	}
	// A partial write must leave the borrowed file ready for another attempt.
	defer func() {
		if err != nil {
			path := at(daemonPath)
			err = errors.Join(err, os.WriteFile(path, original, 0600),
				os.Chmod(path, info.Mode().Perm()), os.Rename(path, at(rootOwned)))
		}
	}()
	// Writing in place keeps the owner. Restrict access before writing the password.
	if err := os.Chmod(at(daemonPath), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(at(daemonPath), []byte(daemon), 0600); err != nil {
		return err
	}
	return os.WriteFile(at(rootOwned), original, 0644)
}

func withDataVolume(disk string, use func(mountPoint string) error) error {
	return mountDataVolume(disk, false, use)
}

func mountDataVolume(disk string, readOnly bool, use func(mountPoint string) error) (err error) {
	args := []string{"attach", "-nomount", "-noverify", "-imagekey", "diskimage-class=CRawDiskImage", "-plist"}
	if readOnly {
		// 从整张磁盘起就禁止写入，避免自检导致 APFS 或 SQLite 改动磁盘。
		args = append(args, "-readonly")
	}
	attached, err := plistCommand("/usr/bin/hdiutil", append(args, disk)...)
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
	// The shortest name is the whole disk; detaching it detaches the rest.
	whole := slices.MinFunc(devices, func(a, b string) int { return len(a) - len(b) })
	defer func() {
		if out, detach := exec.Command("/usr/bin/hdiutil", "detach", "/dev/"+whole).CombinedOutput(); detach != nil {
			err = errors.Join(err, fmt.Errorf("关闭子电脑磁盘失败：%s", bytes.TrimSpace(out)))
		}
	}()
	listed, err := plistCommand("/usr/sbin/diskutil", "apfs", "list", "-plist")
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
	if out, err := exec.Command("/usr/sbin/diskutil", mount...).CombinedOutput(); err != nil {
		return fmt.Errorf("挂载子电脑磁盘失败：%s", bytes.TrimSpace(out))
	}
	defer func() {
		if out, unmount := exec.Command("/usr/sbin/diskutil", "unmount", mountPoint).CombinedOutput(); unmount != nil {
			err = errors.Join(err, fmt.Errorf("卸载子电脑磁盘失败：%s", bytes.TrimSpace(out)))
		}
	}()
	return use(mountPoint)
}

// dataVolume picks, from diskutil's list, the data volume of the system that
// lives on one of the devices. Only the attached image is ever considered, so
// the host's own volumes cannot be chosen.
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

// plistCommand runs a command that prints a property list and returns it as
// JSON.
func plistCommand(name string, args ...string) ([]byte, error) {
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
