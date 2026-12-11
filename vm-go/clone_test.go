//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	vz "github.com/Code-Hex/vz/v4"
)

func fakeTemplate(t *testing.T) (string, settings) {
	t.Helper()
	root := t.TempDir()
	bundle := filepath.Join(root, "Guest.vm")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	machine, err := vz.NewMacMachineIdentifier()
	if err != nil {
		t.Fatal(err)
	}
	s := settings{Hardware: []byte("hardware-model"), Machine: machine.DataRepresentation(), MAC: "02:00:00:00:00:01", CPUs: 2, Memory: 2 << 30, RestoredMacOSMajor: 15}
	data, _ := json.Marshal(s)
	for name, content := range map[string][]byte{"aux": []byte("aux-data"), "disk.img": []byte("disk-data"), "settings.json": data} {
		if err := os.WriteFile(filepath.Join(bundle, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "guest.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	return root, s
}

func TestCloneGivesNewIdentityAndMarksPersonalize(t *testing.T) {
	template, original := fakeTemplate(t)
	root := t.TempDir()
	if err := cloneGuest(options{root: root, cloneFrom: template}, filepath.Join(root, "Guest.vm")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "Guest.vm", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got settings
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got.Machine, original.Machine) || got.MAC == original.MAC {
		t.Fatal("clone kept the template's machine identifier or MAC")
	}
	if !bytes.Equal(got.Hardware, original.Hardware) || got.CPUs != original.CPUs || got.Memory != original.Memory {
		t.Fatal("clone changed the hardware model or resources")
	}
	for name, want := range map[string]string{"aux": "aux-data", "disk.img": "disk-data"} {
		b, err := os.ReadFile(filepath.Join(root, "Guest.vm", name))
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, personalizeMarker)); err != nil {
		t.Fatal("personalize marker missing")
	}
	if err := cloneGuest(options{root: root, cloneFrom: template}, filepath.Join(root, "Guest.vm")); err == nil {
		t.Fatal("cloned over an existing guest")
	}
}

func TestCloneRefusesRunningTemplate(t *testing.T) {
	template, _ := fakeTemplate(t)
	lock, err := os.OpenFile(filepath.Join(template, "guest.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := cloneGuest(options{root: root, cloneFrom: template}, filepath.Join(root, "Guest.vm")); err == nil {
		t.Fatal("cloned a template whose guest lock is held")
	}
	if _, err := os.Stat(filepath.Join(root, "Guest.vm")); err == nil {
		t.Fatal("partial clone left behind")
	}
}
