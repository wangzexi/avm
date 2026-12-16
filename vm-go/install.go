//go:build darwin && arm64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

const (
	newDiskGiB           = 50
	installedSystemBytes = 30_000_000_000
	restoreImageBytes    = 20_000_000_000
)

// The virtual disk is sparse, so the space check budgets for the files written.
func installationSpaceBytes(needsDownload bool) int64 {
	if needsDownload {
		return installedSystemBytes + restoreImageBytes
	}
	return installedSystemBytes
}

func installGuest(opts options, bundle string) error {
	password, err := readPassword(os.Stdin)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(bundle); err == nil {
		return errors.New("a guest already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if opts.diskGiB < 32 || opts.diskGiB > 1024 {
		return errors.New("disk capacity must be between 32 and 1024 GiB")
	}
	diskBytes := opts.diskGiB * gib
	var volume syscall.Statfs_t
	if err := syscall.Statfs(opts.root, &volume); err != nil {
		return err
	}
	need := installationSpaceBytes(false)
	if int64(volume.Bavail)*int64(volume.Bsize) < need {
		return fmt.Errorf("installation requires %d GB of free disk space", need/1e9)
	}
	ipsw, err := filepath.Abs(opts.ipsw)
	if err != nil {
		return err
	}
	image, err := vz.LoadMacOSRestoreImageFromPath(ipsw)
	if err != nil {
		return fmt.Errorf("loading restore image: %w", err)
	}
	requirements := image.MostFeaturefulSupportedConfiguration()
	if requirements == nil {
		return errors.New("restore image is unsupported by this Mac")
	}
	hardware := requirements.HardwareModel()
	machine, err := vz.NewMacMachineIdentifier()
	if err != nil {
		return err
	}
	mac, err := vz.NewRandomLocallyAdministeredMACAddress()
	if err != nil {
		return err
	}
	cores, total, err := hostSize()
	if err != nil {
		return err
	}
	cpus, memory := recommend(cores, total)
	config := settings{
		Hardware: hardware.DataRepresentation(), Machine: machine.DataRepresentation(), MAC: mac.String(),
		CPUs:               max(uint(cpus), uint(requirements.MinimumSupportedCPUCount())),
		Memory:             max(uint64(memory)*gib, requirements.MinimumSupportedMemorySize()),
		RestoredMacOSMajor: image.OperatingSystemVersion().MajorVersion,
	}
	staging, err := os.MkdirTemp(opts.root, "Install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if _, err := vz.NewMacAuxiliaryStorage(filepath.Join(staging, "aux"), vz.WithCreatingMacAuxiliaryStorage(hardware)); err != nil {
		return err
	}
	disk, err := os.OpenFile(filepath.Join(staging, "disk.img"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(disk.Truncate(int64(diskBytes)), disk.Close()); err != nil {
		return err
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, "settings.json"), data, 0600); err != nil {
		return err
	}
	conf, err := configuration(staging, config, options{}, nil)
	if err != nil {
		return err
	}
	vm, err := vz.NewVirtualMachine(conf)
	if err != nil {
		return err
	}
	installer, err := vz.NewMacOSInstaller(vm, ipsw)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Println("avm-vm-go: installing", image.OperatingSystemVersion())
	finished := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				return
			case <-ticker.C:
				fmt.Fprintf(os.Stderr, "avm-vm-go: installation %.0f%%\n", installer.FractionCompleted()*100)
			}
		}
	}()
	err = installer.Install(ctx)
	close(finished)
	if err != nil {
		return fmt.Errorf("restoring guest: %w", err)
	}
	// The installer still holds the disk, so the account is set up when the
	// guest is first started.
	if err := os.WriteFile(filepath.Join(staging, setupMarker), []byte(password), 0600); err != nil {
		return err
	}
	if err := os.Rename(staging, bundle); err != nil {
		return err
	}
	fmt.Println("avm-vm-go: installed", bundle)
	return nil
}
