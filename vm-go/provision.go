//go:build darwin && arm64

package main

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A freshly installed guest is set up by writing to its disk before it ever
// boots, so nobody has to go through Setup Assistant. This works for every
// macOS version and needs no administrator rights on the host.

//go:embed guest_firstboot.sh
var firstbootScript []byte

//go:embed guest_authorize_ssh.sh
var authorizeSSHKey string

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
func prepareGuestDisk(disk string, who account, password string, publicKey []byte) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	agent, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(executable)), "Resources", "bootstrap", "avm-agent"))
	if err != nil {
		return fmt.Errorf("缺少随应用提供的子电脑 Agent：%w", err)
	}
	return withWritableDataVolume(disk, func(volume string) error {
		return writeFirstBoot(volume, agent, who, password, publicKey)
	})
}

// writeFirstBoot puts everything on the mounted data volume.
func writeFirstBoot(volume string, agent []byte, who account, password string, publicKey []byte) error {
	at := func(path string) string { return filepath.Join(volume, path) }
	if err := os.MkdirAll(at(supportDirectory), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(at(supportDirectory+"/avm-agent"), agent, 0755); err != nil {
		return err
	}
	if err := os.WriteFile(at(supportDirectory+"/authorized_keys"), publicKey, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(at(supportDirectory+"/authorize-ssh.sh"), []byte(authorizeSSHKey), 0755); err != nil {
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
