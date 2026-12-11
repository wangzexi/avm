//go:build darwin && arm64

package main

import (
	"fmt"
	"os"
	"path/filepath"

	vz "github.com/Code-Hex/vz/v4"
)

func bootstrapShare() (*vz.VirtioFileSystemDeviceConfiguration, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(filepath.Dir(executable)), "Resources", "bootstrap")
	for _, name := range []string{"avm-guest", "install-guest-agent.sh", "Install Guest Agent.command"} {
		file, err := os.Stat(filepath.Join(path, name))
		if err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0100 == 0 {
			return nil, fmt.Errorf("missing or invalid bundled Guest Agent installer component %s", name)
		}
	}
	directory, err := vz.NewSharedDirectory(path, true)
	if err != nil {
		return nil, err
	}
	share, err := vz.NewMultipleDirectoryShare(map[string]*vz.SharedDirectory{"AVM Guest Agent": directory})
	if err != nil {
		return nil, err
	}
	tag, err := vz.MacOSGuestAutomountTag()
	if err != nil {
		return nil, err
	}
	device, err := vz.NewVirtioFileSystemDeviceConfiguration(tag)
	if err != nil {
		return nil, err
	}
	device.SetDirectoryShare(share)
	return device, nil
}
